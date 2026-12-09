package main
import("encoding/json";"net/http";"strings";"testing")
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
