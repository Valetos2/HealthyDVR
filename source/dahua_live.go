package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const dahuaMaxMessage=8<<20
type dahuaWS struct{conn net.Conn;r *bufio.Reader;mu sync.Mutex; onPong func(); control *dahuaControl}
func dialDahuaWS(ctx context.Context,u *url.URL,cookie string)(*dahuaWS,error){
	host:=u.Host;if u.Port()==""{host=net.JoinHostPort(u.Hostname(),"80")}
	conn,e:=(&net.Dialer{Timeout:8*time.Second}).DialContext(ctx,"tcp",host)
	if e!=nil{return nil,fmt.Errorf("%w: Dahua WebSocket: connect failed",errDahuaNetwork)}
	ok:=false;defer func(){if !ok{conn.Close()}}()
	stop:=context.AfterFunc(ctx,func(){conn.Close()});defer stop()
	_ =conn.SetDeadline(time.Now().Add(12*time.Second))
	var nonce [16]byte;if _,e=rand.Read(nonce[:]);e!=nil{return nil,e}
	key:=base64.StdEncoding.EncodeToString(nonce[:])
	req,e:=http.NewRequest("GET",u.String()+"/httpprivateoverwebsocket",nil);if e!=nil{return nil,e}
	req.Header.Set("Connection","Upgrade");req.Header.Set("Upgrade","websocket")
	req.Header.Set("Sec-WebSocket-Version","13");req.Header.Set("Sec-WebSocket-Key",key)
	req.Header.Set("Origin",u.String());req.AddCookie(&http.Cookie{Name:"WebClientHttpSessionID",Value:cookie})
	if e=req.Write(conn);e!=nil{return nil,fmt.Errorf("%w: Dahua WebSocket: upgrade write failed",errDahuaNetwork)}
	br:=bufio.NewReader(conn)
	res,e:=http.ReadResponse(br,req);if e!=nil{if dahuaTransient(e){return nil,fmt.Errorf("%w: WebSocket upgrade interrupted",errDahuaNetwork)};return nil,errors.New("Dahua WebSocket: invalid upgrade response")}
	hash:=sha1.Sum([]byte(key+"258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if res.StatusCode!=101||!strings.EqualFold(res.Header.Get("Upgrade"),"websocket")||res.Header.Get("Sec-WebSocket-Accept")!=base64.StdEncoding.EncodeToString(hash[:])||res.Header.Get("Sec-WebSocket-Extensions")!=""{return nil,fmt.Errorf("Dahua WebSocket: upgrade rejected (HTTP %d)",res.StatusCode)}
	_ =conn.SetDeadline(time.Time{});ok=true;return &dahuaWS{conn:conn,r:br},nil
}
func (w *dahuaWS) send(op byte,b []byte)error{return w.sendTimeout(op,b,5*time.Second)}
func (w *dahuaWS) sendTimeout(op byte,b []byte,timeout time.Duration)error{
	w.mu.Lock();defer w.mu.Unlock()
	_ =w.conn.SetWriteDeadline(time.Now().Add(timeout));defer w.conn.SetWriteDeadline(time.Time{})
	if len(b)>65535{return errors.New("Dahua WebSocket: outgoing message too large")}
	header:=[]byte{0x80|op,0x80}
	if len(b)<126{header[1]|=byte(len(b))}else{header[1]|=126;header=append(header,byte(len(b)>>8),byte(len(b)))}
	var mask [4]byte;if _,e:=rand.Read(mask[:]);e!=nil{return e}
	header=append(header,mask[:]...);for i,x:=range b{header=append(header,x^mask[i&3])}
	_,e:=io.Copy(w.conn,bytes.NewReader(header));return e
}
func (w *dahuaWS) read()([]byte,error){
	var msg []byte;started:=false
	for{
		_ =w.conn.SetReadDeadline(time.Now().Add(20*time.Second))
		var h [2]byte;if _,e:=io.ReadFull(w.r,h[:]);e!=nil{return nil,e}
		fin:=h[0]&0x80!=0;op:=h[0]&15
		if h[0]&0x70!=0||h[1]&0x80!=0{return nil,errors.New("Dahua WebSocket: unexpected flags")}
		n:=uint64(h[1]&127)
		switch n{case 126:var b [2]byte;if _,e:=io.ReadFull(w.r,b[:]);e!=nil{return nil,e};n=uint64(binary.BigEndian.Uint16(b[:]))
		case 127:var b [8]byte;if _,e:=io.ReadFull(w.r,b[:]);e!=nil{return nil,e};n=binary.BigEndian.Uint64(b[:])}
		if n>dahuaMaxMessage||uint64(len(msg))+n>dahuaMaxMessage{return nil,errors.New("Dahua WebSocket: oversized message")}
		if op>=8&&(!fin||n>125){return nil,errors.New("Dahua WebSocket: invalid control frame")}
		b:=make([]byte,int(n));if _,e:=io.ReadFull(w.r,b);e!=nil{return nil,e}
		switch op{case 8:return nil,io.EOF
		case 9:if e:=w.send(10,b);e!=nil{return nil,e};continue
		case 10:if w.onPong!=nil{w.onPong()};continue
		case 1,2:if started{return nil,errors.New("Dahua WebSocket: interrupted message")};started=true
		case 0:if !started{return nil,errors.New("Dahua WebSocket: unexpected continuation")}
		default:return nil,errors.New("Dahua WebSocket: unsupported opcode")}
		msg=append(msg,b...);if fin{return msg,nil}
	}
}
var dahuaRealm=regexp.MustCompile("(?i)realm=\"([^\"\r\n]+)\"")
var dahuaNonce=regexp.MustCompile("(?i)nonce=\"([^\"\r\n]+)\"")
func dahuaDigest(user,password,uri,challenge string)(string,error){
	realm,nonce:=dahuaRealm.FindStringSubmatch(challenge),dahuaNonce.FindStringSubmatch(challenge)
	if len(realm)!=2||len(nonce)!=2||strings.ContainsAny(user,"\"\r\n\\")||strings.ContainsAny(realm[1]+nonce[1],"\\"){return "",errors.New("Dahua live: unsupported HTTP Digest challenge")}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(challenge)),"digest ")||strings.Contains(strings.ToLower(challenge),"qop="){return "",errors.New("Dahua live: unsupported Digest variant")}
	h1:=dahuaMD5(user+":"+realm[1]+":"+password);h2:=dahuaMD5("GET:"+uri);h:=dahuaMD5(h1+":"+nonce[1]+":"+h2)
	return fmt.Sprintf("Digest username=\"%s\", realm=\"%s\", nonce=\"%s\", uri=\"%s\", response=\"%s\"",user,realm[1],nonce[1],uri,h),nil
}
func dahuaRequest(host,uri,auth string,seq,method int)[]byte{
	sep:="?";if strings.Contains(uri,"?"){sep="&"}
	first:=fmt.Sprintf("GET %s%smethod=%d HTTP/1.1\r\n",uri,sep,method)
	common:=fmt.Sprintf("Connection: keep-alive\r\nCseq: %d\r\nHost: %s\r\n",seq,host)
	if method!=0{return []byte(first+common+"\r\n")}
	a:="";if auth!=""{a="Authorization: "+auth+"\r\n"}
	return []byte(first+"Accept-Sdp: Private\r\n"+a+common+"Range: npt=0.000000-\r\n\r\n")
}
func dahuaHTTPMessage(b []byte)(*http.Response,error){
	if !bytes.HasPrefix(b,[]byte("HTTP/1.")){return nil,errors.New("Dahua live: expected HTTP reply inside WebSocket")}
	res,e:=http.ReadResponse(bufio.NewReader(bytes.NewReader(b)),&http.Request{Method:"GET"})
	if e!=nil{return nil,errors.New("Dahua live: invalid inner HTTP reply")}
	return res,nil
}
// The vendor JS constructs the inner Host from the WebSocket hostname and
// literal :8086. Only the OUTER WebSocket uses the configured external port.
func dahuaInnerHost(u *url.URL)string{return net.JoinHostPort(u.Hostname(),"8086")}
const dahuaMediaKeepInterval=40*time.Second
type dahuaControl struct{
	mu sync.Mutex
	host,uri string
	next,pending int
	awaiting bool
}
func newDahuaControl(host,uri string,res *http.Response,sent int)*dahuaControl{
	next:=sent+1
	if n,e:=strconv.Atoi(res.Header.Get("Cseq"));e==nil&&n>=0&&n<1<<30{next=n+1}
	return &dahuaControl{host:host,uri:uri,next:next}
}
func(c *dahuaControl) request(method int)([]byte,int,bool){
	c.mu.Lock();defer c.mu.Unlock()
	seq,missed:=c.next,c.awaiting
	if method==2{c.pending=seq;c.awaiting=true}
	return dahuaRequest(c.host,c.uri,"",seq,method),seq,missed
}
func(c *dahuaControl) response(res *http.Response)(int,bool){
	c.mu.Lock();defer c.mu.Unlock()
	n,e:=strconv.Atoi(res.Header.Get("Cseq"))
	if e!=nil||n<0||n>=1<<30||!c.awaiting||n!=c.pending{return n,false}
	c.awaiting=false;c.next=n+1
	return n,true
}
func startDahuaMedia(ctx context.Context,d *dahuaClient,o Options,l *logger)(*dahuaWS,error){
	w,e:=dialDahuaWS(ctx,d.u,d.cookie);if e!=nil{return nil,e}
	ok:=false;defer func(){if !ok{w.conn.Close()}}()
	stop:=context.AfterFunc(ctx,func(){w.conn.Close()});defer stop()
	sub:=0;if o.Sub{sub=1}
	uri:=fmt.Sprintf("/live/realmonitor.xav?channel=%d&subtype=%d",o.Channel,sub)
	host:=dahuaInnerHost(d.u);sent:=0
	if e=w.send(2,dahuaRequest(host,uri,"",sent,0));e!=nil{return nil,e}
	b,e:=w.read();if e!=nil{return nil,e}
	res,e:=dahuaHTTPMessage(b);if e!=nil{return nil,e}
	if res.StatusCode==401{
		auth,e:=dahuaDigest(o.User,o.Password,uri,res.Header.Get("WWW-Authenticate"));if e!=nil{return nil,e}
		sent=1
		if e=w.send(2,dahuaRequest(host,uri,auth,sent,0));e!=nil{return nil,e}
		b,e=w.read();if e!=nil{return nil,e}
		res,e=dahuaHTTPMessage(b);if e!=nil{return nil,e}
	}
	if res.StatusCode!=200||!strings.Contains(strings.ToLower(res.Header.Get("Content-Type")),"video/x-xav"){return nil,fmt.Errorf("Dahua live: stream rejected (HTTP %d)",res.StatusCode)}
	w.control=newDahuaControl(host,uri,res,sent)
	l.add("INFO","dahua.live.connected",map[string]any{"channel":o.Channel,"sub":o.Sub,"content_type":"video/x-xav","inner_host_port":8086,"keep_live_time":res.Header.Get("KeepLive-Time"),"next_cseq":w.control.next})
	ok=true;return w,nil
}
// XAV: '$', channel byte, big-endian uint32 payload length, complete DHAV frame.
type dahuaMedia struct{
	pending []byte
	video, audio, other int64
	onAudio func([]byte)
	onFrame func(byte,int)
}
// Only decode the observed mono G.711 A-law/8000 Hz extension. Never
// interpret unknown audio codecs as G.711. The browser decodes A-law.
func dahuaALaw(frame []byte) []byte {
	if len(frame)<36 || frame[4]!=0xf0 {return nil}
	ext:=int(frame[22])
	if ext<4 || 24+ext>len(frame)-8 {return nil}
	if !bytes.Equal(frame[24:28],[]byte{0x83,1,0x0e,2}) {return nil}
	return frame[24+ext:len(frame)-8]
}
func (m *dahuaMedia) consume(b []byte,out io.Writer)(int64,int64,error){
	if len(m.pending)+len(b)>2*dahuaMaxMessage{return 0,0,errors.New("Dahua media: oversized pending buffer")}
	m.pending=append(m.pending,b...);var count,total int64
	for len(m.pending)>=6{
		p:=m.pending;if p[0]!=0x24{return total,count,errors.New("Dahua media: unknown wrapper")}
		n:=int(binary.BigEndian.Uint32(p[2:6]));if n<24||n>dahuaMaxMessage{return total,count,errors.New("Dahua media: invalid block length")}
		if len(p)<6+n{break}
		frame:=p[6:6+n]
		if !bytes.Equal(frame[:4],[]byte("DHAV"))||!bytes.Equal(frame[n-8:n-4],[]byte("dhav"))||binary.LittleEndian.Uint32(frame[n-4:])!=uint32(n){return total,count,errors.New("Dahua media: invalid DHAV frame")}
		switch frame[4] {
		case 0xfc,0xfd:m.video++
		case 0xf0:
			m.audio++
			if m.onAudio!=nil {if b:=dahuaALaw(frame);len(b)>0{m.onAudio(b)}}
		default:m.other++
		}
		if m.onFrame!=nil {m.onFrame(frame[4],n)}
		if _,e:=out.Write(frame);e!=nil{return total,count,e}
		total+=int64(n+6);count++;m.pending=p[6+n:]
	}
	if len(m.pending)==0{m.pending=nil};return total,count,nil
}
var errDahuaMediaEnded=errors.New("Dahua media connection ended")
var errDahuaNetwork=errors.New("Dahua temporary network error")
var errDahuaDecoder=errors.New("Dahua decoder exited")
var errDahuaQueueFull=errors.New("Dahua decoder buffer full")

func dahuaTransient(e error) bool {
	var ne *net.OpError
	return errors.Is(e,errDahuaNetwork)||errors.Is(e,io.EOF)||errors.Is(e,io.ErrUnexpectedEOF)||errors.Is(e,net.ErrClosed)||errors.As(e,&ne)
}
func dahuaRetryDelay(retries int) time.Duration {
	return time.Duration(min(30,1<<min(retries,5)))*time.Second
}

// The queue includes in-flight bytes in its budget. Overflow forces a clean
// decoder restart instead of discarding arbitrary predictive frames.
const dahuaQueueBytes=8<<20
const dahuaQueueFrames=256
type dahuaQueue struct {
	ctx context.Context
	ch chan []byte
	bytes atomic.Int64
	peak atomic.Int64
	limit int64
}
func newDahuaQueue(ctx context.Context,limit int64,frames int)*dahuaQueue {
	return &dahuaQueue{ctx:ctx,ch:make(chan []byte,frames),limit:limit}
}
func(q *dahuaQueue) Write(b []byte)(int,error){
	if e:=q.ctx.Err();e!=nil{return 0,e}
	n:=int64(len(b))
	v:=q.bytes.Add(n)
	if v>q.limit{q.bytes.Add(-n);return 0,errDahuaQueueFull}
	p:=append([]byte(nil),b...)
	select {
	case <-q.ctx.Done():q.bytes.Add(-n);return 0,q.ctx.Err()
	case q.ch<-p:
		for old:=q.peak.Load();v>old;old=q.peak.Load(){if q.peak.CompareAndSwap(old,v){break}}
		return len(b),nil
	default:q.bytes.Add(-n);return 0,errDahuaQueueFull
	}
}
func(q *dahuaQueue) drain(out io.Writer)error{
	for{
		select{
		case <-q.ctx.Done():return q.ctx.Err()
		case b:=<-q.ch:
			n,e:=out.Write(b);q.bytes.Add(-int64(len(b)))
			if e!=nil{return e};if n!=len(b){return io.ErrShortWrite}
		}
	}
}

// Retry only a previously established media connection that was interrupted.
// Never automatically retry a rejected login or a decoder/configuration error.
func (a *app) runDahuaResilient(ctx context.Context,o Options,u *url.URL,l *logger)error {
	retries,attempt:=0,0
	budget:=int64(rawLimit)
	traced:=0
	for {
		if ctx.Err()!=nil{return ctx.Err()}
		start:=time.Now()
		err:=a.runDahua(ctx,o,u,l,attempt,&budget,&traced)
		if ctx.Err()!=nil{return ctx.Err()}
		if errors.Is(err,errPreviewGPU)&&previewGPU(o){
			l.add("WARN","decoder.gpu_fallback",err.Error());o.Decoder="cpu";attempt++
			a.update(func(s *Stats){s.Decoder=previewMode(o);s.State="Переход на CPU";s.Error="";s.GPUFallback=true})
			continue
		}
		if !errors.Is(err,errDahuaMediaEnded)&&!(attempt>0&&dahuaTransient(err)){return err}
		if time.Since(start)>=60*time.Second{retries=0}
		delay:=dahuaRetryDelay(retries)
		if retries<5{retries++};attempt++
		l.add("WARN","dahua.reconnect",map[string]any{"attempt":attempt,"consecutive":retries,"delay_seconds":delay.Seconds(),"reason":err.Error()})
		a.mu.Lock();a.audio=nil;a.s.State="Переподключение видеопотока…";a.s.Error="";a.s.Reconnects++;if errors.Is(err,errDahuaQueueFull)||errors.Is(err,errPreviewStalled)||errors.Is(err,errPreviewExited){a.s.DecoderRecoveries++}else{a.s.NetworkRecoveries++};a.mu.Unlock()
		select{case <-ctx.Done():return ctx.Err();case <-time.After(delay):}
	}
}

// Rate-limit identical decoder diagnostics to once per 30 seconds; retain
// first occurrence and a count of suppressed repeats, bounded by 128 keys.
type dahuaDecoderLog struct{last map[string]time.Time;suppressed map[string]int;overflow int}
func (d *dahuaDecoderLog) add(l *logger,s string,now time.Time){
	s=strings.TrimSpace(s)
	if s==""||strings.Contains(s,"showinfo"){return}
	if d.last==nil{d.last=map[string]time.Time{};d.suppressed=map[string]int{}}
	last,ok:=d.last[s]
	if !ok&&len(d.last)>=128{d.overflow++;return}
	if ok&&now.Sub(last)<30*time.Second{d.suppressed[s]++;return}
	l.add("DEBUG","dahua.decoder",map[string]any{"message":s,"repeated":d.suppressed[s]})
	d.last[s]=now;delete(d.suppressed,s)
}
func (d *dahuaDecoderLog) flush(l *logger){
	for s,n:=range d.suppressed{if n>0{l.add("DEBUG","dahua.decoder.repeated",map[string]any{"message":s,"count":n})}}
	if d.overflow>0{l.add("DEBUG","dahua.decoder.suppressed_distinct",d.overflow)}
}
func (a *app) runDahua(ctx context.Context,o Options,u *url.URL,l *logger,attempt int,budget *int64,traced *int)error{
	l.add("INFO","dahua.session.start",map[string]any{"version":version,"channel":o.Channel,"sub":o.Sub})
	if a.ffmpeg==""{return errors.New("Dahua: FFmpeg is required")}
	a.mu.Lock();frameBase:=a.s.Frames;a.mu.Unlock()
	a.update(func(s *Stats){s.State="Dahua: авторизация";s.Codec="auto (DHAV)"})
	d:=newDahuaClient(u);defer d.http.CloseIdleConnections()
	if e:=d.login(ctx,o.User,o.Password);e!=nil{return e};defer d.close()
	a.update(func(s *Stats){s.State="Dahua: подключение WebSocket"})
	w,e:=startDahuaMedia(ctx,d,o,l);o.Password="";if e!=nil{return e}
	defer w.conn.Close()
	// Serialize STOP with keepalive writes. Cancellation first attempts the
	// vendor STOP request, then closes the socket to unblock the reader.
	var closeOnce sync.Once
	closeMedia:=func(graceful bool){closeOnce.Do(func(){
		if graceful{
			b,seq,_:=w.control.request(3)
			e:=w.sendTimeout(2,b,300*time.Millisecond)
			l.add("DEBUG","dahua.media.stop",map[string]any{"cseq":seq,"sent":e==nil})
		}
		w.conn.Close()
	})}
	stop:=context.AfterFunc(ctx,func(){closeMedia(true)});defer stop()
	keepCtx,keepCancel:=context.WithCancel(ctx)
	var keepWG sync.WaitGroup;keepWG.Add(2)
	w.onPong=func(){l.add("DEBUG","dahua.ws.pong",nil)}
	go func(){defer keepWG.Done();t:=time.NewTicker(25*time.Second);defer t.Stop()
		for{select{case <-keepCtx.Done():return;case <-t.C:
			if _,e:=d.call(keepCtx,"global.keepAlive",map[string]any{"timeout":300,"active":true},nil);e!=nil{l.add("WARN","dahua.keepalive",e.Error())}else{l.add("DEBUG","dahua.keepalive.ok",nil)}
		}}
	}()
	go func(){
		defer keepWG.Done()
		t:=time.NewTicker(dahuaMediaKeepInterval);defer t.Stop()
		for{select{case <-keepCtx.Done():return;case <-t.C:
			if keepCtx.Err()!=nil{return}
			b,seq,missed:=w.control.request(2)
			if missed{l.add("WARN","dahua.media.keepalive_unanswered",map[string]any{"cseq":seq})}
			if e:=w.send(2,b);e!=nil{
				l.add("WARN","dahua.media.keepalive_failed",e.Error());closeMedia(false);return
			}
			l.add("DEBUG","dahua.media.keepalive_sent",map[string]any{"cseq":seq,"interval_seconds":40})
		}}
	}()
	defer func(){keepCancel();closeMedia(ctx.Err()!=nil);keepWG.Wait()}()
	dctx,dcancel:=context.WithCancelCause(ctx);defer dcancel(nil)
	stopDecoder:=context.AfterFunc(dctx,func(){closeMedia(ctx.Err()!=nil)});defer stopDecoder()
	args:=[]string{"-hide_banner","-loglevel","info","-nostats","-nostdin","-filter_threads","1","-fflags","+discardcorrupt","-probesize","1048576","-analyzeduration","1000000","-f","dhav"}
	args=append(args,previewInputArgs(o)...)
	args=append(args,"-i","pipe:0","-map","0:v:0","-an","-vf",previewFilter(o),"-fps_mode","passthrough","-c:v","mjpeg","-threads:v","1","-q:v","5","-f","image2pipe","pipe:1")
	cmd:=exec.CommandContext(dctx,a.ffmpeg,args...)
	configureCommand(cmd)
	stdin,e:=cmd.StdinPipe();if e!=nil{return e};stdout,e:=cmd.StdoutPipe();if e!=nil{return e};stderr,e:=cmd.StderrPipe();if e!=nil{return e}
	if e=cmd.Start();e!=nil{if previewGPU(o){return fmt.Errorf("%w: process start",errPreviewGPU)};return e}
	a.update(func(s *Stats){s.Decoder=previewMode(o)})
	l.add("INFO","decoder.start",map[string]any{"format":"dhav","decoder":previewMode(o),"cpu_threads":previewThreads(o),"jpeg_fps":o.PreviewFPS})
	var wg sync.WaitGroup;wg.Add(2)
	go func(){defer wg.Done();jpegFrames(stdout,a,l);dcancel(errDahuaDecoder);closeMedia(ctx.Err()!=nil)}()
	go func(){defer wg.Done();var diag dahuaDecoderLog;defer diag.flush(l);sc:=bufio.NewScanner(stderr);sc.Split(splitFFmpeg);for sc.Scan(){if v,ok:=parsePictureInfo(sc.Text());ok{a.update(func(s *Stats){s.SourceWidth=v.Width;s.SourceHeight=v.Height;s.SARNum=v.SARNum;s.SARDen=v.SARDen})}else{diag.add(l,sc.Text(),time.Now())}}}()
	defer func(){stdin.Close();dcancel(nil);wg.Wait();_ =cmd.Wait()}()
	a.update(func(s *Stats){s.State="Dahua: приём видео"})
	var out io.Writer=stdin
	if o.Raw&&*budget>0&&attempt<4 {
		raw,e:=os.Create(filepath.Join(l.folder,fmt.Sprintf("dahua-%d.dav",attempt)))
		if e!=nil{return e}
		lw:=&limitedWriter{w:raw,max:*budget,l:l}
		defer func(){raw.Close();*budget-=lw.n}()
		out=io.MultiWriter(stdin,lw)
	}
	queue:=newDahuaQueue(dctx,dahuaQueueBytes,dahuaQueueFrames)
	writerDone,watchDone:=make(chan struct{}),make(chan struct{})
	go func(){defer close(writerDone);if e:=queue.drain(out);e!=nil&&dctx.Err()==nil{dcancel(fmt.Errorf("%w: %w",errDahuaMediaEnded,errPreviewExited))}}()
	go func(){
		defer close(watchDone)
		lastCount,lastProgress:=frameBase,time.Now()
		t:=time.NewTicker(time.Second);defer t.Stop()
		for{select{case <-dctx.Done():return;case <-t.C:
			a.mu.Lock();n:=a.s.Frames;a.mu.Unlock()
			if n!=lastCount{lastCount=n;lastProgress=time.Now()}
			limit:=20*time.Second;if n==frameBase{limit=30*time.Second}
			if time.Since(lastProgress)>limit{
				l.add("WARN","dahua.decoder.stalled",map[string]any{"seconds":time.Since(lastProgress).Seconds(),"queue_bytes":queue.bytes.Load()})
				dcancel(fmt.Errorf("%w: %w",errDahuaMediaEnded,errPreviewStalled));return
			}
		}}
	}()
	defer func(){dcancel(nil);<-writerDone;<-watchDone;l.add("INFO","dahua.buffer.end",map[string]any{"peak_bytes":queue.peak.Load(),"limit_bytes":queue.limit})}()
	media:=dahuaMedia{onAudio:a.addAudio}
	if o.Trace {media.onFrame=func(typ byte,n int){if *traced<200000{*traced+=1;l.add("TRACE","dahua.frame",map[string]any{"type":fmt.Sprintf("%02x",typ),"size":n})}}}
	start,last:=time.Now(),time.Now();var total,packets int64
	report:=func(){elapsed:=time.Since(start).Seconds();if elapsed<=0{return};a.update(func(s *Stats){s.Bytes=total;s.Packets=packets;s.Video=media.video;s.Audio=media.audio;s.Other=media.other;s.Elapsed=elapsed;s.Kbps=float64(total)*8/1000/elapsed;s.FPS=float64(s.Frames-frameBase)/elapsed})}
	defer report()
	recoverErr:=func(e error)error{
		if ctx.Err()!=nil{return ctx.Err()}
		if cause:=context.Cause(dctx);cause!=nil{
			if previewGPU(o)&&(errors.Is(cause,errDahuaDecoder)||errors.Is(cause,errPreviewExited)||errors.Is(cause,errPreviewStalled)){return fmt.Errorf("%w: %v",errPreviewGPU,cause)}
			if errors.Is(cause,errDahuaDecoder){a.mu.Lock();seen:=a.s.Frames>frameBase;a.mu.Unlock();if !seen{return cause};return fmt.Errorf("%w: %w",errDahuaMediaEnded,errPreviewExited)}
			return cause
		}
		if dahuaTransient(e){return fmt.Errorf("%w: %v",errDahuaMediaEnded,e)}
		return e
	}
	for{
		b,e:=w.read();if e!=nil{return recoverErr(e)}
		if bytes.HasPrefix(b,[]byte("HTTP/1.")){
			res,e:=dahuaHTTPMessage(b)
			if e!=nil{l.add("WARN","dahua.media.control_invalid",e.Error());continue}
			seq,match:=w.control.response(res)
			level:="DEBUG";if !match||res.StatusCode!=200{level="WARN"}
			l.add(level,"dahua.media.keepalive_reply",map[string]any{"status":res.StatusCode,"cseq":seq,"matched":match})
			if match&&res.StatusCode!=200{return fmt.Errorf("%w: media keepalive HTTP %d",errDahuaMediaEnded,res.StatusCode)}
			continue
		}
		n,c,e:=media.consume(b,queue);if e!=nil{
			if errors.Is(e,errDahuaQueueFull){
				l.add("WARN","dahua.buffer.full",map[string]any{"bytes":queue.bytes.Load(),"limit_bytes":queue.limit})
				return fmt.Errorf("%w: %w",errDahuaMediaEnded,e)
			}
			return recoverErr(e)
		};total+=n;packets+=c
		if time.Since(last)>=time.Second{report();last=time.Now()}
	}
}
