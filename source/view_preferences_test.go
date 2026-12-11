package main
import("encoding/json";"net/http/httptest";"os";"strings";"testing")
func TestConnectionHistoryAndDisplayPreferences(t *testing.T){
 dir:=t.TempDir();s:=loadSettings(dir)
 o:=Options{Address:"EXAMPLE.test:80",User:"viewer",Password:"secret-password",EncryptionKey:"secret-key",Vendor:"dahua"}
 if e:=s.rememberConnection(o);e!=nil{t.Fatal(e)}
 o.Address="http://example.test/";if e:=s.rememberConnection(o);e!=nil{t.Fatal(e)}
 if h:=s.get().History;len(h)!=1||h[0].Address!="http://example.test"||h[0].User!="viewer"{t.Fatal(h)}
 o.Address="http://example.test:8081";if e:=s.rememberConnection(o);e!=nil{t.Fatal(e)}
 p:=s.get();p.History=nil;p.Rotations=map[string]int{"cam":-90};p.AspectModes=map[string]string{"cam":"4:3"}
 p.WallProfiles=map[string][]wallProfile{"device":{{ID:1,Channels:[]int{1,2},Rotations:map[int]int{1:90},Aspects:map[int]string{1:"auto"}}}}
 if e:=s.set(p);e!=nil{t.Fatal(e)}
 s=loadSettings(dir);v:=s.get()
 if len(v.History)!=2||v.Rotations["cam"]!= -90||v.AspectModes["cam"]!="4:3"||v.WallProfiles["device"][0].Rotations[1]!=90{t.Fatal(v)}
 v.WallProfiles["device"][0].Rotations[1]=180
 if s.get().WallProfiles["device"][0].Rotations[1]!=90{t.Fatal("profile aliased")}
 b,e:=os.ReadFile(s.path);if e!=nil||strings.Contains(string(b),"secret-password")||strings.Contains(string(b),"secret-key"){t.Fatal("secret persisted",e)}
 h,_:=json.Marshal(v.History[0]);w:=httptest.NewRecorder();(&app{settings:s}).serveHistory(w,httptest.NewRequest("POST","/history",strings.NewReader(string(h))))
 if len(s.get().History)!=1{t.Fatal(w.Body.String())}
 p=s.get();p.Rotations["cam"]=45;if s.set(p)==nil{t.Fatal("accepted invalid rotation")}
 o.Address="http://user:password@example.test";if s.rememberConnection(o)==nil{t.Fatal("accepted URL userinfo")}
}
