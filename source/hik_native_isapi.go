package main
import("bytes";"context";"encoding/xml";"errors";"fmt";"io";"net/http";"net/url";"strings")
// Only the specific read-only ISAPI operations used by this adapter.
// POST content search/dailyDistribution is a query, not configuration.
func nativeISAPI(ctx context.Context,c *http.Client,u *url.URL,o Options,method,path string,body []byte,l *logger)([]byte,error){
	if method=="GET"{
		switch path{case "/ISAPI/System/deviceInfo","/ISAPI/System/Video/inputs/channels","/ISAPI/ContentMgmt/InputProxy/channels","/ISAPI/Streaming/channels":default:return nil,errors.New("unsupported native GET")}
	}else if method!="POST"||(path!="/ISAPI/ContentMgmt/search"&&!(strings.HasPrefix(path,"/ISAPI/ContentMgmt/record/tracks/")&&strings.HasSuffix(path,"/dailyDistribution"))){return nil,errors.New("unsupported native ISAPI request")}
	do:=func(auth string)(*http.Response,[]byte,error){
		r,e:=http.NewRequestWithContext(ctx,method,u.String()+path,bytes.NewReader(body));if e!=nil{return nil,nil,errors.New("invalid ISAPI request")}
		r.Header.Set("Accept","application/xml");if len(body)>0{r.Header.Set("Content-Type","application/xml; charset=UTF-8")};if auth!=""{r.Header.Set("Authorization",auth)}
		res,e:=c.Do(r);if e!=nil{return nil,nil,errors.New("ISAPI network error")};defer res.Body.Close()
		b,e:=io.ReadAll(io.LimitReader(res.Body,(2<<20)+1));if e!=nil||len(b)>2<<20{return nil,nil,errors.New("invalid ISAPI response size")}
		l.add("INFO","hik.native.isapi",map[string]any{"path":path,"method":method,"status":res.StatusCode,"bytes":len(b)})
		if hikDiagnosticPath(path){hikReport(l,path,res,b)}
		return res,b,nil
	}
	res,b,e:=do("");if e!=nil{return nil,e}
	if res.StatusCode==401{
		auth,e:=hikDigestMethod(o.User,o.Password,method,path,hikDigestChallenge(res.Header),randomToken());if e!=nil{return nil,e}
		res,b,e=do(auth);if e!=nil{return nil,e}
	}
	if res.StatusCode!=200{return nil,fmt.Errorf("%s: HTTP %d",path,res.StatusCode)}
	return b,nil
}
func nativeProbe(ctx context.Context,c *http.Client,u *url.URL,o Options,l *logger)(map[string]any,error){
	if !validNativeKey(o.EncryptionKey)||nativePort(o)<1||nativePort(o)>65535{return nil,errors.New("Проверьте порт SDK и ключ Hik-Connect")}
	b,e:=nativeISAPI(ctx,c,u,o,"GET","/ISAPI/System/deviceInfo",nil,l);if e!=nil{return nil,e}
	var d struct{XMLName xml.Name;Type string `xml:"deviceType"`;Model string `xml:"model"`}
	if xml.Unmarshal(b,&d)!=nil||d.XMLName.Local!="DeviceInfo"{return nil,errors.New("invalid DeviceInfo")}
	path:="/ISAPI/ContentMgmt/InputProxy/channels";if strings.EqualFold(d.Type,"DVR"){path="/ISAPI/System/Video/inputs/channels"}
	b,e=nativeISAPI(ctx,c,u,o,"GET",path,nil,l);if e!=nil{return nil,e}
	ch,e:=hikParseChannels(b);if e!=nil||len(ch)==0{return nil,errors.New("SDK: каналы не обнаружены через ISAPI")}
	// Digital NVR channel mapping is tested only for contiguous logical IDs.
	for _,x:=range ch{if x.ID<1||x.ID>maxChannels{return nil,errors.New("SDK: нумерация каналов не проверена")}}
	l.add("INFO","hik.native.probe",map[string]any{"channels":len(ch),"type":hikSafeValue("deviceType",d.Type),"model":hikSafeValue("model",d.Model)})
	return map[string]any{"ok":true,"channels":ch,"model":hikSafeValue("model",d.Model),"sessionV2":true,"warning":"ISAPI проверен; SDK проверяется при запуске камеры","events":l.snapshot()},nil
}
