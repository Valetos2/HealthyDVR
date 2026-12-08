package main

import(
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)
func TestDahuaCGIArchive(t *testing.T){
	calls:=0
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		calls++
		if r.URL.Path!="/cgi-bin/loadfile.cgi"||r.URL.Query().Get("action")!="startLoad"||r.URL.Query().Get("channel")!="3"||r.URL.Query().Get("startTime")!="2026-12-08 12:00:00"{t.Error("wrong request")}
		if calls==1{w.Header().Set("WWW-Authenticate","Digest realm=\"R\", nonce=\"N\", qop=\"auth,auth-int\", algorithm=MD5");w.WriteHeader(401);return}
		if !strings.Contains(r.Header.Get("Authorization"),"qop=auth")||!strings.Contains(r.Header.Get("Authorization"),"nc=00000001"){t.Error("missing Digest qop")}
		fmt.Fprint(w,"DHAVsynthetic")
	}));defer srv.Close()
	u,_:=url.Parse(srv.URL);from:=time.Date(2026,12,8,12,0,0,0,time.UTC)
	body,e:=dahuaArchiveOpen(context.Background(),u,Options{User:"viewer",Password:"secret",Channel:3},from,from.Add(5*time.Second),&logger{})
	if e!=nil{t.Fatal(e)};defer body.Close()
	b,e:=io.ReadAll(body);if e!=nil||string(b)!="DHAVsynthetic"||calls!=2{t.Fatal("unexpected response",e,calls)}
}
func TestDahuaDigestKnownVector(t *testing.T){
	s,e:=dahuaCGIDigest("Mufasa","Circle Of Life","/dir/index.html","Digest realm=\"testrealm@host.com\", qop=\"auth\", nonce=\"dcd98b7102dd2f0e8b11d0f600bfb0c093\"","0a4f113b")
	if e!=nil||!strings.Contains(s,"6629fae49393a05397450978507c4ef1"){t.Fatal(s,e)}
	if _,e=dahuaCGIDigest("viewer","secret","/","Digest realm=\"R\", nonce=\"N\", algorithm=SHA-256","a");e==nil{t.Fatal("unsupported algorithm accepted")}
}
