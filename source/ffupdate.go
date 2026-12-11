package main

import (
	"archive/zip"
	"context"
	"errors"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const ffURL = "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip"

type updateState struct {
	Running   bool    `json:"running"`
	Canceling bool `json:"canceling,omitempty"`
	RequestURL string `json:"request_url,omitempty"`
	Stage     string  `json:"stage"`
	Error     string  `json:"error,omitempty"`
	Bytes     int64   `json:"bytes"`
	Total     int64   `json:"total"`
	Installed string  `json:"installed"`
	LocalPresent *bool `json:"local_present,omitempty"`
	LocalCheckError bool `json:"local_check_error,omitempty"`
	Latest    string  `json:"latest"`
	Source string `json:"source,omitempty"`
	Speed     float64 `json:"speed"`
	ETA       float64 `json:"eta"`
}

var updateMu sync.Mutex
var updateStatus updateState
var updateCancel context.CancelFunc
func ffStage(name string){
 updateMu.Lock();updateStatus.Stage=name;updateStatus.RequestURL="";updateStatus.Bytes=0;updateStatus.Total=0;updateStatus.Speed=0;updateStatus.ETA=0;updateMu.Unlock()
}
func ffSafeURL(s string)string{u,e:=url.Parse(s);if e!=nil{return "FFmpeg source"};return u.Hostname()+u.EscapedPath()}
func ffRetryDelay(value string,attempt int)time.Duration{
 d:=time.Duration(1<<attempt)*time.Second
 if n,e:=strconv.Atoi(value);e==nil&&n>0{d=time.Duration(min(n,30))*time.Second}else if t,e:=http.ParseTime(value);e==nil&&time.Until(t)>d{d=min(30*time.Second,time.Until(t))}
 return d
}
func ffRetryable(code int)bool{return code==429||code==502||code==503||code==504}
func ffWait(ctx context.Context,d time.Duration)error{select{case <-ctx.Done():return ctx.Err();case <-time.After(d):return nil}}
func ffFinish(e error){
 updateMu.Lock();defer updateMu.Unlock()
 updateStatus.Running=false;updateStatus.Canceling=false;updateCancel=nil
 if errors.Is(e,context.Canceled){updateStatus.Error="";updateStatus.Stage="Отменено"} else if e!=nil{updateStatus.Error=updateStatus.Stage+": "+e.Error();updateStatus.Stage="Ошибка"} else{updateStatus.Error="";updateStatus.Stage="Готово"}
}
func ffLogResult(l *logger,e error){
 if l==nil{return};updateMu.Lock();s:=updateStatus;updateMu.Unlock()
 l.add("INFO","ffmpeg.operation.end",map[string]any{"stage":s.Stage,"error":s.Error,"bytes":s.Bytes,"total":s.Total,"source":s.Source})
 l.close()
}

func ffVersion(ctx context.Context, p string) string {
	if p == "" {
		return ""
	}
	c := exec.CommandContext(ctx, p, "-version")
	configureCommand(c)
	b, e := c.Output()
	if e != nil {
		return ""
	}
	return strings.SplitN(string(b), "\n", 2)[0]
}
// Presence and version execution are separate facts. A slow or broken
// executable is not a missing file. Never infer absence from an empty version.
func ffDescribeLocal(ctx context.Context,s updateState,p string)updateState{
 present:=p!=""
 s.LocalPresent=&present
 s.Installed=""
 s.LocalCheckError=false
 if present&&!s.Running{
  s.Installed=ffVersion(ctx,p)
  s.LocalCheckError=s.Installed==""
 }
 return s
}
func ffGet(ctx context.Context, address string) (*http.Response,error){
 // Record the original public request only, not signed redirect URLs.
 updateMu.Lock();updateStatus.RequestURL=address;updateMu.Unlock()
 c:=http.Client{Timeout:20*time.Minute,Transport:&http.Transport{Proxy:http.ProxyFromEnvironment,TLSHandshakeTimeout:8*time.Second,ResponseHeaderTimeout:10*time.Second,DisableKeepAlives:true},CheckRedirect:func(r *http.Request,via []*http.Request)error{
  if r.URL.Scheme!="https"||len(via)>8{return fmt.Errorf("invalid redirect")};return nil
 }}
 for attempt:=0;attempt<3;attempt++{
  q,e:=http.NewRequestWithContext(ctx,"GET",address,nil);if e!=nil{return nil,e}
  r,e:=c.Do(q);delay:=ffRetryDelay("",attempt)
  if e==nil{
   if r.StatusCode==200{return r,nil}
   delay=ffRetryDelay(r.Header.Get("Retry-After"),attempt)
   code:=r.StatusCode;source:=ffSafeURL(r.Request.URL.String());r.Body.Close()
   e=fmt.Errorf("%s: HTTP %d",source,code)
   if !ffRetryable(code)||attempt==2{return nil,e}
  }else{
   if ctx.Err()!=nil{return nil,ctx.Err()}
   e=fmt.Errorf("%s: сетевая ошибка (%T)",ffSafeURL(address),e)
   if attempt==2{return nil,e}
  }
  if e=ffWait(ctx,delay);e!=nil{return nil,e}
 }
 return nil,fmt.Errorf("FFmpeg request failed")
}
func ffText(ctx context.Context, u string) (string, error) {
	r, e := ffGet(ctx, u)
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, 4096))
	return strings.TrimSpace(string(b)), e
}
func (a *app) serveFFmpeg(w http.ResponseWriter, r *http.Request) {
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	if runtime.GOOS=="darwin"{
		// Never download a Windows FFmpeg build on macOS.
		if r.Method!=http.MethodGet{reply(map[string]string{"error":"macOS: установите или обновите FFmpeg через Homebrew (brew install ffmpeg / brew upgrade ffmpeg)"});return}
		ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
		reply(ffDescribeLocal(ctx,updateState{Stage:"macOS: FFmpeg устанавливается отдельно через Homebrew"},findFFmpeg(a.root)));return
	}
	if r.Method==http.MethodPost&&r.URL.Query().Get("action")=="import"{a.serveFFImport(w,r);return}
	updateMu.Lock()
	if r.Method == "GET" {
		s := updateStatus
		updateMu.Unlock()
		ctx,c:=context.WithTimeout(r.Context(),5*time.Second)
		defer c()
		reply(ffDescribeLocal(ctx,s,findFFmpeg(a.root)))
		return
	}
	if r.Method != "POST" {
		updateMu.Unlock()
		http.Error(w, "Method", 405)
		return
	}
	var q struct{ Action,Source string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q) != nil {
		updateMu.Unlock()
		http.Error(w, "Bad request", 400)
		return
	}
	if q.Action=="cancel"{
		if updateStatus.Running&&updateCancel!=nil{updateStatus.Canceling=true;updateCancel()}
		s:=updateStatus;updateMu.Unlock();reply(s);return
	}
	if updateStatus.Running {
		updateMu.Unlock()
		reply(map[string]string{"error": "FFmpeg: операция уже выполняется"})
		return
	}
	if q.Source!=""&&q.Source!="auto"&&q.Source!="gyan"&&q.Source!="github"{updateMu.Unlock();http.Error(w,"Bad source",400);return}
	if q.Action != "check" && q.Action != "install" && q.Action != "rollback" {
		updateMu.Unlock()
		http.Error(w, "Bad action", 400)
		return
	}
	if q.Action != "check" && (a.activeStreams() || a.jobCount() > 0) {
		updateMu.Unlock()
		reply(map[string]string{"error": "Остановите все камеры перед обновлением"})
		return
	}
	updateStatus=updateState{Running:true,Stage:"Подготовка"}
	done:=a.jobStart()
	base:=context.Background();if a.life!=nil{base=a.life.ctx}
	ctx,cancel:=context.WithTimeout(base,20*time.Minute);updateCancel=cancel
	updateMu.Unlock()
	go func(){
	 defer done();defer cancel()
	 l,_:=a.newLogger("ffmpeg-update")
	 if l!=nil{l.add("INFO","ffmpeg.operation.start",q.Action)}
	 e:=a.updateFF(ctx,q.Action,q.Source)
	 if e!=nil&&ctx.Err()!=nil{e=ctx.Err()}
	 ffFinish(e);ffLogResult(l,e)
	}()
	reply(map[string]bool{"ok": true})
}
func (a *app) updateFF(ctx context.Context, action string, sources ...string) error {
	target := filepath.Join(a.root, "ffmpeg.exe")
	backup := strings.TrimSuffix(target, ".exe") + ".previous.exe"
	if action == "rollback" {
		ffStage("Проверка предыдущей версии")
		if ffVersion(ctx, backup) == "" {
			return fmt.Errorf("Нет рабочей предыдущей версии")
		}
		if ctx.Err()!=nil{return ctx.Err()}
		return replaceFF(target, backup, true)
	}
	source:="auto";if len(sources)>0&&sources[0]!=""{source=sources[0]}
	order:=[]string{"gyan","github"};if source!="auto"{order=[]string{source}}
	var failures []string
	for _,provider:=range order{
		if ctx.Err()!=nil{return ctx.Err()}
		updateMu.Lock();updateStatus.Source=provider;updateStatus.Latest="";updateMu.Unlock()
		var release ffRelease
		var e error
		meta,cancel:=context.WithTimeout(ctx,25*time.Second)
		if provider=="github"{release,e=ffGitHubRelease(meta)}else{release,e=ffGyanRelease(meta,action=="check")}
		cancel()
		if ctx.Err()!=nil{return ctx.Err()}
		if e!=nil{failures=append(failures,provider+": "+e.Error());continue}
		updateMu.Lock();updateStatus.Latest=release.Version;updateMu.Unlock()
		if action=="check"{return nil}
		dir,e:=os.MkdirTemp(a.root,"ffmpeg-update-");if e!=nil{return e}
		zpath:=filepath.Join(dir,"download.zip")
		e=ffDownload(ctx,zpath,release.URL)
		if e!=nil{os.RemoveAll(dir);failures=append(failures,provider+": "+e.Error());continue}
		// Once downloaded, integrity or validation errors are terminal, not
		// silently bypassed by selecting a different package.
		e=a.installFFZip(ctx,zpath,dir,release.Hash)
		os.RemoveAll(dir);return e
	}
	if ctx.Err()!=nil{return ctx.Err()}
	return fmt.Errorf("%s",strings.Join(failures,"; "))
}
func ffDownload(ctx context.Context,dst,address string)error{
 for attempt:=0;attempt<2;attempt++{
  ffStage("Загрузка ZIP")
  r,e:=ffGet(ctx,address);if e!=nil{return e}
  if r.ContentLength>512<<20{r.Body.Close();return fmt.Errorf("archive too large")}
  f,e:=os.Create(dst);if e!=nil{r.Body.Close();return e}
  updateMu.Lock();updateStatus.Total=r.ContentLength;updateMu.Unlock()
  buf:=make([]byte,128<<10);var total int64;started:=time.Now();var readErr error
  for{
   n,er:=r.Body.Read(buf)
   if n>0{
    total+=int64(n);if total>512<<20{f.Close();r.Body.Close();return fmt.Errorf("archive too large")}
    if _,e=f.Write(buf[:n]);e!=nil{f.Close();r.Body.Close();return e}
    updateMu.Lock();updateStatus.Bytes=total;updateStatus.Speed=float64(total)/max(.001,time.Since(started).Seconds());if updateStatus.Total>total{updateStatus.ETA=float64(updateStatus.Total-total)/updateStatus.Speed};updateMu.Unlock()
   }
   if er!=nil{if er!=io.EOF{readErr=er};break}
  }
  r.Body.Close();if e=f.Close();e!=nil{return e}
  if ctx.Err()!=nil{return ctx.Err()}
  if readErr==nil&&(r.ContentLength<0||total==r.ContentLength){return nil}
  if attempt==1{return fmt.Errorf("%s: загрузка прервана (%d bytes)",ffSafeURL(address),total)}
  if e=ffWait(ctx,time.Second);e!=nil{return e}
 }
 return fmt.Errorf("download incomplete")
}
type ffContextReader struct{ctx context.Context;r io.Reader}
func(r ffContextReader)Read(b []byte)(int,error){if e:=r.ctx.Err();e!=nil{return 0,e};return r.r.Read(b)}
func(a *app)installFFZip(ctx context.Context,zpath,dir string,expected []byte)error{
 ffStage("Проверка SHA-256 ZIP")
 f,e:=os.Open(zpath);if e!=nil{return e}
 h:=sha256.New();n,e:=io.Copy(h,io.LimitReader(ffContextReader{ctx,f},(512<<20)+1));f.Close()
 if e!=nil{return e};if n>512<<20||!strings.EqualFold(hex.EncodeToString(h.Sum(nil)),hex.EncodeToString(expected)){return fmt.Errorf("SHA-256 mismatch")}
 if ctx.Err()!=nil{return ctx.Err()}
 ffStage("Распаковка")
	z, e := zip.OpenReader(zpath)
	if e != nil {
		return e
	}
	defer z.Close()
	newExe := filepath.Join(dir, "ffmpeg.exe")
	found := false
	for _, f := range z.File {
		if path.Base(f.Name) != "ffmpeg.exe" {
			continue
		}
		if found || !f.Mode().IsRegular() || f.UncompressedSize64 > 512<<20 {
			return fmt.Errorf("unexpected ZIP contents")
		}
		found = true
		in, e := f.Open()
		if e != nil {
			return e
		}
		out, e := os.OpenFile(newExe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			in.Close()
			return e
		}
		n,e:=io.Copy(out,io.LimitReader(ffContextReader{ctx,in},(512<<20)+1))
		ce := out.Close()
		in.Close()
		if e != nil {
			return e
		}
		if ce != nil {return ce}
		if n>512<<20||uint64(n)!=f.UncompressedSize64{return fmt.Errorf("unexpected extracted size")}
	}
	ffStage("Проверка исполняемого файла и декодеров")
	if ctx.Err()!=nil{return ctx.Err()}
	if !found || ffVersion(ctx, newExe) == "" {
		return fmt.Errorf("FFmpeg test failed")
	}
	c := exec.CommandContext(ctx, newExe, "-hide_banner", "-decoders")
	configureCommand(c)
	b, e := c.Output()
	if e != nil || !strings.Contains(string(b), "hevc") || !strings.Contains(string(b), "h264") {
		return fmt.Errorf("required decoders missing")
	}
	if a.activeStreams() {
		return fmt.Errorf("Камеры запущены; остановите их и повторите обновление")
	}
	if ctx.Err()!=nil{return ctx.Err()}
	ffStage("Замена установленной версии")
	return replaceFF(filepath.Join(a.root,"ffmpeg.exe"),newExe,false)
}
func replaceFF(target, src string, rollback bool) error {
	backup := strings.TrimSuffix(target, ".exe") + ".previous.exe"
	tmp := target + ".swap"
	if _, e := os.Stat(tmp); e == nil {
		return fmt.Errorf("temporary swap already exists")
	}
	had := false
	if _, e := os.Stat(target); e == nil {
		if e = os.Rename(target, tmp); e != nil {
			return e
		}
		had = true
	}
	if e := os.Rename(src, target); e != nil {
		if had {
			_ = os.Rename(tmp, target)
		}
		return e
	}
	if had {
		if !rollback {
			_ = os.Remove(backup)
		}
		if e := os.Rename(tmp, backup); e != nil {
			return fmt.Errorf("Installed, backup kept as .swap: %w", e)
		}
	}
	return nil
}

func(a *app)serveFFImport(w http.ResponseWriter,r *http.Request){
 reply:=func(e error){if e!=nil{_ =json.NewEncoder(w).Encode(map[string]string{"error":e.Error()})}else{_ =json.NewEncoder(w).Encode(map[string]bool{"ok":true})}}
 if runtime.GOOS!="windows"{reply(fmt.Errorf("Windows only"));return}
 expected,e:=hex.DecodeString(strings.TrimSpace(r.Header.Get("X-FFmpeg-SHA256")));if e!=nil||len(expected)!=32{reply(fmt.Errorf("Укажите SHA-256 ZIP из доверенного источника"));return}
 updateMu.Lock()
 if updateStatus.Running||a.activeStreams()||a.jobCount()>0{updateMu.Unlock();reply(fmt.Errorf("Остановите камеры и дождитесь завершения операций"));return}
 ctx,cancel:=context.WithTimeout(r.Context(),20*time.Minute);updateCancel=cancel
 updateStatus=updateState{Running:true,Stage:"Приём локального ZIP"}
 done:=a.jobStart();updateMu.Unlock();defer done();defer cancel()
 l,_:=a.newLogger("ffmpeg-import");if l!=nil{l.add("INFO","ffmpeg.operation.start","local ZIP, user supplied expected SHA256")}
 e=func()error{
  dir,e:=os.MkdirTemp(a.root,"ffmpeg-import-");if e!=nil{return e};defer os.RemoveAll(dir)
  p:=filepath.Join(dir,"download.zip");out,e:=os.Create(p);if e!=nil{return e}
  _,e=io.Copy(out,ffContextReader{ctx,http.MaxBytesReader(w,r.Body,512<<20)});ce:=out.Close();if e!=nil{return e};if ce!=nil{return ce}
  if ctx.Err()!=nil{return ctx.Err()}
  return a.installFFZip(ctx,p,dir,expected)
 }()
 if e!=nil&&ctx.Err()!=nil{e=ctx.Err()}
 ffFinish(e);ffLogResult(l,e);reply(e)
}
