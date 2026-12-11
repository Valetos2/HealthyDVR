package main
import("context";"testing";"errors";"net/http/httptest";"encoding/json";"strings")
func TestExportProgress(t *testing.T){
 id:=strings.Repeat("a",32);ctx,finish,e:=exportBegin(context.Background(),id);if e!=nil{t.Fatal(e)}
 defer func(){exportJobs.Lock();delete(exportJobs.m,id);exportJobs.Unlock()}()
 exportStage(ctx,"capture");exportPart(ctx,2,3,7);exportMeasure(ctx,4,10,1024)
 check:=func()exportState{w:=httptest.NewRecorder();(&app{}).serveExportProgress(w,httptest.NewRequest("GET","/export-progress?id="+id,nil));var s exportState;if e:=json.Unmarshal(w.Body.Bytes(),&s);e!=nil{t.Fatal(e)};return s}
 s:=check();if s.Percent==nil||*s.Percent!=40||s.Channel!=7||s.Part!=2||s.Bytes!=1024{t.Fatal(s)}
 exportMeasure(ctx,20,10,2048);s=check();if *s.Percent>=100{t.Fatal("premature success")}
 exportStage(ctx,"finalize");if check().Percent!=nil{t.Fatal("indeterminate stage")}
 finish(nil);s=check();if !s.Done||s.Percent==nil||*s.Percent!=100{t.Fatal(s)}
}
func TestExportProgressCancel(t *testing.T){
 id:=strings.Repeat("b",32);ctx,finish,e:=exportBegin(context.Background(),id);if e!=nil{t.Fatal(e)}
 defer func(){exportJobs.Lock();delete(exportJobs.m,id);exportJobs.Unlock()}()
 w:=httptest.NewRecorder();(&app{}).serveExportProgress(w,httptest.NewRequest("POST","/export-progress?id="+id,nil))
 if !errors.Is(ctx.Err(),context.Canceled){t.Fatal("not canceled")};finish(ctx.Err())
}
func TestProgressTailBound(t *testing.T){var w progressTail;for i:=0;i<100;i++{w.Write([]byte(strings.Repeat("x",1024)))};if len(w.b)!=65536{t.Fatal(len(w.b))}}
