package main
import("context";"os";"path/filepath";"testing";"time")
func TestFFPresenceIndependentOfVersion(t *testing.T){
 ctx,cancel:=context.WithTimeout(context.Background(),time.Second);defer cancel()
 missing:=ffDescribeLocal(ctx,updateState{},"")
 if missing.LocalPresent==nil||*missing.LocalPresent||missing.LocalCheckError{t.Fatal(missing)}
 p:=filepath.Join(t.TempDir(),"ffmpeg.exe");if e:=os.WriteFile(p,[]byte("not an executable"),0700);e!=nil{t.Fatal(e)}
 found:=ffDescribeLocal(ctx,updateState{},p)
 if found.LocalPresent==nil||!*found.LocalPresent||!found.LocalCheckError||found.Installed!=""{t.Fatal(found)}
 running:=ffDescribeLocal(ctx,updateState{Running:true},p)
 if running.LocalPresent==nil||!*running.LocalPresent||running.LocalCheckError||running.Installed!=""{t.Fatal(running)}
}
