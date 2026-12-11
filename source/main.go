package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed ui.html
var page string

const version = "0.3.2"
const maxChannels = 32
const rawLimit = 256 * 1024 * 1024

var magic = []byte{0, 0, 0, 64}

type Channel struct {
	ID   int    `xml:"id" json:"id"`
	Name string `xml:"name" json:"name"`
}
type Caps struct {
	Session      string `xml:"sessionID"`
	Challenge    string `xml:"challenge"`
	Iterations   int    `xml:"iterations"`
	Irreversible bool   `xml:"isIrreversible"`
	Salt         string `xml:"salt"`
	SessionIDVersion int `xml:"sessionIDVersion"`
	LongTerm *bool `xml:"isSessionIDValidLongTerm"`
}
type LoginResponse struct {
	XMLName xml.Name
	Session string `xml:"sessionID"`
	Status  int    `xml:"statusValue"`
}
type LoginReq struct {
	XMLName  xml.Name `xml:"SessionLogin"`
	User     string   `xml:"userName"`
	Password string   `xml:"password"`
	Session  string   `xml:"sessionID"`
	SessionIDVersion int `xml:"sessionIDVersion,omitempty"`
	LongTerm *bool `xml:"isSessionIDValidLongTerm,omitempty"`
}
type Options struct {
	Address, User, Password, Codec string
	Vendor string
	Transport string
	EncryptionKey string
	SDKPort, PreviewWidth, PreviewHeight int
	Decoder string
	CPUThreads, PreviewFPS int
	Archive                        bool
	From, To                       string
	Channel                        int
	Sub, Raw, Trace, Research      bool
}
type Stats struct {
	Running                                                                      bool
	Decoder string
	GPUFallback bool
	Reconnects, NetworkRecoveries, DecoderRecoveries int64
	State, Codec, Error, Folder                                                  string
	Channels                                                                     []Channel
	Bytes, Packets, Video, Audio, Other, NALs, Gaps, Frames, Dropped, FrameBytes int64
	Width, Height, SourceWidth, SourceHeight, SARNum, SARDen                     int
	FPS, Kbps                                                                    float64
	FFmpeg                                                                       bool
	Elapsed                                                                      float64
}
type event struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Event string `json:"event"`
	Data  any    `json:"data,omitempty"`
}
type logger struct {
	mu      sync.Mutex
	file    *os.File
	lines   []event
	folder  string
	enabled *atomic.Bool
	closed  bool
	framingSamples atomic.Uint32
	researchKeys map[string]int
}

func (l *logger) add(level, name string, data any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.enabled != nil && !l.enabled.Load() {
		if l.file != nil {
			l.file.Close()
			l.file = nil
		}
		if level == "TRACE" || level == "DEBUG" {
			return
		}
	}
	e := event{time.Now().Format(time.RFC3339Nano), level, name, data}
	l.lines = append(l.lines, e)
	if len(l.lines) > 400 {
		l.lines = l.lines[len(l.lines)-400:]
	}
	if l.enabled != nil && l.enabled.Load() && l.file == nil && l.folder != "" {
		if os.MkdirAll(l.folder, 0700) == nil {
			l.file, _ = os.OpenFile(filepath.Join(l.folder, "diagnostic.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		}
	}
	if l.file != nil {
		b, _ := json.Marshal(e)
		_, _ = l.file.Write(append(b, '\n'))
	}
}
func (l *logger) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.file != nil {
		l.file.Sync()
		l.file.Close()
		l.file = nil
	}
}
func (l *logger) snapshot() []event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]event(nil), l.lines...)
}

type app struct {
	mu                  sync.Mutex
	s                   Stats
	frame               []byte
	audio               []byte
	audioEnd            int64
	cancel              context.CancelFunc
	l                   *logger
	token, root, ffmpeg string
	start               time.Time
	settings            *settingsStore
	slotsMu             sync.Mutex
	slots               map[int]*app
	slotID              int
	archiveAudio        *psAudio
	archiveBytes        atomic.Uint64
	previewSize atomic.Uint64
	life                *lifecycle
}

func (a *app) update(f func(*Stats)) { a.mu.Lock(); defer a.mu.Unlock(); f(&a.s) }
func (a *app) status() (Stats, []event) {
	a.mu.Lock()
	s, l := a.s, a.l
	a.mu.Unlock()
	if l != nil {
		return s, l.snapshot()
	}
	return s, nil
}
func (a *app) setFrame(p []byte, w, h int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.frame = p
	a.s.Frames++
	if a.s.Decoder=="D3D11VA (проверка)"{a.s.Decoder="D3D11VA (подтверждено кадром)";if a.l!=nil{a.l.add("INFO","decoder.gpu_verified","D3D11 surface downloaded and decoded JPEG produced")}}
	a.s.FrameBytes = int64(len(p))
	a.s.Width = w
	a.s.Height = h
	if a.archiveAudio != nil {
		a.archiveAudio.release(a.s.Frames, func(b []byte) {
			a.audio = append(a.audio, b...)
			a.audioEnd += int64(len(b))
			if len(a.audio) > 16000 {
				a.audio = append([]byte(nil), a.audio[len(a.audio)-16000:]...)
			}
		})
	}
}
func randomToken() string {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func sha(s string) string { v := sha256.Sum256([]byte(s)); return hex.EncodeToString(v[:]) }
func encodePwd(user, pwd string, c Caps) string {
	var x string
	if c.Irreversible {
		x = sha(sha(user+c.Salt+pwd) + c.Challenge)
		for i := 2; i < c.Iterations; i++ {
			x = sha(x)
		}
	} else {
		x = sha(pwd) + c.Challenge
		for i := 1; i < c.Iterations; i++ {
			x = sha(x)
		}
	}
	return x
}
func baseURL(s string) (*url.URL, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("Введите HTTP-адрес регистратора без пути, например http://192.0.2.10:80")
	}
	u.Path = ""
	return u, nil
}
func client() *http.Client {
	return &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 65536, DialContext: (&net.Dialer{Timeout: 8 * time.Second}).DialContext}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func api(ctx context.Context, c *http.Client, u *url.URL, method, path, session string, body []byte, l *logger, responseHeaders ...*http.Header) ([]byte, error) {
	p := strings.SplitN(path, "?", 2)[0]
	l.add("DEBUG", "http.request", map[string]any{"method": method, "path": p, "body_bytes": len(body), "session_present": session != ""})
	st := time.Now()
	r, e := http.NewRequestWithContext(ctx, method, u.String()+path, bytes.NewReader(body))
	if e != nil {
		return nil, errors.New("cannot build API request")
	}
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	r.Header.Set("If-Modified-Since", "0")
	r.Header.Set("Accept", "application/xml, */*")
	if len(body) > 0 {
		r.Header.Set("Content-Type", "application/xml; charset=UTF-8")
	}
	if session != "" {
		cookie,e:=hikCookieHeader(session);if e!=nil{return nil,e}
		r.Header.Set("Cookie",cookie)
	}
	res, e := c.Do(r)
	if e != nil {
		return nil, fmt.Errorf("API %s: network error (%s)", p, networkErr(e))
	}
	defer res.Body.Close()
	b, e := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if len(responseHeaders)>0&&responseHeaders[0]!=nil{*responseHeaders[0]=res.Header.Clone()}
	if hikDiagnosticPath(p)&&e==nil{hikReport(l,p,res,b)}
	l.add("INFO", "http.response", map[string]any{"path": p, "status": res.StatusCode, "bytes": len(b), "content_type": res.Header.Get("Content-Type"), "ms": time.Since(st).Milliseconds()})
	if e != nil {
		return nil, e
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", p, res.StatusCode)
	}
	return b, nil
}
func networkErr(e error) string {
	var ue *url.Error
	if errors.As(e, &ue) {
		e = ue.Err
	}
	return e.Error()
}
func authenticate(ctx context.Context, c *http.Client, u *url.URL, o Options, l *logger) (string, error) {
	b, e := api(ctx, c, u, "GET", "/ISAPI/Security/sessionLogin/capabilities?username="+url.QueryEscape(o.User), "", nil, l)
	if e != nil {
		return "", e
	}
	var cap Caps
	if xml.Unmarshal(b, &cap) != nil || cap.Session == "" || cap.Challenge == "" || cap.Iterations < 1 || cap.Iterations > 100000 {
		return "", errors.New("unsupported sessionLogin capability XML")
	}
	l.add("DEBUG", "auth.capabilities", map[string]any{"iterations": cap.Iterations, "irreversible": cap.Irreversible, "salt_present": cap.Salt != "","session_id_version":cap.SessionIDVersion,"long_term":cap.LongTerm})
	login:=LoginReq{User:o.User,Password:encodePwd(o.User,o.Password,cap),Session:cap.Session}
	if cap.SessionIDVersion==2{short:=false;login.SessionIDVersion=2;login.LongTerm=&short;l.add("INFO","auth.v2_trial","capability-advertised v2; single login attempt")}
	payload,_:=xml.Marshal(login)
	var headers http.Header
	b,e=api(ctx,c,u,"POST","/ISAPI/Security/sessionLogin?timeStamp="+strconv.FormatInt(time.Now().UnixMilli(),10),"",payload,l,&headers)
	if e != nil {
		return "", e
	}
	var r LoginResponse
	if cap.SessionIDVersion==2{
		if xml.Unmarshal(b,&r)!=nil||(r.XMLName.Local!="SessionLogin"&&r.XMLName.Local!="SessionUserCheck")||(r.Status!=0&&r.Status!=200){l.add("WARN","auth.v2_rejected",map[string]any{"status":r.Status,"session_present":r.Session!=""});return "",errors.New("sessionLogin v2 rejected; no automatic retries")}
		s,e:=hikV2Session(headers,r.Session);if e!=nil{return "",e}
		info,e:=api(ctx,c,u,"GET","/ISAPI/System/deviceInfo",s,nil,l)
		var device struct{XMLName xml.Name}
		if e!=nil||xml.Unmarshal(info,&device)!=nil||device.XMLName.Local!="DeviceInfo"{return "",errors.New("sessionLogin v2: session not verified by deviceInfo; no automatic retries")}
		l.add("INFO","auth.v2_verified","read-only deviceInfo succeeded")
		return s,nil
	}
	if xml.Unmarshal(b, &r) != nil || r.Status != 200 || r.Session == "" {
		l.add("WARN", "auth.rejected", map[string]any{"status": r.Status, "session_present": r.Session != ""})
		return "", errors.New("sessionLogin rejected or unsupported response; no automatic retries")
	}
	l.add("INFO", "auth.success", nil)
	return r.Session, nil
}
func fetchChannels(ctx context.Context,c *http.Client,u *url.URL,s string,l *logger)[]Channel{
	for _,path:=range []string{"/ISAPI/System/Video/inputs/channels","/ISAPI/ContentMgmt/InputProxy/channels"}{
		b,e:=api(ctx,c,u,"GET",path,s,nil,l);if e!=nil{l.add("WARN","channels.unavailable",e.Error());continue}
		ch,e:=hikParseChannels(b);if e!=nil{l.add("WARN","channels.parse",e.Error());continue}
		if len(ch)>0{ids:=[]int{};for _,x:=range ch{ids=append(ids,x.ID)};l.add("INFO","channels.enumerated",map[string]any{"path":path,"ids":ids});return ch}
	}
	return nil
}
func hikParseChannels(b []byte)([]Channel,error){
	var r struct{Analog []Channel `xml:"VideoInputChannel"`;IP []Channel `xml:"InputProxyChannel"`}
	if e:=xml.Unmarshal(b,&r);e!=nil{return nil,errors.New("invalid channel list XML")}
	channels:=make([]Channel,0,maxChannels);seen:=map[int]bool{}
	for _,ch:=range append(r.Analog,r.IP...){if ch.ID<1||ch.ID>1024||seen[ch.ID]{continue};seen[ch.ID]=true;channels=append(channels,ch)}
	return channels,nil
}
func playBody(channel int, sub bool) []byte {
	b := make([]byte, 44)
	binary.BigEndian.PutUint32(b, 44)
	b[13] = 3
	binary.BigEndian.PutUint32(b[32:36], uint32(channel))
	if sub {
		b[39] = 1
	}
	b[42] = 4
	return b
}
func keepBody() []byte { b := make([]byte, 32); b[3] = 32; b[13] = 3; b[15] = 6; return b }
func streamConnect(ctx context.Context, u *url.URL, session string, o Options, l *logger) (net.Conn, *http.Response, error) {
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "80")
	}
	l.add("INFO", "stream.connect", map[string]any{"host": host, "channel": o.Channel, "sub_experimental": o.Sub})
	conn, e := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", host)
	if e != nil {
		return nil, nil, e
	}
	fail := func(e error) (net.Conn, *http.Response, error) { conn.Close(); return nil, nil, e }
	b := playBody(o.Channel, o.Sub)
	h, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	cookie,ce:=hikCookieHeader(session);if ce!=nil{return fail(ce)}
	header := fmt.Sprintf("GET /SDK/play HTTP/1.1\r\nHOST: %s\r\nUser-Agent: NS-HTTP/1.0\r\nAccept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8\r\nAccept-Language: ZH-cn;zh;q=0.5\r\nAccept-Charset: gb2312,utf8;q=0.7,*;q=0.7\r\nCookie: %s\r\nConnection: keep-alive\r\nContent-Type: application/octet-stream\r\nContent-Length: 44\r\n\r\n", h, cookie)
	l.add("DEBUG", "stream.request", map[string]any{"method": "GET", "path": "/SDK/play", "body_hex": hex.EncodeToString(b), "host_header": h})
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	if _, e = conn.Write(append([]byte(header), b...)); e != nil {
		return fail(e)
	}
	res, e := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "GET"})
	if e != nil {
		return fail(e)
	}
	l.add("INFO", "stream.response", map[string]any{"status": res.StatusCode, "content_type": res.Header.Get("Content-Type"), "transfer_encoding": res.TransferEncoding, "length": res.ContentLength})
	if res.StatusCode != 200 {
		return fail(fmt.Errorf("stream HTTP %d", res.StatusCode))
	}
	if !strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "opaque/data") {
		return fail(errors.New("unexpected stream content type"))
	}
	conn.SetDeadline(time.Time{})
	return conn, res, nil
}

// Raw data is opt-in. Never include request headers, cookies, or password in files.
type limitedWriter struct {
	w     io.Writer
	n     int64
	max   int64
	l     *logger
	noted bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	n := int64(len(p))
	if w.n+n > w.max {
		n = w.max - w.n
	}
	if n > 0 {
		m, e := w.w.Write(p[:n])
		w.n += int64(m)
		if e != nil {
			return 0, e
		}
	}
	if w.n >= w.max && !w.noted {
		w.noted = true
		w.l.add("WARN", "capture.limit", w.max)
	}
	return len(p), nil
}

type parser struct {
	codec      string
	out        io.Writer
	l          *logger
	trace      bool
	research   bool
	onAudio    func([]byte)
	counts     Stats
	lastSeq    [128]uint16
	haveSeq    [128]bool
	rtpSeq map[uint64]uint16
	fu         []byte
	fuValid    bool
	seen       map[int]bool
	onStats    func(Stats)
	lastReport time.Time
	started    time.Time
}

func (p *parser) emit(n []byte) error {
	if len(n) == 0 {
		return nil
	}
	p.counts.NALs++
	_, e := p.out.Write(append([]byte{0, 0, 0, 1}, n...))
	return e
}
func (p *parser) report(force bool) {
	if !force && time.Since(p.lastReport) < time.Second {
		return
	}
	p.lastReport = time.Now()
	p.counts.Elapsed = time.Since(p.started).Seconds()
	if p.counts.Elapsed > 0 {
		p.counts.Kbps = float64(p.counts.Bytes) * 8 / 1000 / p.counts.Elapsed
	}
	p.onStats(p.counts)
	p.l.add("DEBUG", "stream.stats", p.counts)
}
func (p *parser) consume(r io.Reader) error {
	p.started = time.Now()
	p.seen = map[int]bool{}
	defer p.report(true)
	head := make([]byte, 64)
	if _, e := io.ReadFull(r, head); e != nil {
		return fmt.Errorf("read IMKH header: %w", e)
	}
	p.counts.Bytes += 64
	p.l.add("DEBUG", "stream.header", hex.EncodeToString(head))
	if !bytes.Equal(head[:4], magic) || !bytes.Equal(head[20:24], []byte("IMKH")) {
		return errors.New("unknown stream header (expected 64-byte IMKH)")
	}
	f := newLiveFramer(r, p.l)
	f.research=p.research
	f.remember(head)
	for {
		packet, skipped, e := f.next(p.counts.Bytes)
		if skipped > 0 || errors.Is(e, errPacketFraming) {
			p.fuValid = false
			p.fu = nil
			p.counts.Bytes += int64(skipped)
			p.counts.Dropped++
		}
		if e != nil {
			return e
		}
		n := len(packet)
		rbuf := packet[4:]
		p.counts.Bytes += int64(n)
		p.counts.Packets++
		if rbuf[0]>>6 != 2 {
			f.captureInner("non-rtp",p.counts.Bytes-int64(n),packet)
			p.counts.Dropped++
			p.report(false)
			continue
		}
		pt := int(rbuf[1] & 127)
		seq := binary.BigEndian.Uint16(rbuf[2:4])
		ts := binary.BigEndian.Uint32(rbuf[4:8])
		ssrc:=binary.BigEndian.Uint32(rbuf[8:12])
		key:=uint64(ssrc)<<8|uint64(pt)
		if p.rtpSeq==nil{p.rtpSeq=map[uint64]uint16{}}
		prev,seen:=p.rtpSeq[key]
		if seen && seq != prev+1 {
			p.counts.Gaps++
			if pt == 96 {
				p.fuValid = false
				p.fu = nil
			}
			if p.counts.Gaps <= 20 || p.trace {
				p.l.add("DEBUG", "rtp.sequence_change", map[string]any{"previous":prev,"current":seq,"pt":pt,"ssrc":fmt.Sprintf("%08x",ssrc)})
			}
		}
		if seen||len(p.rtpSeq)<256{
			if !seen{p.l.add("INFO","rtp.source",map[string]any{"pt":pt,"ssrc":fmt.Sprintf("%08x",ssrc)})}
			p.rtpSeq[key]=seq
		}
		off := 12 + int(rbuf[0]&15)*4
		if off > len(rbuf) {
			f.captureInner("invalid-csrc",p.counts.Bytes-int64(n),packet)
			p.counts.Dropped++
			continue
		}
		if rbuf[0]&16 != 0 {
			if off+4 > len(rbuf) {
				f.captureInner("invalid-extension",p.counts.Bytes-int64(n),packet)
				p.counts.Dropped++
				continue
			}
			off += 4 + 4*int(binary.BigEndian.Uint16(rbuf[off+2:off+4]))
		}
		end := len(rbuf)
		if rbuf[0]&32 != 0 {
			end -= int(rbuf[end-1])
		}
		if end <= off {
			f.captureInner("invalid-payload",p.counts.Bytes-int64(n),packet)
			p.counts.Dropped++
			continue
		}
		payload := rbuf[off:end]
		if !p.seen[pt] {
			p.l.add("INFO", "rtp.payload_type", map[string]any{"pt": pt, "ssrc": hex.EncodeToString(rbuf[8:12])})
			p.seen[pt] = true
		}
		if p.trace && p.counts.Packets <= 200000 {
			p.l.add("TRACE", "rtp.packet", map[string]any{"pt": pt, "seq": seq, "timestamp": ts, "size": n, "marker": rbuf[1]&128 != 0})
		}
		switch pt {
		case 96:
			p.counts.Video++
			beforeDropped:=p.counts.Dropped
			if e := p.video(payload); e != nil {
				return e
			}
			if p.counts.Dropped>beforeDropped{f.captureInner("unsupported-or-malformed-nal",p.counts.Bytes-int64(n),packet)}
		case 0:
			if p.counts.Audio == 0 {
				p.l.add("INFO", "audio.assumed_codec", map[string]any{"codec": "G.711 mu-law (RTP PT0)", "rate": 8000, "payload_bytes": len(payload)})
			}
			p.counts.Audio++
			if p.onAudio != nil {
				p.onAudio(payload)
			}
		default:
			p.counts.Other++
			f.captureInner("unknown-rtp-type",p.counts.Bytes-int64(n),packet)
		}
		p.report(false)
	}
}
func (p *parser) video(b []byte) error {
	if p.codec == "h264" {
		if len(b) < 1 {
			return nil
		}
		t := int(b[0] & 31)
		if t > 0 && t < 24 {
			return p.emit(b)
		}
		if t == 24 {
			for v := b[1:]; len(v) >= 2; {
				n := int(binary.BigEndian.Uint16(v))
				v = v[2:]
				if n == 0 || n > len(v) {
					p.counts.Dropped++
					break
				}
				if e := p.emit(v[:n]); e != nil {
					return e
				}
				v = v[n:]
			}
			return nil
		}
		if t == 28 && len(b) > 2 {
			return p.fragment(b[1], []byte{(b[0] & 0xe0) | (b[1] & 31)}, b[2:])
		}
		p.counts.Dropped++
		return nil
	}
	if len(b) < 2 {
		return nil
	}
	t := int((b[0] >> 1) & 63)
	if t < 48 {
		return p.emit(b)
	}
	if t == 48 {
		for v := b[2:]; len(v) >= 2; {
			n := int(binary.BigEndian.Uint16(v))
			v = v[2:]
			if n < 2 || n > len(v) {
				p.counts.Dropped++
				break
			}
			if e := p.emit(v[:n]); e != nil {
				return e
			}
			v = v[n:]
		}
		return nil
	}
	if t == 49 && len(b) > 3 {
		return p.fragment(b[2], []byte{(b[0] & 0x81) | ((b[2] & 63) << 1), b[1]}, b[3:])
	}
	p.counts.Dropped++
	return nil
}
func (p *parser) fragment(flag byte, header, payload []byte) error {
	if flag&128 != 0 {
		p.fu = append(append([]byte(nil), header...), payload...)
		p.fuValid = true
	} else if p.fuValid {
		p.fu = append(p.fu, payload...)
	}
	if len(p.fu) > 16<<20 {
		p.fuValid = false
		p.fu = nil
		p.counts.Dropped++
	}
	if flag&64 != 0 && p.fuValid {
		e := p.emit(p.fu)
		p.fu = nil
		p.fuValid = false
		return e
	}
	return nil
}
func jpegFrames(r io.Reader, a *app, l *logger) {
	br := bufio.NewReaderSize(r, 65536)
	var b []byte
	prev := byte(0)
	inside := false
	for {
		v, e := br.ReadByte()
		if e != nil {
			return
		}
		if !inside && prev == 255 && v == 216 {
			inside = true
			b = []byte{255, 216}
		} else if inside {
			b = append(b, v)
			if prev == 255 && v == 217 {
				w, h := jpegSize(b)
				if w > 0 && h > 0 {
					a.setFrame(b, w, h)
				}
				inside = false
				b = nil
			} else if len(b) > 16<<20 {
				inside = false
				b = nil
				l.add("WARN", "decoder.frame_too_large", nil)
			}
		}
		prev = v
	}
}
func jpegSize(b []byte) (int, int) {
	for i := 2; i+8 < len(b); {
		if b[i] != 255 {
			i++
			continue
		}
		m := b[i+1]
		i += 2
		if m == 216 || m == 217 {
			continue
		}
		if i+2 > len(b) {
			break
		}
		n := int(binary.BigEndian.Uint16(b[i:]))
		if n < 2 || i+n > len(b) {
			break
		}
		if (m == 192 || m == 193 || m == 194) && n >= 7 {
			return int(binary.BigEndian.Uint16(b[i+5:])), int(binary.BigEndian.Uint16(b[i+3:]))
		}
		i += n
	}
	return 0, 0
}
func (a *app) run(ctx context.Context, o Options, u *url.URL, l *logger) {
	defer func() {
		st, _ := a.status()
		l.add("INFO", "session.end", st)
		l.close()
		a.update(func(s *Stats) {
			s.Running = false
			if s.Error == "" {
				s.State = "Остановлено"
			}
		})
	}()
	fail := func(e error) {
		if ctx.Err() == nil {
			l.add("ERROR", "session.error", e.Error())
			a.update(func(s *Stats) { s.Error = e.Error(); s.State = "Ошибка" })
		}
	}
	if nativeTransport(o){if e:=a.runNativeLive(ctx,o,u,l);e!=nil{fail(e)};return}
	if o.Vendor == "dahua" {
		if err := a.runDahuaResilient(ctx, o, u, l); err != nil { fail(err) }
		return
	}
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return
		}
		attemptCtx, cancel := context.WithCancel(ctx)
		err := a.runAttempt(attemptCtx, o, u, l, attempt)
		cancel()
		if ctx.Err() != nil || err == nil {
			return
		}
		if errors.Is(err,errPreviewGPU)&&previewGPU(o){
			l.add("WARN","decoder.gpu_fallback",err.Error())
			o.Decoder="cpu"
			a.update(func(s *Stats){s.State="Переход на CPU";s.Error="";s.Decoder=previewMode(o);s.GPUFallback=true})
			continue
		}
		if attempt >= 3 || o.Archive {
			fail(err)
			return
		}
		delay := time.Duration(1<<attempt) * time.Second
		l.add("WARN", "stream.reconnect", map[string]any{"attempt": attempt+1, "delay_seconds": delay.Seconds(), "reason": err.Error()})
		a.update(func(s *Stats) { s.State = "Переподключение видеопотока…"; s.Error = "";s.Reconnects++;if errors.Is(err,errPreviewStalled)||errors.Is(err,errPreviewExited){s.DecoderRecoveries++}else{s.NetworkRecoveries++} })
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (a *app) runAttempt(ctx context.Context, o Options, u *url.URL, l *logger, attempt int) (retry error) {
	fail := func(e error) {
		if ctx.Err() == nil {
			l.add("ERROR", "session.error", e.Error())
			a.update(func(s *Stats) { s.Error = e.Error(); s.State = "Ошибка" })
		}
	}
	a.mu.Lock()
	frameBase := a.s.Frames
	a.mu.Unlock()
	l.add("INFO", "session.start", map[string]any{"version": version, "os": runtime.GOOS, "arch": runtime.GOARCH, "address": u.Host, "channel": o.Channel, "codec": o.Codec, "archive": o.Archive, "from": o.From, "to": o.To, "raw": o.Raw, "trace": o.Trace, "ffmpeg_present": a.ffmpeg != ""})
	c := client()
	defer c.CloseIdleConnections()
	a.update(func(s *Stats) { s.State = "Авторизация" })
	session, e := authenticate(ctx, c, u, o, l)
	o.Password = ""
	if e != nil {
		fail(e)
		return
	}
	defer func() {
		lc, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, err := api(lc, c, u, "PUT", "/ISAPI/Security/sessionLogout", session, nil, l)
		if err != nil {
			l.add("WARN", "auth.logout", err.Error())
		}
	}()
	channels := fetchChannels(ctx, c, u, session, l)
	a.update(func(s *Stats) { s.Channels = channels; s.State = "Подключение видео" })
	connect := streamConnect
	if o.Archive {
		connect = archiveConnect
	}
	conn, res, e := connect(ctx, u, session, o, l)
	if e != nil {
		fail(e)
		return
	}
	defer func() { conn.Close(); res.Body.Close() }()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			if o.Archive {
				conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
				_, _ = conn.Write(archiveControl(9))
				l.add("DEBUG", "archive.control", "stop 0x0109")
			}
			conn.Close()
		case <-done:
		}
	}()
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if o.Archive {
					continue
				}
				conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, e := conn.Write(keepBody())
				conn.SetWriteDeadline(time.Time{})
				if e != nil {
					l.add("WARN", "stream.keepalive_failed", e.Error())
					conn.Close()
					return
				}
				l.add("DEBUG", "stream.keepalive", nil)
			}
		}
	}()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				_, e := api(ctx, c, u, "PUT", "/ISAPI/Security/sessionHeartbeat", session, nil, l)
				if e != nil {
					l.add("WARN", "auth.heartbeat", e.Error())
				}
			}
		}
	}()
	var r io.Reader = &deadlineReader{conn: conn, r: res.Body}
	var writers []io.Writer
	var raw, elementary *os.File
	if o.Raw {
		rawName := "stream.imkh"
		if o.Archive {
			rawName = "archive.raw"
		}
		if attempt > 0 {
			rawName = fmt.Sprintf("stream-reconnect-%d.imkh", attempt)
		}
		raw, e = os.Create(filepath.Join(l.folder, rawName))
		if e != nil {
			fail(e)
			return
		}
		defer raw.Close()
		r = io.TeeReader(r, &limitedWriter{w: raw, max: rawLimit, l: l})
		ext := ".hevc"
		if o.Codec == "h264" {
			ext = ".h264"
		}
		if o.Archive {
			ext = ".ps"
		}
		videoName := "video" + ext
		if attempt > 0 {
			videoName = fmt.Sprintf("video-reconnect-%d%s", attempt, ext)
		}
		elementary, e = os.Create(filepath.Join(l.folder, videoName))
		if e != nil {
			fail(e)
			return
		}
		defer elementary.Close()
		writers = append(writers, &limitedWriter{w: elementary, max: rawLimit, l: l})
	}
	var decoderCtx context.Context
	if a.ffmpeg != "" {
		dctx, dcancel := context.WithCancelCause(ctx)
		decoderCtx=dctx
		defer dcancel(nil)
		format := "hevc"
		if o.Codec == "h264" {
			format = "h264"
		}
		if o.Archive {
			format = "mpeg"
		}
		args := []string{"-hide_banner", "-loglevel", "info", "-nostats", "-nostdin", "-filter_threads","1","-fflags", "+discardcorrupt", "-probesize", "32768", "-analyzeduration", "300000", "-f", format}
		if o.Archive {
			args = append(args, "-re")
		}
		filter:=previewFilter(o)
		args=append(args,previewInputArgs(o)...)
		args = append(args, "-i", "pipe:0", "-map", "0:v:0", "-an", "-vf", filter, "-fps_mode", "passthrough", "-c:v", "mjpeg", "-threads:v","1","-q:v", "5", "-f", "image2pipe", "pipe:1")
		cmd := exec.CommandContext(dctx, a.ffmpeg, args...)
		configureCommand(cmd)
		stdin, ie := cmd.StdinPipe()
		stdout, oe := cmd.StdoutPipe()
		stderr, se := cmd.StderrPipe()
		if ie == nil && oe == nil && se == nil {
			if e = cmd.Start(); e == nil {
				a.update(func(s *Stats){s.Decoder=previewMode(o)})
				l.add("INFO", "decoder.start", map[string]any{"format": format, "preview_filter": filter, "preview_max_width": 1280,"decoder":previewMode(o),"cpu_threads":previewThreads(o),"jpeg_fps":o.PreviewFPS})
				decoderDone := make(chan struct{})
				go func() { defer close(decoderDone); jpegFrames(stdout, a, l);if !o.Archive{dcancel(errPreviewExited);conn.Close()} }()
				watchDone:=make(chan struct{})
				go func(){defer close(watchDone);if !o.Archive{a.previewWatch(dctx,frameBase,l,func(e error){dcancel(e);conn.Close()})}}()
				stderrDone := make(chan struct{})
				go func() {
					defer close(stderrDone)
					var diag dahuaDecoderLog;defer diag.flush(l)
					sc := bufio.NewScanner(stderr)
					sc.Split(splitFFmpeg)
					for sc.Scan() {
						if v, ok := parsePictureInfo(sc.Text()); ok {
							a.update(func(s *Stats) {
								s.SourceWidth = v.Width
								s.SourceHeight = v.Height
								s.SARNum = v.SARNum
								s.SARDen = v.SARDen
							})
						} else {diag.add(l,sc.Text(),time.Now())}
					}
				}()
				defer func() {
					stdin.Close()
					if o.Archive && ctx.Err() == nil {
						select {
						case <-decoderDone:
						case <-time.After(5 * time.Second):
						}
					}
					dcancel(nil)
					<-watchDone
					<-decoderDone
					<-stderrDone
					err := cmd.Wait()
					l.add("DEBUG", "decoder.exit", fmt.Sprint(err))
				}()
				if o.Archive{writers=append(writers,&decoderWriter{w:stdin,l:l})}else{writers=append(writers,stdin)}
			} else {
				l.add("WARN", "decoder.start_failed", e.Error())
				if previewGPU(o){return fmt.Errorf("%w: process start",errPreviewGPU)}
				fail(e);return nil
			}
		}else{
			if previewGPU(o){return fmt.Errorf("%w: pipe setup",errPreviewGPU)}
			fail(errors.New("decoder pipe setup failed"));return nil
		}
	} else {
		l.add("WARN", "decoder.missing", "Place ffmpeg.exe alongside HealthyDVR.exe or on PATH; stream diagnostics continue")
	}
	if len(writers) == 0 {
		writers = append(writers, io.Discard)
	}
	a.update(func(s *Stats) { s.State = "Приём видеопотока" })
	p := parser{onAudio: a.addAudio, codec: o.Codec, out: io.MultiWriter(writers...), l: l, trace: o.Trace, research:o.Research, onStats: func(v Stats) {
		a.update(func(s *Stats) {
			s.Bytes = v.Bytes
			s.Packets = v.Packets
			s.Video = v.Video
			if o.Archive && a.archiveAudio != nil {
				s.Audio = a.archiveAudio.count()
			} else {
				s.Audio = v.Audio
			}
			s.Other = v.Other
			s.NALs = v.NALs
			s.Gaps = v.Gaps
			s.Dropped = v.Dropped
			s.Elapsed = v.Elapsed
			s.Kbps = v.Kbps
			if v.Elapsed > 0 {
				s.FPS = float64(s.Frames-frameBase) / v.Elapsed
			}
		})
	}}
	if o.Archive {
		a.mu.Lock()
		audio := a.archiveAudio
		a.mu.Unlock()
		if audio != nil {
			e = consumeArchive(r, io.MultiWriter(audio, p.out), l, p.onStats)
		} else {
			e = consumeArchive(r, p.out, l, p.onStats)
		}
	} else {
		e = p.consume(r)
	}
	if ctx.Err() == nil {
		if !o.Archive&&decoderCtx!=nil{
			cause:=context.Cause(decoderCtx)
			if errors.Is(cause,errPreviewExited)||errors.Is(cause,errPreviewStalled){
				if previewGPU(o){return fmt.Errorf("%w: %v",errPreviewGPU,cause)}
				return cause
			}
			// A broken pipe can reach the parser before the stdout goroutine.
			if e!=nil&&!dahuaTransient(e)&&!errors.Is(e,errPacketFraming){
				var pe *os.PathError
				if errors.As(e,&pe){if previewGPU(o){return fmt.Errorf("%w: decoder pipe",errPreviewGPU)};return fmt.Errorf("%w: pipe",errPreviewExited)}
			}
		}
		if !o.Archive && (errors.Is(e, errPacketFraming)||dahuaTransient(e)) {
			return e
		}
		if errors.Is(e, io.EOF) {
			if !o.Archive {
				fail(errors.New("remote closed stream"))
			}
		} else if e != nil {
			fail(e)
		}
	}
	return nil
}

type deadlineReader struct {
	conn net.Conn
	r    io.Reader
}

func (d *deadlineReader) Read(b []byte) (int, error) {
	d.conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	return d.r.Read(b)
}

type decoderWriter struct {
	w      io.Writer
	l      *logger
	failed bool
}

func (d *decoderWriter) Write(b []byte) (int, error) {
	if !d.failed {
		_, e := d.w.Write(b)
		if e != nil {
			d.failed = true
			d.l.add("WARN", "decoder.pipe_failed", e.Error())
		}
	}
	return len(b), nil
}
func splitFFmpeg(b []byte, eof bool) (int, []byte, error) {
	if i := bytes.IndexAny(b, "\r\n"); i >= 0 {
		return i + 1, b[:i], nil
	}
	if eof && len(b) > 0 {
		return len(b), b, nil
	}
	return 0, nil, nil
}
func (a *app) begin(o Options) error {
	if nativeTransport(o)&&runtime.GOOS!="windows"{return errors.New("Hikvision Native SDK доступен только в Windows x64")}
	if runtime.GOOS=="darwin"{o.Decoder="cpu"}
	if o.Vendor != "" && o.Vendor != "hikvision" && o.Vendor != "dahua" { return errors.New("unknown recorder protocol") }
	if o.Transport!=""&&o.Transport!="legacy"&&!nativeTransport(o){return errors.New("unknown media transport")}
	if nativeTransport(o)&&(!validNativeKey(o.EncryptionKey)||nativePort(o)<1||nativePort(o)>65535||o.Channel>maxChannels||o.Archive){return errors.New("SDK: проверьте параметры; архив через /clip")}
	if o.Vendor == "dahua" && o.Archive { return errors.New("Dahua archive playback is not yet implemented") }
	u, e := baseURL(o.Address)
	if e != nil {
		return e
	}
	if o.Archive {
		if _, e := archiveBody(o); e != nil {
			return e
		}
	}
	if o.User == "" || o.Password == "" || o.Channel < 1 || o.Channel > 1024 || (!nativeTransport(o)&&o.Codec != "hevc" && o.Codec != "h264") {
		return errors.New("Проверьте логин, пароль, номер канала и кодек")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.s.Running {
		return errors.New("Сначала остановите текущий сеанс")
	}
	folder := filepath.Join(a.root, "logs", time.Now().Format("2006-01-02_150405.000")+fmt.Sprintf("-slot%d", a.slotID))
	if o.Raw {
		if e = os.MkdirAll(folder, 0700); e != nil {
			return e
		}
	}
	l := &logger{folder: folder}
	if a.settings != nil {
		l.enabled = &a.settings.logging
	} else {
		if e = os.MkdirAll(folder, 0700); e != nil {
			return e
		}
		l.file, e = os.OpenFile(filepath.Join(folder, "diagnostic.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			return e
		}
	}
	a.archiveAudio = nil
	if o.Archive {
		a.archiveAudio = &psAudio{l: l}
	}
	a.ffmpeg = findFFmpeg(a.root)
	a.l = l
	a.frame = nil
	a.audio = nil
	a.audioEnd = 0
	a.previewSize.Store(nativeBounds(o.PreviewWidth,o.PreviewHeight))
	a.s = Stats{Running: true, State: "Подготовка", Codec: o.Codec, Folder: folder, FFmpeg: a.ffmpeg != ""}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	go a.run(ctx, o, u, l)
	return nil
}
func (a *app) stop() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
}
func (a *app) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	if r.URL.Path == "/" {
		if r.URL.Query().Get("key") != a.token {
			http.Error(w, "Invalid local access key", 403)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' blob: data:; connect-src 'self'; frame-ancestors 'none'")
		fmt.Fprint(w, strings.ReplaceAll(strings.ReplaceAll(page, "__TOKEN__", a.token),"__PLATFORM__",runtime.GOOS))
		return
	}
	if r.Header.Get("X-Bridge-Key") != a.token && !((r.URL.Path == "/frame" || r.URL.Path == "/lease") && r.URL.Query().Get("key") == a.token) {
		http.Error(w, "Forbidden", 403)
		return
	}
	if a.slotID == 0 && r.URL.Query().Get("slot") != "" {
		n, e := strconv.Atoi(r.URL.Query().Get("slot"))
		if e != nil || n < 1 || n > maxChannels {
			http.Error(w, "invalid slot", 400)
			return
		}
		switch r.URL.Path {
		case "/start", "/stop", "/status", "/frame", "/audio", "/openlogs", "/preview-size":
			a.slotsMu.Lock()
			if a.slots == nil {
				a.slots = map[int]*app{}
			}
			c := a.slots[n]
			if c == nil {
				c = &app{token: a.token, root: a.root, settings: a.settings, slotID: n, s: Stats{State: "Ожидание", FFmpeg: findFFmpeg(a.root) != ""}}
				a.slots[n] = c
			}
			a.slotsMu.Unlock()
			c.serve(w, r)
			return
		default:
			http.Error(w, "invalid slot route", 400)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	switch r.URL.Path {
	case "/lease":
		a.lease(w, r)
	case "/activate":
		if r.Method != "POST" || a.life == nil {
			http.Error(w, "Method", 405)
			return
		}
		a.openUI()
		reply(map[string]bool{"ok": true})
	case "/ffmpeg":
		a.serveFFmpeg(w, r)
	case "/hik-sdk":
		a.serveNativeSDK(w,r)
	case "/preview-size":
		if r.Method!=http.MethodPost{http.Error(w,"Method",405);return}
		var sz nativeSize
		if json.NewDecoder(http.MaxBytesReader(w,r.Body,1024)).Decode(&sz)!=nil||sz.Width<1||sz.Width>8192||sz.Height<1||sz.Height>8192{http.Error(w,"Invalid preview size",400);return}
		a.previewSize.Store(nativeBounds(sz.Width,sz.Height))
		reply(map[string]bool{"ok":true})
	case "/export":
		a.serveExport(w, r)
	case "/export-progress":
		a.serveExportProgress(w,r)
	case "/mosaic":
		a.serveMosaic(w, r)
	case "/openexports":
		if r.Method != "POST" {
			http.Error(w, "Method", 405)
			return
		}
		p := filepath.Join(a.root, "exports")
		_ = os.MkdirAll(p, 0700)
		openFolder(p)
		reply(map[string]bool{"ok": true})
	case "/probe":
		a.serveProbe(w, r)
	case "/nvr-probe":
		a.serveNVRProbe(w,r)
	case "/dahua-index":
		a.serveDahuaIndex(w, r)
	case "/ui-event":
		a.serveUIEvent(w,r)
	case "/history":
		a.serveHistory(w,r)
	case "/settings":
		if a.settings == nil {
			http.Error(w, "settings unavailable", 500)
			return
		}
		if r.Method == "POST" {
			var p preferences
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p) != nil {
				http.Error(w, "bad settings", 400)
				return
			}
			if e := a.settings.set(p); e != nil {
				reply(map[string]string{"error": e.Error()})
				return
			}
		}
		reply(a.settings.get())
	case "/status":
		if r.URL.Query().Get("brief")=="1"{a.mu.Lock();s:=a.s;a.mu.Unlock();reply(map[string]any{"stats":s});return}
		s, l := a.status()
		reply(map[string]any{"stats": s, "events": l})
	case "/start":
		if r.Method != "POST" {
			http.Error(w, "Method", 405)
			return
		}
		var o Options
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&o) != nil {
			http.Error(w, "Bad request", 400)
			return
		}
		if e := a.begin(o); e != nil {
			reply(map[string]string{"error": e.Error()})
			return
		}
		reply(map[string]bool{"ok": true})
	case "/stop":
		if r.Method != "POST" {
			http.Error(w, "Method", 405)
			return
		}
		a.stop()
		reply(map[string]bool{"ok": true})
	case "/archive-traffic":
		reply(map[string]uint64{"bytes": a.archiveBytes.Load()})
	case "/clip":
		a.serveClip(w, r)
	case "/calendar", "/records", "/oldest", "/latest":
		if r.Method != "POST" {
			http.Error(w, "Method", 405)
			return
		}
		var o ArchiveOptions
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&o) != nil {
			http.Error(w, "Bad request", 400)
			return
		}
		a.mu.Lock()
		running := a.s.Running
		a.mu.Unlock()
		if running {
			reply(map[string]string{"error": "Сначала остановите поток"})
			return
		}
		kind := "records"
		if r.URL.Path == "/calendar" {
			kind = "calendar"
		} else if r.URL.Path == "/oldest" {
			kind = "oldest"
		} else if r.URL.Path == "/latest" {
			kind = "latest"
		}
		v, e := a.archiveQuery(r.Context(), o, kind)
		if e != nil {
			reply(map[string]string{"error": e.Error()})
			return
		}
		reply(map[string]any{"data": v})
	case "/audio":
		a.mu.Lock()
		end := a.audioEnd
		start := end - int64(len(a.audio))
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		if since > end {
			since = end
		}
		if since < start {
			since = start
		}
		b := append([]byte(nil), a.audio[since-start:]...)
		a.mu.Unlock()
		reply(map[string]any{"end": end, "data": b})
	case "/frame":
		a.mu.Lock()
		b := a.frame
		a.mu.Unlock()
		if len(b) == 0 {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(b)
	case "/openlogs":
		if r.Method != "POST" {
			http.Error(w, "Method", 405)
			return
		}
		a.mu.Lock()
		p := a.s.Folder
		a.mu.Unlock()
		if p == "" {
			p = filepath.Join(a.root, "logs")
		}
		os.MkdirAll(p, 0700)
		openFolder(p)
		reply(map[string]bool{"ok": true})
	case "/quit":
		if r.Method != "POST" {
			http.Error(w, "Method", 405)
			return
		}
		reply(map[string]bool{"ok": true})
		a.shutdown()
	default:
		http.NotFound(w, r)
	}
}
func openFolder(s string) {
	switch runtime.GOOS {
	case "windows": _ = exec.Command("explorer.exe",s).Start()
	case "darwin": _ = exec.Command("/usr/bin/open",s).Start()
	default: _ = exec.Command("xdg-open",s).Start()
	}
}
func main() {
	exe, _ := os.Executable()
	root := filepath.Dir(exe)
	if len(os.Args)>1&&os.Args[1]=="--hik-native-worker"{os.Exit(nativeWorker(root))}
	if len(os.Args)>1&&os.Args[1]=="--hik-native-check"{os.Exit(nativeCheck(root))}
	if len(os.Args) > 1 && os.Args[1] == "--selftest" {
		selftest()
		return
	}
	if runtime.GOOS=="darwin"{
		var e error
		root,e=macDataRoot()
		if e!=nil{fmt.Fprintln(os.Stderr,e);os.Exit(1)}
	}
	a := &app{token: randomToken(), root: root, settings: loadSettings(root), s: Stats{State: "Ожидание", FFmpeg: findFFmpeg(root) != ""}}
	if e := runInstance(a); e != nil {
		startupError(root, e)
		if runtime.GOOS=="darwin"{os.Exit(1)}
	}
}
func selftest() {
	fmt.Println("request", hex.EncodeToString(playBody(1, false)))
	fmt.Println("keepalive", hex.EncodeToString(keepBody()))
	fmt.Println("sha", sha("abc"))
}

func (a *app) addAudio(b []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.audio = append(a.audio, b...)
	a.audioEnd += int64(len(b))
	if len(a.audio) > 16000 {
		a.audio = append([]byte(nil), a.audio[len(a.audio)-16000:]...)
	}
}
func (a *app) newLogger(prefix string) (*logger, error) {
	folder := filepath.Join(a.root, "logs", time.Now().Format("2006-01-02_150405.000")+fmt.Sprintf("-%s-slot%d", prefix, a.slotID))
	l := &logger{folder: folder}
	if a.settings != nil {
		l.enabled = &a.settings.logging
		return l, nil
	}
	if e := os.MkdirAll(folder, 0700); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(filepath.Join(folder, "diagnostic.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		return nil, e
	}
	l.file = f
	return l, nil
}
func startupError(root string, e error) {
	_ = os.WriteFile(filepath.Join(root, "startup-error.txt"), []byte(e.Error()), 0600)
	fmt.Fprintln(os.Stderr, e)
}
