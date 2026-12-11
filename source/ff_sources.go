package main
import("context";"encoding/hex";"encoding/json";"fmt";"io";"regexp";"strings")
const ffGitHubAPI="https://api.github.com/repos/GyanD/codexffmpeg/releases/latest"
const ffGitHubRoot="https://github.com/GyanD/codexffmpeg/releases/download/"
var ffReleaseTag=regexp.MustCompile("^[0-9]+(?:\\.[0-9]+){1,2}$")
type ffRelease struct{Version,URL string;Hash []byte}
func ffHash(raw string)([]byte,error){h,e:=hex.DecodeString(raw);if e!=nil||len(h)!=32{return nil,fmt.Errorf("invalid SHA-256")};return h,nil}
func ffGyanRelease(ctx context.Context,check bool)(ffRelease,error){
 ffStage("Gyan.dev: получение версии")
 v,e:=ffText(ctx,ffURL+".ver");if e!=nil{return ffRelease{},e}
 if v==""||len(v)>128{return ffRelease{},fmt.Errorf("invalid version metadata")}
 r:=ffRelease{Version:v,URL:ffURL};if check{return r,nil}
 ffStage("Gyan.dev: получение SHA-256")
 h,e:=ffText(ctx,ffURL+".sha256");if e!=nil{return r,e}
 fields:=strings.Fields(h);if len(fields)==0{return r,fmt.Errorf("empty checksum")}
 r.Hash,e=ffHash(fields[0]);return r,e
}
func ffGitHubRelease(ctx context.Context)(ffRelease,error){
 ffStage("GitHub / Gyan: получение версии и SHA-256")
 r,e:=ffGet(ctx,ffGitHubAPI);if e!=nil{return ffRelease{},e};defer r.Body.Close()
 b,e:=io.ReadAll(io.LimitReader(r.Body,(1<<20)+1));if e!=nil{return ffRelease{},e}
 if len(b)>1<<20{return ffRelease{},fmt.Errorf("oversized release metadata")}
 return ffParseGitHub(b)
}
func ffParseGitHub(b []byte)(ffRelease,error){
 var r struct{Tag string `json:"tag_name"`;Draft,Prerelease bool;Assets []struct{Name,Digest string;URL string `json:"browser_download_url"`;Size int64}}
 if json.Unmarshal(b,&r)!=nil||r.Draft||r.Prerelease||!ffReleaseTag.MatchString(r.Tag){return ffRelease{},fmt.Errorf("invalid GitHub stable release")}
 name:="ffmpeg-"+r.Tag+"-essentials_build.zip";expected:=ffGitHubRoot+r.Tag+"/"+name
 for _,a:=range r.Assets{
  if a.Name!=name{continue}
  if a.URL!=expected||a.Size<=0||a.Size>512<<20||!strings.HasPrefix(a.Digest,"sha256:"){return ffRelease{},fmt.Errorf("invalid GitHub asset metadata or missing SHA-256")}
  h,e:=ffHash(strings.TrimPrefix(a.Digest,"sha256:"));if e!=nil{return ffRelease{},e}
  return ffRelease{r.Tag,expected,h},nil
 }
 return ffRelease{},fmt.Errorf("GitHub release has no essentials ZIP")
}
