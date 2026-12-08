package main

// Experimental Dahua HTTP download by time, independent of the captured
// binary plugin playback transport. Never follow redirects or put passwords
// into the URL/FFmpeg command line. The selected firmware must be tested.
import (
	"bufio"
	"context"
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

const dahuaArchiveMaxBytes=32<<20
var errDahuaArchiveTemporary=errors.New("Dahua archive: temporary response failure")

func dahuaArchiveOpenRetry(ctx context.Context,u *url.URL,o Options,from,to time.Time,l *logger)(io.ReadCloser,error){
	for i:=0;;i++{
		b,e:=dahuaArchiveOpen(ctx,u,o,from,to,l)
		if e==nil||i>=1||!errors.Is(e,errDahuaArchiveTemporary)||ctx.Err()!=nil{return b,e}
		l.add("WARN","dahua.archive.retry",e.Error())
		select{case <-ctx.Done():return nil,ctx.Err();case <-time.After(750*time.Millisecond):}
	}
}
var dahuaDigestField=regexp.MustCompile("(?i)([a-z][a-z0-9_-]*)\\s*=\\s*(?:\"([^\"]*)\"|([^,\\s]+))")

// CGI Digest is standard MD5 with optional qop=auth; the XAV private
// protocol's Digest rules remain unchanged.
func dahuaCGIDigest(user,password,uri,challenge,cnonce string)(string,error){
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(challenge)),"digest ")||strings.ContainsAny(user+uri,"\"\\\r\n"){return "",errors.New("Dahua archive: unsupported authentication")}
	p:=map[string]string{}
	for _,m:=range dahuaDigestField.FindAllStringSubmatch(challenge,-1){
		v:=m[2];if v==""{v=m[3]};p[strings.ToLower(m[1])]=v
	}
	realm,nonce,alg:=p["realm"],p["nonce"],p["algorithm"]
	if realm==""||nonce==""||strings.ContainsAny(realm+nonce+p["opaque"],"\"\\\r\n")||(alg!=""&&!strings.EqualFold(alg,"MD5")){return "",errors.New("Dahua archive: unsupported Digest algorithm/challenge")}
	h1:=dahuaMD5(user+":"+realm+":"+password);h2:=dahuaMD5("GET:"+uri)
	qop:=p["qop"];response:="";suffix:=""
	if qop==""{response=dahuaMD5(h1+":"+nonce+":"+h2)}else{
		auth:=false;for _,x:=range strings.Split(qop,","){if strings.TrimSpace(x)=="auth"{auth=true}}
		if !auth||cnonce==""||strings.ContainsAny(cnonce,"\"\\\r\n"){return "",errors.New("Dahua archive: unsupported Digest qop")}
		response=dahuaMD5(h1+":"+nonce+":00000001:"+cnonce+":auth:"+h2)
		suffix=", qop=auth, nc=00000001, cnonce=\""+cnonce+"\""
	}
	if p["opaque"]!=""{suffix+=", opaque=\""+p["opaque"]+"\""}
	return fmt.Sprintf("Digest username=\"%s\", realm=\"%s\", nonce=\"%s\", uri=\"%s\", response=\"%s\", algorithm=MD5%s",user,realm,nonce,uri,response,suffix),nil
}
type dahuaArchiveBody struct{*bufio.Reader;body io.ReadCloser;c *http.Client}
func(b *dahuaArchiveBody)Close()error{e:=b.body.Close();b.c.CloseIdleConnections();return e}
func dahuaArchiveURL(u *url.URL,o Options,from,to time.Time) string {
	x:=*u;x.Path="/cgi-bin/loadfile.cgi"
	// Dahua CGI channel numbers are one-based (RPC file search is zero-based).
	q:=url.Values{"action":{"startLoad"},"channel":{strconv.Itoa(o.Channel)},"startTime":{from.UTC().Format("2006-01-02 15:04:05")},"endTime":{to.UTC().Format("2006-01-02 15:04:05")}}
	x.RawQuery=strings.ReplaceAll(q.Encode(),"+","%20")
	return x.String()
}
func dahuaArchiveOpen(ctx context.Context,u *url.URL,o Options,from,to time.Time,l *logger)(io.ReadCloser,error){
	c:=client();c.Timeout=35*time.Second
	ok:=false;defer func(){if !ok{c.CloseIdleConnections()}}()
	target:=dahuaArchiveURL(u,o,from,to)
	req,e:=http.NewRequestWithContext(ctx,http.MethodGet,target,nil);if e!=nil{return nil,errors.New("Dahua archive: invalid request")}
	req.Header.Set("Accept","application/octet-stream, */*")
	res,e:=c.Do(req);if e!=nil{return nil,fmt.Errorf("%w: HTTP connection failed",errDahuaArchiveTemporary)}
	if res.StatusCode==http.StatusUnauthorized{
		challenge:=res.Header.Get("WWW-Authenticate");res.Body.Close()
		auth,e:=dahuaCGIDigest(o.User,o.Password,req.URL.RequestURI(),challenge,randomToken());if e!=nil{return nil,e}
		req,e=http.NewRequestWithContext(ctx,http.MethodGet,target,nil);if e!=nil{return nil,errors.New("Dahua archive: invalid authenticated request")}
		req.Header.Set("Authorization",auth);req.Header.Set("Accept","application/octet-stream, */*")
		res,e=c.Do(req);if e!=nil{return nil,fmt.Errorf("%w: authenticated request failed",errDahuaArchiveTemporary)}
	}
	l.add("INFO","dahua.archive.http",map[string]any{"status":res.StatusCode,"content_type":res.Header.Get("Content-Type"),"content_length":res.ContentLength})
	if res.StatusCode!=http.StatusOK{res.Body.Close();if res.StatusCode==502||res.StatusCode==503||res.StatusCode==504{return nil,fmt.Errorf("%w: HTTP %d",errDahuaArchiveTemporary,res.StatusCode)};return nil,fmt.Errorf("Dahua archive CGI: HTTP %d",res.StatusCode)}
	if res.ContentLength>dahuaArchiveMaxBytes{res.Body.Close();return nil,errors.New("Dahua archive: response exceeds 32 MiB")}
	b:=bufio.NewReader(res.Body)
	h,e:=b.Peek(4)
	if e!=nil||string(h)!="DHAV"{res.Body.Close();if len(h)==0||errors.Is(e,io.EOF)||errors.Is(e,io.ErrUnexpectedEOF){return nil,fmt.Errorf("%w: empty/incomplete DHAV response",errDahuaArchiveTemporary)};return nil,errors.New("Dahua archive CGI: response is not a DHAV recording")}
	ok=true;return &dahuaArchiveBody{Reader:b,body:res.Body,c:c},nil
}
