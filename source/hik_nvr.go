package main

// Experimental NVR diagnostics. No credentials, challenges, cookies, raw XML
// text, IP addresses, names of cameras or Authorization headers are written.
import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var hikDigestField=regexp.MustCompile("(?i)([a-z][a-z0-9_-]*)\\s*=\\s*(?:\"([^\"]*)\"|([^,\\s]+))")
var hikCookieName=regexp.MustCompile("^WebSession(?:_[A-Za-z0-9_-]{1,80})?$")
var hikModelName=regexp.MustCompile("^(?:i?DS-|DVR-|NVR-)[A-Za-z0-9_/-]{1,60}$")
var hikFirmware=regexp.MustCompile("^[Vv]?[0-9][0-9. ]{0,30}(?:build [0-9]{1,12})?$")
var hikTagName=regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_.-]{0,80}$")

func hikSafeCookie(c *http.Cookie)bool{
	return c!=nil&&hikCookieName.MatchString(c.Name)&&c.Value!=""&&c.Valid()==nil&&!strings.ContainsAny(c.Value,"\r\n; \"\\")
}
// Legacy session values stay unchanged. v2 values carry a validated full
// cookie pair in memory, never persisted. Preserve the actual cookie name.
func hikCookieHeader(session string)(string,error){
	if session==""{return "",errors.New("missing session")}
	if strings.HasPrefix(session,"hik2:"){
		cs,e:=http.ParseCookie(strings.TrimPrefix(session,"hik2:"))
		if e!=nil||len(cs)!=1||!hikSafeCookie(cs[0]){return "",errors.New("unsupported v2 cookie")}
		return cs[0].Name+"="+cs[0].Value,nil
	}
	c:=&http.Cookie{Name:"WebSession",Value:session}
	if !hikSafeCookie(c){return "",errors.New("unexpected session format")}
	return c.Name+"="+c.Value,nil
}
func hikV2Session(h http.Header,session string)(string,error){
	res:=http.Response{Header:h}
	var cookie *http.Cookie
	for _,c:=range res.Cookies(){if hikSafeCookie(c){if cookie!=nil&&(cookie.Name!=c.Name||cookie.Value!=c.Value){return "",errors.New("ambiguous v2 cookies")};cookie=c}}
	if cookie!=nil{return "hik2:"+cookie.Name+"="+cookie.Value,nil}
	if cs,e:=http.ParseCookie(session);e==nil&&len(cs)==1&&hikSafeCookie(cs[0]){
		return "hik2:"+cs[0].Name+"="+cs[0].Value,nil
	}
	// Some versions return a bare ID, not a cookie pair. It is not accepted
	// as authenticated until a read-only deviceInfo request succeeds.
	if cookie,e:=hikCookieHeader(session);e==nil{return "hik2:"+cookie,nil}
	return "",errors.New("unsupported v2 session response; diagnostics recorded")
}
func hikSafeValue(tag,s string)string{
	s=strings.TrimSpace(s);if len(s)>100{return ""}
	switch tag{
	case "statusValue","statusCode","sessionIDVersion","iterations","keyIterateNum","retryLoginTime","remainingLoginTimes","lockTime","id","videoInputChannelID","videoResolutionWidth","videoResolutionHeight","maxFrameRate","GovLength","videoBitRate","constantBitRate","audioBitRate","audioSamplingRate","audioInputChannelID","size":
		if n,e:=strconv.ParseUint(s,10,64);e==nil&&n<=1<<32{return strconv.FormatUint(n,10)}
	case "isIrreversible","isSessionIDValidLongTerm","isNeedSessionTag","enabled","isLock","isLocked","audioEnabled","videoEnabled":
		if s=="true"||s=="false"||s=="0"||s=="1"{return s}
	case "model":
		if hikModelName.MatchString(s){return s}
	case "firmwareVersion","encoderVersion":
		if hikFirmware.MatchString(s){return s}
	case "firmwareReleasedDate","encoderReleasedDate":
		if s2:=strings.TrimPrefix(s,"build ");len(s2)==6||len(s2)==8{if _,e:=strconv.Atoi(s2);e==nil{return s}}
	case "deviceType","videoCodecType","audioCompressionType","videoQualityControlType","videoScanType","streamType","statusString","subStatusCode","lockStatus":
		switch strings.ToLower(s){
		case "dvr","nvr","dvs","ipc","h.264","h.265","h264","h265","hevc","mjpeg","g.711ulaw","g.711alaw","g.722","g.726","aac","cbr","vbr","main","sub","third","mainstream","substream","progressive","interlaced","ok","success","invalid operation","notsupport","not support","invalidxmlcontent","invalidoperation","unauthorized","invalidpassword","userlocked","locked","unlocked","badxmlformat","badxmlcontent","invalidusername","invaliduser","no permission":return s
		}
	}
	return ""
}

// Structural report, not a blacklist-based copy of XML. Only expected
// numeric/boolean/enumerated fields are retained. Names, IP, serial, session,
// challenge/salt, URLs and arbitrary text are never emitted.
func hikXMLSummary(b []byte)map[string]any{
	out:=map[string]any{"bytes":len(b)}
	fields:=map[string][]string{};counts:=map[string]int{};attrs:=map[string][]string{}
	stack:=[]string{};var value strings.Builder
	dec:=xml.NewDecoder(strings.NewReader(string(b)))
	add:=func(dst map[string][]string,k,v string){if v==""||len(k)>512{return};vs,ok:=dst[k];if !ok&&len(dst)>=256{return};for _,x:=range vs{if x==v{return}};if len(vs)<128{dst[k]=append(vs,v)}}
	for i:=0;i<100000;i++{
		t,e:=dec.Token();if e==io.EOF{out["xml_complete"]=len(stack)==0;break};if e!=nil{out["xml_complete"]=false;break}
		switch x:=t.(type){
		case xml.StartElement:
			if len(stack)>=24||!hikTagName.MatchString(x.Name.Local){out["xml_complete"]=false;return out}
			stack=append(stack,x.Name.Local);value.Reset()
			k:=strings.Join(stack,"/");if _,ok:=counts[k];ok||len(counts)<256{counts[k]++}
			if len(stack)==1{out["root"]=x.Name.Local}
			for _,at:=range x.Attr{if at.Name.Local=="size"{add(attrs,k+"/@size",hikSafeValue("size",at.Value))}else if at.Name.Local=="version"&&(at.Value=="1.0"||at.Value=="2.0"){add(attrs,k+"/@version",at.Value)}}
		case xml.CharData:
			if value.Len()<128&&len(x)<=128{value.Write(x)}
		case xml.EndElement:
			if len(stack)==0{return out}
			add(fields,strings.Join(stack,"/"),hikSafeValue(x.Name.Local,value.String()))
			stack=stack[:len(stack)-1];value.Reset()
		}
	}
	out["elements"]=counts;out["values"]=fields;out["attributes"]=attrs
	return out
}
func hikDigestParams(challenge string)map[string]string{
	p:=map[string]string{};if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(challenge)),"digest "){return p}
	for _,m:=range hikDigestField.FindAllStringSubmatch(challenge,-1){v:=m[2];if v==""{v=m[3]};p[strings.ToLower(m[1])]=v}
	return p
}
func hikDigestChallenge(h http.Header)string{
	for _,v:=range h.Values("WWW-Authenticate"){if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)),"digest "){return v}}
	return ""
}
func hikDigestAuthorization(user,password,uri,challenge,cnonce string)(string,error){
	return hikDigestMethod(user,password,"GET",uri,challenge,cnonce)
}
func hikDigestMethod(user,password,method,uri,challenge,cnonce string)(string,error){
	p:=hikDigestParams(challenge);realm,nonce,alg:=p["realm"],p["nonce"],p["algorithm"]
	if realm==""||nonce==""||strings.ContainsAny(user+uri+realm+nonce+p["opaque"]+cnonce,"\"\\\r\n"){return "",errors.New("unsupported Digest challenge")}
	var digest func(string)string
	switch strings.ToUpper(alg){
	case "","MD5","MD5-SESS":if alg==""{alg="MD5"};digest=func(s string)string{b:=md5.Sum([]byte(s));return hex.EncodeToString(b[:])}
	case "SHA-256","SHA-256-SESS":digest=func(s string)string{b:=sha256.Sum256([]byte(s));return hex.EncodeToString(b[:])}
	default:return "",errors.New("unsupported Digest algorithm")
	}
	alg=strings.ToUpper(alg)
	h1,h2:=digest(user+":"+realm+":"+password),digest(method+":"+uri)
	if strings.HasSuffix(alg,"-SESS"){if cnonce==""{return "",errors.New("missing Digest cnonce")};h1=digest(h1+":"+nonce+":"+cnonce)}
	response,suffix:="",""
	if p["qop"]==""{response=digest(h1+":"+nonce+":"+h2)}else{
		auth:=false;for _,q:=range strings.Split(p["qop"],","){if strings.TrimSpace(q)=="auth"{auth=true}}
		if !auth||cnonce==""{return "",errors.New("unsupported Digest qop")}
		response=digest(h1+":"+nonce+":00000001:"+cnonce+":auth:"+h2)
		suffix=", qop=auth, nc=00000001, cnonce=\""+cnonce+"\""
	}
	if p["qop"]==""&&strings.HasSuffix(alg,"-SESS"){suffix+=", cnonce=\""+cnonce+"\""}
	if p["opaque"]!=""{suffix+=", opaque=\""+p["opaque"]+"\""}
	return fmt.Sprintf("Digest username=\"%s\", realm=\"%s\", nonce=\"%s\", uri=\"%s\", response=\"%s\", algorithm=%s%s",user,realm,nonce,uri,response,alg,suffix),nil
}
func hikReport(l *logger,path string,res *http.Response,b []byte){
	p:=hikDigestParams(hikDigestChallenge(res.Header));alg:=strings.ToUpper(p["algorithm"])
	switch alg{case "","MD5","MD5-SESS","SHA-256","SHA-256-SESS","SHA-512-256","SHA-512-256-SESS":default:alg="other"}
	qops:=[]string{};for _,q:=range strings.Split(p["qop"],","){q=strings.TrimSpace(q);if q=="auth"||q=="auth-int"{qops=append(qops,q)}}
	cookieNames:=[]string{};for _,c:=range res.Cookies(){switch{case c.Name=="WebSession":cookieNames=append(cookieNames,"WebSession");case strings.HasPrefix(c.Name,"WebSession_"):cookieNames=append(cookieNames,"WebSession_<suffix>");default:cookieNames=append(cookieNames,"other")}}
	l.add("INFO","hik.isapi.schema",map[string]any{"path":path,"http_status":res.StatusCode,"cookie_types":cookieNames,"digest_advertised":len(p)>0,"digest_algorithm":alg,"digest_qop":qops,"xml":hikXMLSummary(b)})
}
func hikDiagnosticPath(path string)bool{
	switch path{case "/ISAPI/Security/sessionLogin/capabilities","/ISAPI/Security/sessionLogin","/ISAPI/System/deviceInfo","/ISAPI/System/Video/inputs/channels","/ISAPI/ContentMgmt/InputProxy/channels","/ISAPI/Streaming/channels":return true}
	return false
}

// A single explicit read-only test. No fallback to Basic, no authentication
// retries after a rejected authenticated request, no redirect to other hosts.
func hikDigestProbe(ctx context.Context,c *http.Client,u *url.URL,o Options,path string,l *logger)(int,bool,error){
	do:=func(auth string)(*http.Response,[]byte,error){
		req,e:=http.NewRequestWithContext(ctx,http.MethodGet,u.String()+path,nil);if e!=nil{return nil,nil,errors.New("invalid request")}
		req.Header.Set("Accept","application/xml, */*")
		if auth!=""{req.Header.Set("Authorization",auth)}
		res,e:=c.Do(req);if e!=nil{return nil,nil,errors.New("network request failed")}
		defer res.Body.Close()
		b,e:=io.ReadAll(io.LimitReader(res.Body,(2<<20)+1))
		if e!=nil||len(b)>2<<20{return nil,nil,errors.New("incomplete or oversized response")}
		hikReport(l,path,res,b);return res,b,nil
	}
	res,_,e:=do("");if e!=nil{return 0,false,e}
	if res.StatusCode!=401{return res.StatusCode,false,nil}
	challenge:=hikDigestChallenge(res.Header)
	if challenge==""{return 401,false,errors.New("Digest not advertised")}
	auth,e:=hikDigestAuthorization(o.User,o.Password,path,challenge,randomToken());if e!=nil{return 401,false,e}
	res,b,e:=do(auth);if e!=nil{return 0,true,e}
	if res.StatusCode==403{
		var status struct{SubStatusCode string `xml:"subStatusCode"`}
		if xml.Unmarshal(b,&status)==nil&&strings.EqualFold(status.SubStatusCode,"notSupport"){
			// Unsupported endpoint is not a failed credential. Preserve HTTP
			// 403 in report but allow remaining read-only endpoints.
			l.add("INFO","hik.nvr.unsupported_endpoint",path);return 403,false,nil
		}
	}
	return res.StatusCode,true,nil
}
func (a *app) serveNVRProbe(w http.ResponseWriter,r *http.Request){
	if r.Method!="POST"{http.Error(w,"Method",405);return}
	var o Options
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,8192)).Decode(&o)!=nil||o.User==""||o.Password==""||(o.Vendor!=""&&o.Vendor!="hikvision"){http.Error(w,"Bad request",400);return}
	reply:=func(v any){_ =json.NewEncoder(w).Encode(v)}
	if a.settings==nil||!a.settings.logging.Load(){reply(map[string]string{"error":"Включите логирование перед проверкой NVR"});return}
	u,e:=baseURL(o.Address);if e!=nil{reply(map[string]string{"error":e.Error()});return}
	l,e:=a.newLogger("hik-nvr");if e!=nil{reply(map[string]string{"error":e.Error()});return};defer l.close()
	c:=client();defer c.CloseIdleConnections()
	ctx,cancel:=context.WithTimeout(r.Context(),60*time.Second);defer cancel()
	l.add("INFO","hik.nvr.start",map[string]any{"version":version,"mode":"read-only GET / explicit Digest"})
	_,e=api(ctx,c,u,"GET","/ISAPI/Security/sessionLogin/capabilities?username="+url.QueryEscape(o.User),"",nil,l)
	if e!=nil{l.add("WARN","hik.nvr.capabilities",e.Error())}
	checked,ok:=0,0
	for _,path:=range []string{"/ISAPI/System/deviceInfo","/ISAPI/System/Video/inputs/channels","/ISAPI/ContentMgmt/InputProxy/channels","/ISAPI/Streaming/channels"}{
		if ctx.Err()!=nil{break}
		code,attempted,e:=hikDigestProbe(ctx,c,u,o,path,l);checked++
		if e!=nil{l.add("WARN","hik.nvr.request_failed",map[string]any{"path":path,"reason":e.Error()});break}
		l.add("INFO","hik.nvr.result",map[string]any{"path":path,"status":code,"digest_attempted":attempted})
		if code==200{ok++}
		if code==401||(attempted&&code==403){l.add("WARN","hik.nvr.auth_stop","authentication or permission rejected; no further attempts");break}
	}
	l.add("INFO","hik.nvr.end",map[string]int{"checked":checked,"http_200":ok})
	reply(map[string]any{"checked":checked,"ok":ok,"events":l.snapshot()})
}
