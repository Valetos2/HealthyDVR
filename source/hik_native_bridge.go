package main
import(
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)
// Dimm nvr.10-derived SDK adapter. No secrets in command line, settings or
// stderr. Media (including live audio) uses a private inherited pipe.
var nativeDiagnostic=regexp.MustCompile("^[A-Za-z0-9_.= -]{1,180}$")
func(a *app)nativeCapture(parent context.Context,o Options,u *url.URL,l *logger,full bool,sink func(byte,uint32,[]byte)error)(int64,error){
	if runtime.GOOS!="windows"{return 0,errors.New("Hikvision SDK требует Windows x64")}
	if !validNativeKey(o.EncryptionKey)||nativePort(o)<1||nativePort(o)>65535||o.Channel<1||o.Channel>32||o.User==""||o.Password==""{return 0,errors.New("Проверьте канал, порт SDK, учётные данные и ключ")}
	release,e:=nativeReserve();if e!=nil{return 0,e};defer release()
	if _,e=os.Stat(filepath.Join(a.root,"sdk","HCNetSDK.dll"));e!=nil{return 0,errors.New("Установите Hikvision SDK в настройках")}
	ctx,cancel:=context.WithCancelCause(parent);defer cancel(nil)
	if o.Archive{
		from,e:=time.Parse(time.RFC3339,o.From);to,e2:=time.Parse(time.RFC3339,o.To)
		if e!=nil||e2!=nil||!to.After(from)||to.Sub(from)>120*time.Second{return 0,errors.New("SDK: неверный интервал архива")}
		timer:=time.AfterFunc(2*to.Sub(from)+45*time.Second,func(){cancel(errors.New("SDK: истекло время получения архива"))});defer timer.Stop()
	}
	exe,e:=os.Executable();if e!=nil{return 0,e}
	cmd:=exec.Command(exe,"--hik-native-worker");cmd.Dir=filepath.Join(a.root,"sdk");configureCommand(cmd)
	in,e:=cmd.StdinPipe();if e!=nil{return 0,e};defer in.Close()
	media,releaseMedia,e:=nativePipe(cmd);if e!=nil{return 0,e};defer media.Close()
	errout,e:=cmd.StderrPipe();if e!=nil{releaseMedia();return 0,e}
	e=cmd.Start();releaseMedia();if e!=nil{return 0,errors.New("Не удалось запустить SDK worker")}
	l.add("INFO","hik.native.start",map[string]any{"channel":o.Channel,"sub":o.Sub,"port":nativePort(o),"archive":o.Archive,"key_present":o.EncryptionKey!="","fps":o.PreviewFPS})
	var lastFrame atomic.Int64;lastFrame.Store(time.Now().UnixNano())
	var frameCount atomic.Int64
	var lastDiag atomic.Value;lastDiag.Store("")
	errDone:=make(chan struct{})
	go func(){
		defer close(errDone);sc:=bufio.NewScanner(errout);sc.Buffer(make([]byte,1024),8192)
		for sc.Scan(){
			line,ok:=strings.CutPrefix(sc.Text(),"HIKSDK:");if !ok||!nativeDiagnostic.MatchString(line){continue}
			l.add("INFO","hik.native.sdk",line)
			if !strings.HasPrefix(line,"stream bytes="){lastDiag.Store(line)}
			if !o.Archive{
				var bytes,drop int64
				if n,_:=fmt.Sscanf(line,"stream bytes=%d input_drops=%d",&bytes,&drop);n==2{a.update(func(s *Stats){s.Bytes=bytes;s.Dropped=drop})}
			}
		}
		_,_=io.Copy(io.Discard,errout)
	}()
	finished:=make(chan struct{});defer close(finished)
	go func(){
		select{case <-finished:return;case <-ctx.Done():}
		_ =in.Close()
		select{case <-finished:case <-time.After(4*time.Second):_ =cmd.Process.Kill()}
	}()
	size:=nativeBounds(o.PreviewWidth,o.PreviewHeight)
	if !o.Archive{if v:=a.previewSize.Load();v!=0{size=v}}
	w,h:=nativeDimensions(size)
	req:=nativeRequest{Host:u.Hostname(),User:o.User,Password:o.Password,Key:o.EncryptionKey,Port:nativePort(o),Channel:o.Channel,FPS:o.PreviewFPS,Width:w,Height:h,Sub:o.Sub,Archive:o.Archive,FullSize:full,From:o.From,To:o.To}
	go func(){
		enc:=json.NewEncoder(in)
		if enc.Encode(req)!=nil{cancel(errors.New("SDK worker: IPC request failed"));return}
		req.Password="";req.Key="";req.User=""
		t:=time.NewTicker(250*time.Millisecond);defer t.Stop()
		for{select{case <-finished:return;case <-ctx.Done():return;case <-t.C:
			if o.Archive{continue}
			if v:=a.previewSize.Load();v!=0&&v!=size{w,h:=nativeDimensions(v);if enc.Encode(nativeSize{w,h})!=nil{cancel(errors.New("SDK worker: resize IPC failed"));return};size=v;l.add("INFO","hik.native.resize",map[string]int{"width":w,"height":h})}
		}}
	}()
	go func(){
		t:=time.NewTicker(time.Second);defer t.Stop();start:=time.Now();var prev int64;prevAt:=start
		for{select{case <-finished:return;case <-ctx.Done():return;case <-t.C:
			now:=time.Now();n:=frameCount.Load();limit:=20*time.Second;if n==0{limit=30*time.Second}
			if now.Sub(time.Unix(0,lastFrame.Load()))>limit{cancel(errors.New("SDK: нет декодированных кадров"));return}
			if !o.Archive{
				a.update(func(s *Stats){s.Elapsed=now.Sub(start).Seconds();s.FPS=float64(n-prev)/now.Sub(prevAt).Seconds();if n>0{s.State="Приём Hikvision SDK"};if s.Elapsed>0{s.Kbps=float64(s.Bytes)*8/1000/s.Elapsed}})
			}
			prev,prevAt=n,now
		}}
	}()
	var readErr error
	for{
		k,stamp,b,e:=nativeRead(media)
		if e!=nil{if e!=io.EOF{readErr=e;cancel(e)};break}
		if k=='v'{frameCount.Add(1);lastFrame.Store(time.Now().UnixNano())}
		if e=sink(k,stamp,b);e!=nil{readErr=e;cancel(e);break}
	}
	// Once media ends, worker may still be in native logout. Always bound
	// cleanup; don't let a DLL that hung in a deferred cleanup hang the UI.
	_ =in.Close()
	if readErr!=nil||ctx.Err()!=nil{_ =media.Close()}
	waited:=make(chan error,1)
	go func(){waited<-cmd.Wait()}()
	var waitErr error
	select{case waitErr=<-waited:case <-time.After(5*time.Second):_ =cmd.Process.Kill();waitErr=<-waited}
	<-errDone
	n:=frameCount.Load()
	code:=-1;if cmd.ProcessState!=nil{code=cmd.ProcessState.ExitCode()}
	l.add("INFO","hik.native.exit",map[string]any{"exit_code":code,"frames":n,"error":waitErr!=nil})
	if parent.Err()!=nil{return n,parent.Err()}
	if ctx.Err()!=nil{return n,context.Cause(ctx)}
	if readErr!=nil{return n,readErr}
	if waitErr!=nil||n==0{
		msg,_:=lastDiag.Load().(string);if msg==""{msg="нет кадров или worker завершился"}
		return n,fmt.Errorf("SDK: %s",msg)
	}
	return n,nil
}
func(a *app)runNativeLive(ctx context.Context,o Options,u *url.URL,l *logger)error{
	a.update(func(s *Stats){s.Decoder="Hikvision PlayCtrl";s.Codec="auto";s.State="Hikvision SDK: подключение"})
	for attempt:=0;;attempt++{
		n,e:=a.nativeCapture(ctx,o,u,l,false,func(k byte,_ uint32,b []byte)error{
			switch k{
			case 'm':w,h:=int(binary.LittleEndian.Uint32(b[:4])),int(binary.LittleEndian.Uint32(b[4:]));a.update(func(s *Stats){s.SourceWidth=w;s.SourceHeight=h;s.SARNum=0;s.SARDen=0})
			case 'a':a.addAudio(b);a.update(func(s *Stats){s.Audio++})
			case 'v':w,h:=jpegSize(b);if w==0||h==0{return errors.New("SDK: invalid JPEG")};a.setFrame(b,w,h)
			}
			return nil
		})
		if ctx.Err()!=nil{return nil}
		if n==0||attempt>=3{if e==nil{e=errors.New("SDK worker завершился")};return e}
		delay:=time.Duration(1<<attempt)*time.Second
		l.add("WARN","hik.native.reconnect",map[string]any{"attempt":attempt+1,"delay":delay.Seconds()})
		a.update(func(s *Stats){s.Reconnects++;s.State="Переподключение Hikvision SDK…"})
		select{case <-ctx.Done():return nil;case <-time.After(delay):}
	}
}
type nativeTimedAudio struct{stamp uint32;data []byte}
func nativeAlignAudio(packets []nativeTimedAudio,first uint32,seconds float64)[]byte{
	if len(packets)==0||seconds<=0||seconds>120{return nil}
	n:=int(math.Ceil(seconds*8000));b:=make([]byte,n);for i:=range b{b[i]=255};has:=false
	for _,p:=range packets{off:=int64(int32(p.stamp-first))*8;d:=p.data;if off<0{if -off>=int64(len(d)){continue};d=d[-off:];off=0};if off<int64(n){copy(b[off:],d);has=true}}
	if !has{return nil};return b
}
func(a *app)nativeClip(ctx context.Context,o Options)(out clipResult,err error){
	from,e:=time.Parse(time.RFC3339,o.From);to,e2:=time.Parse(time.RFC3339,o.To)
	if e!=nil||e2!=nil||!to.After(from)||to.Sub(from)>maxClipSeconds*time.Second{return out,errors.New("SDK: invalid clip interval")}
	select{case hikClipSlots<-struct{}{}:case <-ctx.Done():return out,ctx.Err()}
	defer func(){<-hikClipSlots}()
	done:=a.jobStart();defer done()
	u,e:=baseURL(o.Address);if e!=nil{return out,e}
	l,e:=a.newLogger(fmt.Sprintf("native-clip-ch%d",o.Channel));if e!=nil{return out,e};defer l.close()
	defer func(){if err!=nil{l.add("ERROR","hik.native.clip.error",err.Error())}}()
	out.Folder=l.folder;o.Archive=true;o.Sub=false;o.PreviewWidth=960;o.PreviewHeight=540
	var first uint32;var audio []nativeTimedAudio;total,atotal:=0,0
	_,e=a.nativeCapture(ctx,o,u,l,false,func(k byte,stamp uint32,b []byte)error{
		switch k{
		case 'm':return nil
		case 'a':atotal+=len(b);if atotal>2<<20{return errors.New("archive audio limit")};audio=append(audio,nativeTimedAudio{stamp,b});return nil
		case 'v':
			w,h:=jpegSize(b);if w==0||h==0{return errors.New("invalid SDK JPEG")}
			if len(out.Frames)==0{first=stamp;out.Picture=pictureInfo{Width:w,Height:h}}
			t:=float64(int32(stamp-first))/1000;if t<0||(len(out.Times)>0&&t<out.Times[len(out.Times)-1]){return errors.New("nonmonotonic SDK video timestamps")}
			if t>=to.Sub(from).Seconds(){return nil}
			total+=len(b);if total>64<<20||len(out.Frames)>=4096{return errors.New("archive clip exceeds memory limit")}
			out.Frames=append(out.Frames,b);out.Times=append(out.Times,t)
		}
		return nil
	})
	if e!=nil{return out,e};if len(out.Frames)==0{return out,errors.New("SDK архив: нет кадров")}
	end:=out.Times[len(out.Times)-1];if end>0{out.FPS=float64(len(out.Frames)-1)/end}
	tail:=end+.1;if out.FPS>0{tail=end+1/out.FPS};tail=math.Min(to.Sub(from).Seconds(),tail)
	out.Audio=nativeAlignAudio(audio,first,tail);out.Warning="SDK TEST: время относительно первого кадра; абсолютная привязка требует проверки"
	if tail<to.Sub(from).Seconds()-.2{out.Warning+=fmt.Sprintf("; получено %.2f с",tail)}
	l.add("INFO","hik.native.clip.end",map[string]any{"frames":len(out.Frames),"duration":tail,"audio_bytes":len(out.Audio)})
	out.Events=l.snapshot();return out,nil
}
