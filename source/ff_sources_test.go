package main
import("testing";"strings";"fmt")
func TestGitHubFFRelease(t *testing.T){
 hash:=strings.Repeat("a",64)
 fixture:=func(url,digest string)[]byte{return []byte(fmt.Sprintf("{\"tag_name\":\"9.1\",\"assets\":[{\"name\":\"ffmpeg-9.1-essentials_build.zip\",\"browser_download_url\":%q,\"digest\":%q,\"size\":119467219}]}",url,digest))}
 url:=ffGitHubRoot+"9.1/ffmpeg-9.1-essentials_build.zip"
 r,e:=ffParseGitHub(fixture(url,"sha256:"+hash));if e!=nil||r.Version!="9.1"||len(r.Hash)!=32||r.URL!=url{t.Fatal(r,e)}
 for _,b:=range [][]byte{fixture(url,""),fixture("https://example.com/a.zip","sha256:"+hash),fixture(url,"sha256:bad")}{if _,e=ffParseGitHub(b);e==nil{t.Fatal("untrusted asset accepted")}}
}
