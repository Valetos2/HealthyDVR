package main
import("os";"path/filepath";"runtime";"strings";"testing")
func TestPlatformFFmpegCandidates(t *testing.T){
	root:=t.TempDir()
	for _,p:=range ffLocalCandidates(root,"darwin"){if strings.HasSuffix(p,".exe"){t.Fatal("Windows executable on Mac")}}
	p:=filepath.Join(root,"ffmpeg");if e:=os.WriteFile(p,[]byte("synthetic"),0600);e!=nil{t.Fatal(e)}
	if runtime.GOOS!="windows"&&ffExecutable(p,runtime.GOOS){t.Fatal("non-executable file")}
	if e:=os.Chmod(p,0700);e!=nil{t.Fatal(e)}
	if got:=findFFmpeg(root);got!=p{t.Fatal(got)}
}
