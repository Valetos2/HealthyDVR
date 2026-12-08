package main

// Experimental read-only Dahua RPC adapter; credentials and session IDs are never logged.
import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

type dahuaClient struct {
	u *url.URL
	http *http.Client
	id atomic.Uint64
	session json.RawMessage
	cookie string
}
type dahuaReply struct {
	Result, Session, Params json.RawMessage
	Error *struct { Code int }
}
func newDahuaClient(u *url.URL) *dahuaClient { return &dahuaClient{u:u,http:client()} }
func dahuaMD5(s string) string { x:=md5.Sum([]byte(s)); return hex.EncodeToString(x[:]) }
func dahuaLoginHash(user,realm,random,password string) string {
	first:=strings.ToUpper(dahuaMD5(user+":"+realm+":"+password))
	return strings.ToUpper(dahuaMD5(user+":"+random+":"+first))
}
func (d *dahuaClient) rpc(ctx context.Context,path,method string,params any,object json.RawMessage) (dahuaReply,error) {
	var out dahuaReply
	q:=map[string]any{"method":method,"params":params,"id":d.id.Add(1)}
	if len(d.session)>0 { q["session"]=d.session }
	if len(object)>0 { q["object"]=object }
	body,e:=json.Marshal(q); if e!=nil { return out,e }
	u:=*d.u;u.Path=path
	req,e:=http.NewRequestWithContext(ctx,http.MethodPost,u.String(),bytes.NewReader(body));if e!=nil{return out,e}
	req.Header.Set("Content-Type","application/json")
	req.Header.Set("Accept","application/json")
	if d.cookie!="" {req.AddCookie(&http.Cookie{Name:"WebClientHttpSessionID",Value:d.cookie})}
	res,e:=d.http.Do(req);if e!=nil{return out,fmt.Errorf("%w: Dahua %s: network request failed",errDahuaNetwork,method)}
	defer res.Body.Close()
	if res.StatusCode!=200{return out,fmt.Errorf("Dahua %s: HTTP %d",method,res.StatusCode)}
	if e=json.NewDecoder(io.LimitReader(res.Body,16<<20)).Decode(&out);e!=nil{return out,fmt.Errorf("Dahua %s: invalid JSON response",method)}
	// Only login establishes the cookie. Heartbeat must not mutate it concurrently.
	if method=="global.login" {for _,c:=range res.Cookies(){if c.Name=="WebClientHttpSessionID" {d.cookie=c.Value}}}
	return out,nil
}
func dahuaOK(r dahuaReply) bool {return string(r.Result)=="true"}
func dahuaRPCError(method string,r dahuaReply) error {
	if r.Error!=nil{return fmt.Errorf("Dahua %s rejected (code %d)",method,r.Error.Code)}
	return fmt.Errorf("Dahua %s rejected",method)
}
func (d *dahuaClient) call(ctx context.Context,method string,params any,object json.RawMessage) (dahuaReply,error) {
	r,e:=d.rpc(ctx,"/RPC2",method,params,object)
	if e!=nil{return r,e}
	if len(r.Result)==0||string(r.Result)=="false"||string(r.Result)=="null"||r.Error!=nil{return r,dahuaRPCError(method,r)}
	return r,nil
}
func (d *dahuaClient) login(ctx context.Context,user,password string) error {
	if user==""||password==""{return errors.New("Dahua: enter username and password")}
	q:=map[string]any{"userName":user,"password":"","clientType":"Web3.0"}
	r,e:=d.rpc(ctx,"/RPC2_Login","global.login",q,nil);if e!=nil{return e}
	var p struct{Realm,Random,Encryption string}
	if json.Unmarshal(r.Params,&p)!=nil||p.Realm==""||p.Random==""||p.Encryption!="Default"||len(r.Session)==0||string(r.Session)=="null"{
		return errors.New("Dahua: unsupported login challenge (expected Default)")
	}
	d.session=r.Session
	q["password"]=dahuaLoginHash(user,p.Realm,p.Random,password);q["authorityType"]="Default";q["passwordType"]="Default"
	r,e=d.rpc(ctx,"/RPC2_Login","global.login",q,nil);if e!=nil{return e}
	if !dahuaOK(r){return dahuaRPCError("global.login",r)}
	if len(r.Session)>0&&string(r.Session)!="null"{d.session=r.Session}
	if d.cookie==""{if json.Unmarshal(d.session,&d.cookie)!=nil{d.cookie=string(d.session)}}
	if strings.ContainsAny(d.cookie,"\r\n; \t")||d.cookie==""{return errors.New("Dahua: invalid session cookie")}
	return nil
}
func (d *dahuaClient) close(){
	defer d.http.CloseIdleConnections()
	ctx,cancel:=context.WithTimeout(context.Background(),4*time.Second);defer cancel()
	_,_=d.call(ctx,"global.logout",nil,nil)
}
func (d *dahuaClient) channels(ctx context.Context)([]Channel,error){
	r,e:=d.call(ctx,"LogicDeviceManager.getVideoInputChannels",nil,nil);if e!=nil{return nil,e}
	var p struct{ChannelCountInfo struct{CurTotal int}}
	if json.Unmarshal(r.Params,&p)!=nil||p.ChannelCountInfo.CurTotal<1||p.ChannelCountInfo.CurTotal>1024{return nil,errors.New("Dahua: invalid channel count")}
	ch:=[]Channel{}
	for i:=1;i<=p.ChannelCountInfo.CurTotal&&i<=maxChannels;i++{ch=append(ch,Channel{ID:i,Name:fmt.Sprintf("Камера %d",i)})}
	return ch,nil
}
func probeDahua(ctx context.Context,u *url.URL,o Options,l *logger)(map[string]any,error){
	d:=newDahuaClient(u);defer d.http.CloseIdleConnections()
	if e:=d.login(ctx,o.User,o.Password);e!=nil{l.add("WARN","dahua.login",e.Error());return nil,e}
	defer d.close()
	ch,e:=d.channels(ctx);if e!=nil{return nil,e}
	model:=""
	if r,e:=d.call(ctx,"magicBox.getDeviceType",nil,nil);e==nil{var p struct{Type string};if json.Unmarshal(r.Params,&p)==nil{model=p.Type}}
	l.add("INFO","dahua.probe",map[string]any{"model":model,"channels":len(ch)})
	return map[string]any{"ok":true,"channels":ch,"model":model,"events":l.snapshot()},nil
}
func (d *dahuaClient) calendar(ctx context.Context,channel int,day time.Time)([]RecordDay,error){
	r,e:=d.call(ctx,"workDirectory.factory.instance",map[string]any{"name":"/"},nil);if e!=nil{return nil,e}
	var obj int64
	if json.Unmarshal(r.Result,&obj)!=nil||obj<=0{return nil,errors.New("Dahua: invalid calendar object")}
	condition:=map[string]any{"Year":day.Year(),"Month":int(day.Month()),"Channel":channel-1,"Types":[]string{},"Events":[]string{"*"}}
	r,e=d.call(ctx,"workDirectory.getBitmapEx",map[string]any{"condition":condition},r.Result);if e!=nil{return nil,e}
	var p struct{Bitmap *uint32}
	if json.Unmarshal(r.Params,&p)!=nil||p.Bitmap==nil{return nil,errors.New("Dahua: invalid calendar bitmap")}
	days:=[]RecordDay{}
	for i:=1;i<=time.Date(day.Year(),day.Month()+1,0,0,0,0,0,time.UTC).Day();i++{days=append(days,RecordDay{Day:i,Recorded:*p.Bitmap&(uint32(1)<<uint(i))!=0})}
	return days,nil
}
func (d *dahuaClient) records(ctx context.Context,channel int,day time.Time)([]RecordSpan,error){
	r,e:=d.call(ctx,"mediaFileFind.factory.create",nil,nil);if e!=nil{return nil,e}
	var n int64
	if json.Unmarshal(r.Result,&n)!=nil||n<=0{return nil,errors.New("Dahua: invalid search object")}
	obj:=r.Result
	defer func(){c,cancel:=context.WithTimeout(context.Background(),4*time.Second);defer cancel();_,_=d.call(c,"mediaFileFind.close",nil,obj)}()
	condition:=map[string]any{"StartTime":day.Format("2006-01-02")+" 00:00:00","EndTime":day.Format("2006-01-02")+" 23:59:59","Channel":channel-1,"Events":[]string{"*"},"Flags":nil,"Types":[]string{"dav"},"VideoStream":"Main"}
	if rr,err:=d.call(ctx,"mediaFileFind.findFile",map[string]any{"condition":condition},obj);err!=nil{
		// This firmware rejects searches on days with no recordings. Only
		// treat the observed code as empty if the independent bitmap agrees.
		if rr.Error!=nil&&rr.Error.Code==285409284 {
			if days,ce:=d.calendar(ctx,channel,day);ce==nil{
				for _,x:=range days{if x.Day==day.Day()&&!x.Recorded{return []RecordSpan{},nil}}
			}
		}
		return nil,err
	}
	out:=[]RecordSpan{}
	for page:=0;page<20;page++{
		r,e=d.call(ctx,"mediaFileFind.findNextFile",map[string]any{"count":1024},obj);if e!=nil{return nil,e}
		var p struct{Found *int;Infos []struct{Channel *int;StartTime,EndTime string;Events []string}}
		if json.Unmarshal(r.Params,&p)!=nil||p.Found==nil||*p.Found!=len(p.Infos)||*p.Found>1024{return nil,errors.New("Dahua: invalid search page")}
		for _,x:=range p.Infos{
			if x.Channel==nil||*x.Channel!=channel-1{return nil,errors.New("Dahua: wrong channel in archive response")}
			start,e1:=time.Parse("2006-01-02 15:04:05",x.StartTime);end,e2:=time.Parse("2006-01-02 15:04:05",x.EndTime)
			if e1!=nil||e2!=nil||end.Before(start){return nil,errors.New("Dahua: invalid recording interval")}
			out=append(out,RecordSpan{Start:start.Format(time.RFC3339),End:end.Format(time.RFC3339),Kind:strings.Join(x.Events,", ")})
		}
		if *p.Found<1024{return out,nil}
	}
	return nil,errors.New("Dahua: archive search limit reached")
}
func (a *app) serveDahuaIndex(w http.ResponseWriter,r *http.Request){
	if r.Method!=http.MethodPost{http.Error(w,"Method",405);return}
	var o ArchiveOptions
	reply:=func(v any){_ =json.NewEncoder(w).Encode(v)}
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,8192)).Decode(&o)!=nil||o.Vendor!="dahua"||o.Channel<1||o.Channel>maxChannels{http.Error(w,"Bad request",400);return}
	u,e:=baseURL(o.Address);if e!=nil{reply(map[string]string{"error":e.Error()});return}
	day,e:=time.Parse("2006-01-02",o.Day)
	if e!=nil||day.Year()<1970||day.Year()>2100{reply(map[string]string{"error":"Invalid archive day"});return}
	ctx,cancel:=context.WithTimeout(r.Context(),60*time.Second);defer cancel()
	l,e:=a.newLogger("dahua-index");if e!=nil{reply(map[string]string{"error":e.Error()});return};defer l.close()
	l.add("INFO","dahua.index.start",map[string]any{"channel":o.Channel,"day":o.Day})
	d:=newDahuaClient(u);defer d.http.CloseIdleConnections()
	fail:=func(e error){l.add("WARN","dahua.index.error",e.Error());reply(map[string]string{"error":e.Error()})}
	if e=d.login(ctx,o.User,o.Password);e!=nil{fail(e);return}
	defer d.close()
	days,e:=d.calendar(ctx,o.Channel,day);if e!=nil{fail(e);return}
	spans,e:=d.records(ctx,o.Channel,day);if e!=nil{fail(e);return}
	recorded:=0;for _,x:=range days{if x.Recorded{recorded++}}
	l.add("INFO","dahua.index.done",map[string]any{"channel":o.Channel,"day":o.Day,"recorded_days":recorded,"intervals":len(spans)})
	reply(map[string]any{"days":days,"records":spans})
}
