package main
import("bufio";"bytes";"context";"encoding/json";"errors";"fmt";"io";"math";"net/http";"os/exec";"regexp";"strconv";"strings";"sync";"time")
type exportState struct{
 Stage string
 Percent *float64
 Part,Parts,Channel int
 Bytes int64
 Elapsed float64
 Done,Canceled,Failed bool
}
type exportJob struct{state exportState;started,finished time.Time;cancel context.CancelFunc}
type exportContextKey struct{}
var exportJobs=struct{sync.Mutex;m map[string]*exportJob}{m:map[string]*exportJob{}}
var exportID=regexp.MustCompile("^[a-f0-9]{32}$")
func exportCleanup(){
 for id,j:=range exportJobs.m{if !j.finished.IsZero()&&time.Since(j.finished)>5*time.Minute{delete(exportJobs.m,id)}}
}
func exportBegin(ctx context.Context,id string)(context.Context,func(error),error){
 if id==""{return ctx,func(error){},nil}
 if !exportID.MatchString(id){return ctx,nil,errors.New("invalid export job id")}
 exportJobs.Lock();defer exportJobs.Unlock();exportCleanup()
 if len(exportJobs.m)>=64{var oldest string;var t time.Time;for k,j:=range exportJobs.m{if !j.finished.IsZero()&&(oldest==""||j.finished.Before(t)){oldest=k;t=j.finished}};if oldest!=""{delete(exportJobs.m,oldest)}}
 if len(exportJobs.m)>=64||exportJobs.m[id]!=nil{return ctx,nil,errors.New("export job unavailable")}
 c,cancel:=context.WithCancel(ctx);j:=&exportJob{state:exportState{Stage:"Подготовка"},started:time.Now(),cancel:cancel};exportJobs.m[id]=j
 return context.WithValue(c,exportContextKey{},j),func(e error){
  exportJobs.Lock();defer exportJobs.Unlock()
  j.state.Done=true;j.state.Canceled=errors.Is(e,context.Canceled)||c.Err()!=nil&&e!=nil;j.state.Failed=e!=nil&&!j.state.Canceled
  if e==nil{p:=100.0;j.state.Percent=&p;j.state.Stage="Готово"}else{j.state.Percent=nil;if j.state.Canceled{j.state.Stage="Отменено"}else{j.state.Stage="Ошибка"}}
  j.finished=time.Now();cancel()
 },nil
}
func exportChange(ctx context.Context,fn func(*exportState)){
 j,_:=ctx.Value(exportContextKey{}).(*exportJob);if j==nil{return};exportJobs.Lock();defer exportJobs.Unlock();if !j.state.Done{fn(&j.state)}
}
func exportStage(ctx context.Context,name string){exportChange(ctx,func(s *exportState){s.Stage=name;s.Percent=nil;s.Bytes=0})}
func exportPart(ctx context.Context,i,n,ch int){exportChange(ctx,func(s *exportState){s.Part=i;s.Parts=n;s.Channel=ch})}
func exportMeasure(ctx context.Context,done,total float64,b int64){
 exportChange(ctx,func(s *exportState){s.Bytes=b;if total>0&&!math.IsNaN(done)&&!math.IsInf(done,0){p:=math.Max(0,math.Min(99.9,100*done/total));if s.Percent==nil||p>*s.Percent{s.Percent=&p}}})
}
func(a *app)serveExportProgress(w http.ResponseWriter,r *http.Request){
 id:=r.URL.Query().Get("id");if !exportID.MatchString(id){http.Error(w,"Bad id",400);return}
 exportJobs.Lock();defer exportJobs.Unlock();exportCleanup()
 j:=exportJobs.m[id];if j==nil{_ =json.NewEncoder(w).Encode(exportState{Stage:"Подготовка"});return}
 if r.Method==http.MethodPost{if !j.state.Done{j.cancel()}}else if r.Method!=http.MethodGet{http.Error(w,"Method",405);return}
 s:=j.state;end:=time.Now();if !j.finished.IsZero(){end=j.finished};s.Elapsed=end.Sub(j.started).Seconds()
 _ =json.NewEncoder(w).Encode(s)
}
// FFmpeg's structured out_time_us is output media time, not elapsed wall time.
// Keep a bounded diagnostic tail; never mix progress and stderr.
type progressTail struct{b []byte}
func(t *progressTail)Write(p []byte)(int,error){n:=len(p);if n>=65536{t.b=append(t.b[:0],p[n-65536:]...)}else{if len(t.b)+n>65536{t.b=append(t.b[:0],t.b[len(t.b)+n-65536:]...)};t.b=append(t.b,p...)};return n,nil}
func exportFF(ctx context.Context,ff,dir string,args []string,duration float64)([]byte,error){
 args=append([]string{"-progress","pipe:1","-nostats"},args...)
 cmd:=exec.CommandContext(ctx,ff,args...);cmd.Dir=dir;configureCommand(cmd)
 out,e:=cmd.StdoutPipe();if e!=nil{return nil,e}
 var tail progressTail;cmd.Stderr=&tail
 if e=cmd.Start();e!=nil{return nil,e}
 sc:=bufio.NewScanner(out);sc.Buffer(make([]byte,4096),65536)
 for sc.Scan(){k,v,ok:=strings.Cut(sc.Text(),"=");if ok&&k=="out_time_us"{if us,e:=strconv.ParseInt(v,10,64);e==nil{exportMeasure(ctx,float64(us)/1e6,duration,0)}}}
 _,_=io.Copy(io.Discard,out);e=cmd.Wait();if e==nil&&sc.Err()!=nil{e=sc.Err()}
 return bytes.Clone(tail.b),e
}
func exportValidate(path string)error{d,e:=mp4VideoDuration(path);if e!=nil{return fmt.Errorf("MP4 validation: %w",e)};if d<=0{return errors.New("empty MP4 video track")};return nil}
