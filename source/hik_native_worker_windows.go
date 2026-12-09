//go:build windows
package main

// Native SDK integration adapted from Dimm (MCT), nvr.10. Isolate all vendor
// DLL calls in a child. This is process isolation, not a security sandbox.
import(
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)
type nativeFrame struct{b []byte;w,h int;stamp uint32}
type nativeAudio struct{b []byte;stamp uint32}
type nativeDecoder struct{
	archive bool
	hc,play *syscall.LazyDLL
	key [17]byte
	hasKey bool
	port int32
	opened,playing bool
	mu sync.Mutex
	frames chan nativeFrame
	audio chan nativeAudio
	failed chan string
	closing chan struct{}
	interval int64
	lastFrame,lastDecoded atomic.Int64
	audioRate,audioChannels,unsupported atomic.Int32
	dataCount,dropCount,audioDrops atomic.Uint64
	ended atomic.Bool
}
func nativePtr[T any](p *T)uintptr{return uintptr(unsafe.Pointer(p))}
func(s *nativeDecoder)n(name string,args ...uintptr)uintptr{v,_,_:=s.hc.NewProc(name).Call(args...);return v}
func(s *nativeDecoder)p(name string,args ...uintptr)uintptr{v,_,_:=s.play.NewProc(name).Call(args...);return v}
func(s *nativeDecoder)nerr(op string)string{return fmt.Sprintf("%s error=%d",op,s.n("NET_DVR_GetLastError"))}
func(s *nativeDecoder)perr(op string)string{return fmt.Sprintf("%s error=%d",op,s.p("PlayM4_GetLastError",uintptr(s.port)))}
func nativeSay(msg string){fmt.Fprintln(os.Stderr,"HIKSDK:"+msg)}
func(s *nativeDecoder)abort(msg string){select{case s.failed<-msg:default:}}
var nativeHCFunctions=[]string{"NET_DVR_Init","NET_DVR_Cleanup","NET_DVR_GetLastError","NET_DVR_GetSDKVersion","NET_DVR_SetConnectTime","NET_DVR_SetReconnect","NET_DVR_Login_V30","NET_DVR_Logout","NET_DVR_SetSDKSecretKey","NET_DVR_RealPlay_V40","NET_DVR_StopRealPlay","NET_DVR_SetSDKInitCfg","NET_DVR_PlayBackByTime_V40","NET_DVR_SetPlayDataCallBack_V40","NET_DVR_PlayBackControl_V40","NET_DVR_StopPlayBack"}
var nativePlayFunctions=[]string{"PlayM4_GetPort","PlayM4_FreePort","PlayM4_SetSecretKey","PlayM4_SetStreamOpenMode","PlayM4_OpenStream","PlayM4_SetDecCallBack","PlayM4_Play","PlayM4_InputData","PlayM4_GetLastError","PlayM4_Stop","PlayM4_CloseStream"}
func nativeDLLs(root string)(*syscall.LazyDLL,*syscall.LazyDLL,error){
	dir:=filepath.Join(root,"sdk")
	if !filepath.IsAbs(dir)||len(dir)>240{return nil,nil,fmt.Errorf("SDK path invalid")}
	if !nativeInspect(dir,nativeManifest).Installed{return nil,nil,fmt.Errorf("SDK integrity check failed")}
	path,e:=syscall.UTF16PtrFromString(dir);if e!=nil{return nil,nil,fmt.Errorf("SDK path invalid")}
	v,_,_:=syscall.NewLazyDLL("kernel32.dll").NewProc("SetDllDirectoryW").Call(nativePtr(path));runtime.KeepAlive(path)
	if v==0{return nil,nil,fmt.Errorf("SetDllDirectory failed")}
	hc,play:=syscall.NewLazyDLL(filepath.Join(dir,"HCNetSDK.dll")),syscall.NewLazyDLL(filepath.Join(dir,"PlayCtrl.dll"))
	for _,d:=range []struct{dll *syscall.LazyDLL;names []string}{{hc,nativeHCFunctions},{play,nativePlayFunctions}}{
		if d.dll.Load()!=nil{return nil,nil,fmt.Errorf("SDK DLL load failed")}
		for _,n:=range d.names{if d.dll.NewProc(n).Find()!=nil{return nil,nil,fmt.Errorf("%s missing",n)}}
	}
	return hc,play,nil
}
func nativeCheck(root string)int{runtime.LockOSThread();defer runtime.UnlockOSThread();_,_,e:=nativeDLLs(root);if e!=nil{nativeSay(e.Error());return 2};return 0}
func(s *nativeDecoder)decoded(port,buf,n,info,r1,r2 uintptr)uintptr{
	if buf==0||info==0{return 0}
	f:=*(*nativeFrameInfo)(unsafe.Pointer(info))
	if f.Type!=3{
		if (f.Type==100||f.Type==101)&&n>0&&n<=65536{
			rate:=f.Rate;if rate<8000{rate=s.audioRate.Load()}
			var b []byte
			if s.audioChannels.Load()<=1{b=nativePCM(unsafe.Slice((*byte)(unsafe.Pointer(buf)),int(n)),f.Type,rate)}
			if len(b)>0{
				s.lastDecoded.Store(time.Now().UnixNano());a:=nativeAudio{b,uint32(f.Stamp)}
				if s.archive{select{case s.audio<-a:case <-s.closing:case <-time.After(2*time.Second):s.abort("archive_audio_queue_full")}}else{select{case s.audio<-a:default:s.audioDrops.Add(1)}}
			}
		}else{s.unsupported.Store(f.Type)}
		return 0
	}
	w,h:=int(f.Width),int(f.Height)
	if w<2||h<2||w>8192||h>8192||w%2!=0||h%2!=0||w*h>16<<20||n!=uintptr(w*h*3/2){s.unsupported.Store(f.Type);return 0}
	now:=time.Now().UnixNano();s.lastDecoded.Store(now)
	if !s.archive{
		old:=s.lastFrame.Load()
		if now-old<s.interval||!s.lastFrame.CompareAndSwap(old,now)||len(s.frames)==cap(s.frames){return 0}
	}
	out:=nativeFrame{append([]byte(nil),unsafe.Slice((*byte)(unsafe.Pointer(buf)),int(n))...),w,h,uint32(f.Stamp)}
	if s.archive{select{case s.frames<-out:case <-s.closing:case <-time.After(2*time.Second):s.abort("archive_frame_queue_full")}}else{select{case s.frames<-out:default:s.dropCount.Add(1)}}
	return 0
}
func(s *nativeDecoder)receive(handle,typ,buf,n,user uintptr)uintptr{
	if s.archive&&typ==12{s.ended.Store(true);return 0}
	if buf==0||n==0||n>32<<20{return 0}
	s.mu.Lock();defer s.mu.Unlock()
	if typ==1{
		if n>=24{b:=unsafe.Slice((*byte)(unsafe.Pointer(buf)),int(n));if string(b[:4])=="HKMI"||binary.LittleEndian.Uint32(b[:4])==0x484B4D49{s.audioChannels.Store(int32(b[14]));s.audioRate.Store(int32(binary.LittleEndian.Uint32(b[16:20])))}}
		if s.opened||s.port>=0{return 0}
		if s.p("PlayM4_GetPort",nativePtr(&s.port))==0{s.abort(s.perr("PlayM4_GetPort"));return 0}
		p:=uintptr(s.port)
		if s.hasKey&&s.p("PlayM4_SetSecretKey",p,1,nativePtr(&s.key[0]),128)==0{s.abort(s.perr("PlayM4_SetSecretKey"));return 0}
		mode,size:=uintptr(0),uintptr(2<<20);if s.archive{mode,size=1,8<<20}
		if s.p("PlayM4_SetStreamOpenMode",p,mode)==0{s.abort(s.perr("PlayM4_SetStreamOpenMode"));return 0}
		if s.p("PlayM4_OpenStream",p,buf,n,size)==0{s.abort(s.perr("PlayM4_OpenStream"));return 0}
		s.opened=true
		if s.p("PlayM4_SetDecCallBack",p,syscall.NewCallback(s.decoded))==0{s.abort(s.perr("PlayM4_SetDecCallBack"));return 0}
		if s.p("PlayM4_Play",p,0)==0{s.abort(s.perr("PlayM4_Play"));return 0}
		s.playing=true;nativeSay("PlayM4_started")
	}else if (typ==2||(s.archive&&typ==3))&&s.playing{
		s.dataCount.Add(uint64(n))
		if s.p("PlayM4_InputData",uintptr(s.port),buf,n)==0{
			if !s.archive{s.dropCount.Add(1);return 0}
			for retry:=0;retry<200;retry++{select{case <-s.closing:return 0;case <-time.After(10*time.Millisecond):};if s.p("PlayM4_InputData",uintptr(s.port),buf,n)!=0{return 0}}
			s.dropCount.Add(1);s.abort("archive_input_buffer_full")
		}
	}
	return 0
}
func nativeWorker(root string)int{
	runtime.LockOSThread();defer runtime.UnlockOSThread()
	dec:=json.NewDecoder(os.Stdin);var r nativeRequest
	if dec.Decode(&r)!=nil||!validNativeKey(r.Key)||r.Channel<1||r.Channel>32||r.Port<1||r.Port>65535||r.Host==""||r.User==""||r.Password==""{nativeSay("invalid_worker_request");return 2}
	media,e:=nativeMediaWriter();if e!=nil{nativeSay("private_media_pipe_invalid");return 2};defer media.Close()
	var bounds atomic.Uint64;bounds.Store(nativeBounds(r.Width,r.Height))
	done:=make(chan struct{})
	go func(){defer close(done);for{var sz nativeSize;if dec.Decode(&sz)!=nil{return};if !r.Archive{bounds.Store(nativeBounds(sz.Width,sz.Height))}}}()
	hc,play,e:=nativeDLLs(root);if e!=nil{nativeSay(e.Error());return 2}
	frameQueue:=1;if r.Archive{frameQueue=4}
	s:=&nativeDecoder{archive:r.Archive,hc:hc,play:play,port:-1,hasKey:r.Key!="",frames:make(chan nativeFrame,frameQueue),audio:make(chan nativeAudio,64),failed:make(chan string,1),closing:make(chan struct{})}
	if r.FPS==5||r.FPS==10{s.interval=int64(time.Second/time.Duration(r.FPS))}
	var pin runtime.Pinner;defer pin.Unpin()
	pin.Pin(&s.port);pin.Pin(&s.key[0]);copy(s.key[:],r.Key);r.Key="";defer clear(s.key[:])
	dir:=filepath.Join(root,"sdk");var cfg [384]byte;copy(cfg[:256],dir+string(os.PathSeparator));pin.Pin(&cfg[0])
	if s.n("NET_DVR_SetSDKInitCfg",2,nativePtr(&cfg[0]))==0{nativeSay(s.nerr("NET_DVR_SetSDKInitCfg"))}
	if s.n("NET_DVR_Init")==0{nativeSay(s.nerr("NET_DVR_Init"));return 2}
	defer s.n("NET_DVR_Cleanup")
	s.n("NET_DVR_SetConnectTime",5000,1);s.n("NET_DVR_SetReconnect",10000,0)
	host,e:=syscall.BytePtrFromString(r.Host);if e!=nil{return 2}
	user,e:=syscall.BytePtrFromString(r.User);if e!=nil{return 2}
	password,e:=syscall.BytePtrFromString(r.Password);if e!=nil{return 2};r.Password=""
	var info nativeDeviceInfo;pin.Pin(host);pin.Pin(user);pin.Pin(password);pin.Pin(&info)
	id:=s.n("NET_DVR_Login_V30",nativePtr(host),uintptr(r.Port),nativePtr(user),nativePtr(password),nativePtr(&info))
	runtime.KeepAlive(host);runtime.KeepAlive(user);runtime.KeepAlive(password)
	if int32(id)<0{nativeSay(s.nerr("NET_DVR_Login_V30"));return 3};defer s.n("NET_DVR_Logout",id)
	// Dimm's proven mapping for digital NVR. Pure analog recorders are a trial,
	// hybrid ID mapping needs separate verification.
	count,first:=int(info.IPLow)+int(info.IPHigh)*256,int(info.StartDigital)
	if count==0{count,first=int(info.Analog),int(info.StartAnalog)}
	if first<1||r.Channel>count{nativeSay(fmt.Sprintf("channel_map_invalid first=%d count=%d",first,count));return 3}
	ch:=first+r.Channel-1;nativeSay(fmt.Sprintf("NET_DVR_Login_V30 ok first=%d count=%d channel=%d",first,count,ch))
	if s.hasKey&&s.n("NET_DVR_SetSDKSecretKey",id,nativePtr(&s.key[0]))==0{nativeSay(s.nerr("NET_DVR_SetSDKSecretKey"));return 4}
	var handle uintptr=^uintptr(0)
	defer func(){
		close(s.closing)
		if int32(handle)>=0{if r.Archive{s.n("NET_DVR_StopPlayBack",handle)}else{s.n("NET_DVR_StopRealPlay",handle)}}
		s.mu.Lock();defer s.mu.Unlock()
		if s.playing{s.p("PlayM4_Stop",uintptr(s.port))}
		if s.opened{s.p("PlayM4_CloseStream",uintptr(s.port))}
		if s.port>=0{s.p("PlayM4_FreePort",uintptr(s.port))}
	}()
	realcb:=syscall.NewCallback(s.receive)
	if r.Archive{
		from,e:=time.Parse(time.RFC3339,r.From);to,e2:=time.Parse(time.RFC3339,r.To)
		if e!=nil||e2!=nil||!to.After(from)||to.Sub(from)>120*time.Second{nativeSay("invalid_archive_interval");return 2}
		vod:=nativeVOD{Stream:nativeStreamInfo{Channel:uint32(ch)},From:nativeTime(from),To:nativeTime(to)}
		vod.Size=uint32(unsafe.Sizeof(vod));vod.Stream.Size=uint32(unsafe.Sizeof(vod.Stream));pin.Pin(&vod)
		nativeSay(fmt.Sprintf("archive_request channel=%d from=%s to=%s",ch,from.UTC().Format("20060102T150405"),to.UTC().Format("20060102T150405")))
		handle=s.n("NET_DVR_PlayBackByTime_V40",id,nativePtr(&vod))
		if int32(handle)<0{nativeSay(s.nerr("NET_DVR_PlayBackByTime_V40"));return 4}
		if s.n("NET_DVR_SetPlayDataCallBack_V40",handle,realcb,0)==0{nativeSay(s.nerr("NET_DVR_SetPlayDataCallBack_V40"));return 4}
		if s.n("NET_DVR_PlayBackControl_V40",handle,1,0,0,0,0)==0{nativeSay(s.nerr("NET_DVR_PLAYSTART"));return 4}
	}else{
		pi:=nativePreviewInfo{Channel:int32(ch),Blocked:1,Reconnect:2};if r.Sub{pi.Stream=1};pin.Pin(&pi)
		handle=s.n("NET_DVR_RealPlay_V40",id,nativePtr(&pi),realcb,0);runtime.KeepAlive(&pi)
		if int32(handle)<0{nativeSay(s.nerr("NET_DVR_RealPlay_V40"));return 4}
	}
	t:=time.NewTicker(time.Second);defer t.Stop();start:=time.Now();firstFrame:=true;lastW,lastH:=0,0
	for{
		select{
		case <-done:return 0
		case msg:=<-s.failed:nativeSay(msg);return 5
		case f:=<-s.frames:
			im,e:=nativeYV12(f.b,f.w,f.h);if e!=nil{continue}
			if !r.FullSize{w,h:=nativeDimensions(bounds.Load());im=nativeScale(im,w,h)}
			if lastW!=f.w||lastH!=f.h{var m [8]byte;binary.LittleEndian.PutUint32(m[:4],uint32(f.w));binary.LittleEndian.PutUint32(m[4:],uint32(f.h));if nativePacket(media,'m',f.stamp,m[:])!=nil{return 5};lastW,lastH=f.w,f.h}
			var b bytes.Buffer
			if jpeg.Encode(&b,im,&jpeg.Options{Quality:75})!=nil||nativePacket(media,'v',f.stamp,b.Bytes())!=nil{return 5}
			firstFrame=false
		case a:=<-s.audio:
			if nativePacket(media,'a',a.stamp,a.b)!=nil{return 5}
		case <-t.C:
			if r.Archive{
				var pos,size uint32;size=4
				if s.n("NET_DVR_PlayBackControl_V40",handle,13,0,0,nativePtr(&pos),nativePtr(&size))!=0{
					if pos==100{s.ended.Store(true)}else if pos==200{nativeSay("archive_playback_error");return 5}
				}
				if firstFrame&&s.ended.Load()&&time.Since(start)>3*time.Second{nativeSay("archive_no_data");return 6}
				if firstFrame&&time.Since(start)>20*time.Second{nativeSay("archive_no_frames_timeout");return 6}
				if !firstFrame&&s.ended.Load()&&len(s.frames)==0&&len(s.audio)==0&&time.Since(time.Unix(0,s.lastDecoded.Load()))>2*time.Second{nativeSay("archive_complete");return 0}
			}
			nativeSay(fmt.Sprintf("stream bytes=%d input_drops=%d other_frame_type=%d audio_drops=%d",s.dataCount.Load(),s.dropCount.Load(),s.unsupported.Load(),s.audioDrops.Load()))
		}
	}
}
