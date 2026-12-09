package main
import("context";"encoding/json";"encoding/xml";"fmt";"net/http";"net/http/httptest";"net/url";"strings";"testing")
func TestHikNVRChannelSizeIgnored(t *testing.T){
	b:=[]byte("<InputProxyChannelList size=\"0\"><InputProxyChannel><id>1</id><name>Test A</name></InputProxyChannel><InputProxyChannel><id>32</id><name>Test B</name></InputProxyChannel></InputProxyChannelList>")
	ch,e:=hikParseChannels(b);if e!=nil||len(ch)!=2||ch[1].ID!=32||ch[1].Name!="Test B"{t.Fatal(ch,e)}
}
func TestHikSafeSummary(t *testing.T){
	b:=[]byte("<SessionLogin><sessionID>SECRET_SESSION</sessionID><password>SECRET_PWD</password><salt>SECRET_SALT</salt><challenge>SECRET_NONCE</challenge><userName>SECRET_USER</userName><sessionIDVersion>2</sessionIDVersion><iterations>100</iterations><name>SECRET_CAMERA</name><ipAddress>192.0.2.17</ipAddress></SessionLogin>")
	v:=hikXMLSummary(b);j,e:=json.Marshal(v);s:=string(j)
	if e!=nil||strings.Contains(s,"SECRET_")||strings.Contains(s,"192.0.2.17")||!strings.Contains(s,"\"100\""){t.Fatal(s,e)}
}
func TestHikV2Cookies(t *testing.T){
	h:=http.Header{};h.Add("Set-Cookie","WebSession_abc=opaque-token; HttpOnly")
	s,e:=hikV2Session(h,"");if e!=nil{t.Fatal(e)}
	c,e:=hikCookieHeader(s);if e!=nil||c!="WebSession_abc=opaque-token"{t.Fatal(c,e)}
	c,e=hikCookieHeader("legacy");if e!=nil||c!="WebSession=legacy"{t.Fatal(c,e)}
	if _,e=hikCookieHeader("hik2:WebSession=a; other=b");e==nil{t.Fatal("multiple cookies accepted")}
}
func TestHikDigestRFC(t *testing.T){
	ch:="Digest realm=\"testrealm@host.com\", qop=\"auth,auth-int\", nonce=\"dcd98b7102dd2f0e8b11d0f600bfb0c093\", opaque=\"5ccc069c403ebaf9f0171e9517f40e41\""
	v,e:=hikDigestAuthorization("Mufasa","Circle Of Life","/dir/index.html",ch,"0a4f113b")
	if e!=nil||!strings.Contains(v,"response=\"6629fae49393a05397450978507c4ef1\""){t.Fatal(v,e)}
	if _,e=hikDigestAuthorization("u","p","/","Digest realm=\"r\", nonce=\"n\", qop=\"auth-int\"","c");e==nil{t.Fatal("unsupported qop accepted")}
}

func TestHikV2LoginVerified(t *testing.T){
	logins:=0
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		switch r.URL.Path{
		case "/ISAPI/Security/sessionLogin/capabilities":
			fmt.Fprint(w,"<SessionLoginCap><sessionID>challenge-id</sessionID><challenge>challenge-value</challenge><iterations>100</iterations><isIrreversible>true</isIrreversible><salt>salt</salt><sessionIDVersion>2</sessionIDVersion><isSessionIDValidLongTerm>false</isSessionIDValidLongTerm></SessionLoginCap>")
		case "/ISAPI/Security/sessionLogin":
			logins++
			var q LoginReq
			if xml.NewDecoder(r.Body).Decode(&q)!=nil||q.SessionIDVersion!=2||q.LongTerm==nil||*q.LongTerm||q.Session!="challenge-id"{t.Error("wrong version-2 request")}
			http.SetCookie(w,&http.Cookie{Name:"WebSession_test",Value:"temporary-token"})
			fmt.Fprint(w,"<SessionUserCheck><statusValue>200</statusValue></SessionUserCheck>")
		case "/ISAPI/System/deviceInfo":
			if r.Header.Get("Cookie")!="WebSession_test=temporary-token"{w.WriteHeader(401);return}
			fmt.Fprint(w,"<DeviceInfo><deviceType>NVR</deviceType></DeviceInfo>")
		default:w.WriteHeader(404)
		}
	}));defer srv.Close()
	u,_:=url.Parse(srv.URL);l:=&logger{};c:=client();defer c.CloseIdleConnections()
	s,e:=authenticate(context.Background(),c,u,Options{User:"viewer",Password:"test-only"},l)
	if e!=nil||logins!=1||s!="hik2:WebSession_test=temporary-token"{t.Fatal("v2 verification failed",e,logins)}
	b,_:=json.Marshal(l.snapshot())
	if strings.Contains(string(b),"temporary-token")||strings.Contains(string(b),"challenge-value")||strings.Contains(string(b),"challenge-id"){t.Fatal("secret leaked into log")}
}
