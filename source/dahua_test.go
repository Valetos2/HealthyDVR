package main

import(
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)
func TestDahuaRPC(t *testing.T){
	loginCount:=0
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		var q struct{Method string;Params json.RawMessage;Session string;Object int64}
		if json.NewDecoder(r.Body).Decode(&q)!=nil{t.Error("bad request");w.WriteHeader(400);return}
		switch q.Method{
		case "global.login":
			loginCount++
			if loginCount==1{fmt.Fprint(w,"{\"result\":false,\"session\":\"challenge\",\"params\":{\"realm\":\"R\",\"random\":\"N\",\"encryption\":\"Default\"}}");return}
			var p map[string]string;_ =json.Unmarshal(q.Params,&p)
			if q.Session!="challenge"||p["password"]!=dahuaLoginHash("viewer","R","N","secret")||p["passwordType"]!="Default"{t.Error("bad challenge response")}
			http.SetCookie(w,&http.Cookie{Name:"WebClientHttpSessionID",Value:"newsession"})
			fmt.Fprint(w,"{\"result\":true,\"session\":\"newsession\"}")
		default:
			if q.Session!="newsession"{t.Error("missing session")}
			switch q.Method{
			case "LogicDeviceManager.getVideoInputChannels":fmt.Fprint(w,"{\"result\":true,\"params\":{\"channelCountInfo\":{\"CurTotal\":16}}}")
			case "workDirectory.factory.instance":fmt.Fprint(w,"{\"result\":10}")
			case "workDirectory.getBitmapEx":fmt.Fprint(w,"{\"result\":true,\"params\":{\"bitmap\":510}}")
			case "mediaFileFind.factory.create":fmt.Fprint(w,"{\"result\":11}")
			case "mediaFileFind.findNextFile":fmt.Fprint(w,"{\"result\":true,\"params\":{\"found\":1,\"infos\":[{\"Channel\":0,\"StartTime\":\"2026-12-08 01:00:00\",\"EndTime\":\"2026-12-08 01:01:00\",\"Events\":[\"VideoMotion\"]}]}}")
			default:fmt.Fprint(w,"{\"result\":true}")
			}
		}
	}));defer srv.Close()
	u,_:=url.Parse(srv.URL);d:=newDahuaClient(u);defer d.http.CloseIdleConnections();ctx:=context.Background()
	if e:=d.login(ctx,"viewer","secret");e!=nil{t.Fatal(e)};defer d.close()
	ch,e:=d.channels(ctx);if e!=nil||len(ch)!=16{t.Fatalf("channels: %v %v",ch,e)}
	day:=time.Date(2026,12,8,0,0,0,0,time.UTC)
	days,e:=d.calendar(ctx,1,day);if e!=nil||len(days)!=31||!days[7].Recorded||days[8].Recorded{t.Fatalf("calendar: %v %v",days,e)}
	spans,e:=d.records(ctx,1,day);if e!=nil||len(spans)!=1||!strings.HasPrefix(spans[0].Start,"2026-12-08T01:00:00"){t.Fatalf("records: %v %v",spans,e)}
}
func TestDahuaDigest(t *testing.T){
	h,e:=dahuaDigest("viewer","secret","/live/realmonitor.xav?channel=1&subtype=1","Digest realm=\"R\", nonce=\"N\"")
	if e!=nil||!strings.Contains(h,"uri=\"/live/realmonitor.xav?channel=1&subtype=1\""){t.Fatal(h,e)}
	if _,e=dahuaDigest("viewer","secret","/","Digest realm=\"R\", nonce=\"N\", qop=\"auth\"");e==nil{t.Fatal("unverified variant accepted")}
}
func TestDahuaMediaSplit(t *testing.T){
	f:=make([]byte,40);copy(f,"DHAV");copy(f[len(f)-8:],"dhav");binary.LittleEndian.PutUint32(f[len(f)-4:],uint32(len(f)))
	b:=make([]byte,6);b[0]=0x24;binary.BigEndian.PutUint32(b[2:],uint32(len(f)));b=append(b,f...)
	var out bytes.Buffer;var m dahuaMedia
	for _,x:=range b{if _,_,e:=m.consume([]byte{x},&out);e!=nil{t.Fatal(e)}}
	if !bytes.Equal(out.Bytes(),f){t.Fatal("incorrect DAV extraction")}
	b[0]=0;if _,_,e:=m.consume(b,&out);e==nil{t.Fatal("bad wrapper accepted")}
}
