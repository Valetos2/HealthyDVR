package main
import("context";"errors";"net/http/httptest";"strings";"testing";"encoding/json";"fmt")
func TestFFCancelState(t *testing.T){
 ctx,cancel:=context.WithCancel(context.Background());defer cancel()
 updateMu.Lock();prev,pc:=updateStatus,updateCancel;updateStatus=updateState{Running:true,Stage:"metadata"};updateCancel=cancel;updateMu.Unlock()
 defer func(){updateMu.Lock();updateStatus,updateCancel=prev,pc;updateMu.Unlock()}()
 w:=httptest.NewRecorder();(&app{}).serveFFmpeg(w,httptest.NewRequest("POST","/ffmpeg",strings.NewReader("{\"Action\":\"cancel\"}")))
 // Mac intentionally rejects Windows updater calls.
 if ctx.Err()==nil{if strings.Contains(w.Body.String(),"Homebrew"){t.Skip("Windows updater")};t.Fatal(w.Body.String())}
 var s updateState;if json.Unmarshal(w.Body.Bytes(),&s)!=nil||!s.Running||!s.Canceling{t.Fatal(w.Body.String())}
 ffFinish(fmt.Errorf("request: %w",ctx.Err()));updateMu.Lock();s=updateStatus;updateMu.Unlock()
 if s.Running||s.Canceling||s.Error!=""||s.Stage!="Отменено"{t.Fatal(s)}
}
func TestFFContextReader(t *testing.T){
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 r:=ffContextReader{ctx,strings.NewReader("test")};if _,e:=r.Read(make([]byte,4));!errors.Is(e,context.Canceled){t.Fatal(e)}
}
