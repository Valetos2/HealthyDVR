package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A finite, independently seekable archive clip. Time is relative to the
// first decoded picture, not an independently verified DVR wall-clock time.
var clipPTSLine = regexp.MustCompile(`\bn:\s*(\d+)\s+pts:\s*\S+\s+pts_time:\s*(\S+)`)

// The filter emits one timestamp per JPEG, in presentation order.
func clipTime(line string) (int, float64, bool) {
	m := clipPTSLine.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	n, e := strconv.Atoi(m[1])
	t, e2 := strconv.ParseFloat(m[2], 64)
	return n, t, e == nil && e2 == nil && n >= 0 && n < 4096 && !math.IsNaN(t) && !math.IsInf(t, 0)
}

const maxClipSeconds = 12

// Limit simultaneous archive CGI/decoder work, including canceled clients
// whose server-side processes are still unwinding.
var dahuaClipSlots=make(chan struct{},2)
var hikClipSlots=make(chan struct{},4)

type clipResult struct {
	Picture  pictureInfo `json:"picture"`
	Frames   [][]byte    `json:"frames"`
	FPS      float64     `json:"fps"`
	Times    []float64   `json:"times"`
	Audio    []byte      `json:"audio,omitempty"`
	FirstPTS int64       `json:"firstPTS"`
	HasPTS   bool        `json:"hasPTS"`
	Folder   string      `json:"folder"`
	Events   []event     `json:"events"`
	Warning  string      `json:"warning,omitempty"`
}

func (a *app) serveClip(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method", 405)
		return
	}
	var o Options
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&o) != nil {
		http.Error(w, "Bad request", 400)
		return
	}
	v, e := a.archiveClip(r.Context(), o)
	if e != nil {
		json.NewEncoder(w).Encode(map[string]string{"error": e.Error()})
		return
	}
	json.NewEncoder(w).Encode(v)
}

func (a *app) archiveClip(parent context.Context, o Options) (out clipResult, err error) {
	o.Archive = true
	if nativeTransport(o){return a.nativeClip(parent,o)}
	u, e := baseURL(o.Address)
	if e != nil {
		return out, e
	}
	if o.Channel < 1 || o.Channel > 1024 || o.User == "" || o.Password == "" {
		return out, fmt.Errorf("invalid channel or credentials")
	}
	from, e := time.Parse(time.RFC3339, o.From)
	if e != nil {
		return out, e
	}
	to, e := time.Parse(time.RFC3339, o.To)
	if e != nil {
		return out, e
	}
	duration := to.Sub(from).Seconds()
	if duration <= 0 || duration > maxClipSeconds {
		return out, fmt.Errorf("clip duration must be 1–12 seconds")
	}
	if _, e = archiveBody(o); e != nil {
		return out, e
	}
	ff := findFFmpeg(a.root)
	if ff == "" {
		return out, fmt.Errorf("FFmpeg не найден")
	}
	slots:=hikClipSlots
	if o.Vendor=="dahua"{slots=dahuaClipSlots}
	queueCtx,queueCancel:=context.WithTimeout(parent,35*time.Second)
	defer queueCancel()
	select{case slots<-struct{}{}:case <-queueCtx.Done():return out,queueCtx.Err()}
	defer func(){<-slots}()
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	l, e := a.newLogger(fmt.Sprintf("clip-ch%d", o.Channel))
	if e != nil {
		return out, e
	}
	defer l.close()
	defer func() {
		if err != nil {
			l.add("ERROR", "clip.error", err.Error())
		}
	}()
	out.Folder = l.folder
	l.add("INFO", "clip.start", map[string]any{"channel": o.Channel, "from": o.From, "to": o.To, "fps": "native"})
	var rd io.Reader
	var stopConn func()
	format:="mpeg"
	probeSize,analyzeDuration:="32768","300000"
	isDahua:=o.Vendor=="dahua"
	if isDahua {
		format="dhav";probeSize="1048576";analyzeDuration="1000000"
		body,e:=dahuaArchiveOpenRetry(ctx,u,o,from,to,l)
		o.Password=""
		if e!=nil{return out,e}
		defer body.Close()
		rd=&archiveMeter{r:body,a:a}
		stopConn=func(){body.Close()}
	}else{
		c := client()
		defer c.CloseIdleConnections()
		session, e := authenticate(ctx, c, u, o, l)
		o.Password = ""
		if e != nil {return out,e}
		defer func() {
			lc, cc := context.WithTimeout(context.Background(), 3*time.Second)
			defer cc()
			_, _ = api(lc, c, u, "PUT", "/ISAPI/Security/sessionLogout", session, nil, l)
		}()
		conn,res,e:=archiveConnect(ctx,u,session,o,l)
		if e!=nil{return out,e}
		defer conn.Close()
		defer res.Body.Close()
		stopConn=func(){
			_ = conn.SetWriteDeadline(time.Now().Add(300*time.Millisecond))
			_, _ = conn.Write(archiveControl(9))
			_ = conn.Close()
		}
		rd=&archiveMeter{r:&deadlineReader{conn:conn,r:res.Body},a:a}
	}
	done := make(chan struct{})
	defer close(done)
	var stopOnce sync.Once
	go func() {
		select {
		case <-ctx.Done():stopOnce.Do(stopConn)
		case <-done:
		}
	}()
	if o.Raw {
		if e = os.MkdirAll(l.folder, 0700); e != nil {
			return out, e
		}
		f, e := os.Create(filepath.Join(l.folder, "archive.raw"))
		if e != nil {
			return out, e
		}
		defer f.Close()
		rd = io.TeeReader(rd, &limitedWriter{w: f, max: rawLimit, l: l})
	}
	// The DVR can send faster than real time. Bound decoding to the requested clip.
	cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "info", "-nostats", "-nostdin", "-filter_threads", "1", "-fflags", "+discardcorrupt", "-probesize", probeSize, "-analyzeduration", analyzeDuration, "-f", format, "-threads", previewThreads(o), "-i", "pipe:0", "-map", "0:v:0", "-an", "-vf", "showinfo=checksum=0,scale='min(960,iw)':-2", "-fps_mode", "passthrough", "-t", fmt.Sprintf("%.3f", duration), "-c:v", "mjpeg", "-q:v", "6", "-threads", "1", "-f", "image2pipe", "pipe:1")
	configureCommand(cmd)
	in, e := cmd.StdinPipe()
	if e != nil {
		return out, e
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return out, e
	}
	stderr, e := cmd.StderrPipe()
	if e != nil {
		return out, e
	}
	if e = cmd.Start(); e != nil {
		return out, e
	}
	ps := &psAudio{l: l}
	inputDone := make(chan error, 1)
	stderrDone := make(chan struct{})
	pts := map[int]float64{}
	go func() {
		defer close(stderrDone)
		var diag dahuaDecoderLog
		defer diag.flush(l)
		sc := bufio.NewScanner(stderr)
		sc.Split(splitFFmpeg)
		for sc.Scan() {
			if n, t, ok := clipTime(sc.Text()); ok {
				pts[n] = t
				if v, ok := parsePictureInfo(sc.Text()); ok {
					out.Picture = v
				}
			} else if isDahua {
				diag.add(l,sc.Text(),time.Now())
			} else if line:=strings.TrimSpace(sc.Text());line!=""&&!strings.Contains(line,"showinfo") {
				l.add("DEBUG", "clip.ffmpeg", line)
			}
		}
	}()
	go func() {
		defer in.Close()
		if isDahua{
			limit:=&io.LimitedReader{R:rd,N:dahuaArchiveMaxBytes+1}
			_,err:=io.Copy(in,limit)
			if limit.N==0{err=fmt.Errorf("Dahua archive: exceeds 32 MiB")}
			inputDone<-err
		}else{
			e := consumeArchive(rd, io.MultiWriter(ps, in), l, func(Stats) {})
			inputDone <- e
		}
	}()
	// Split JPEG output; fail explicitly if full-rate data exceeds the memory budget.
	br := bufio.NewReaderSize(stdout, 65536)
	var b []byte
	var prev byte
	inside := false
	total := 0
	tooLarge := false
	for {
		v, e := br.ReadByte()
		if e != nil {
			break
		}
		if !inside && prev == 255 && v == 216 {
			inside = true
			b = []byte{255, 216}
		} else if inside {
			b = append(b, v)
			if prev == 255 && v == 217 {
				ww, hh := jpegSize(b)
				if ww > 0 && hh > 0 {
					total += len(b)
					if total > 64<<20 || len(out.Frames) >= 4096 {
						tooLarge = true
						cancel()
						break
					}
					out.Frames = append(out.Frames, b)
				}
				inside = false
				b = nil
			} else if len(b) > 4<<20 {
				inside = false
				b = nil
			}
		}
		prev = v
	}
	stopOnce.Do(stopConn)
	_ = in.Close()
	inputErr := <-inputDone
	<-stderrDone
	waitErr := cmd.Wait()
	if tooLarge {
		return out, fmt.Errorf("full-rate archive clip exceeds memory limit")
	}
	if len(out.Frames) == 0 {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, fmt.Errorf("archive clip: no decoded frames (%v; %v)", inputErr, waitErr)
	}
	// stderr has been joined; validate the frame-to-timestamp mapping.
	first, ok := pts[0]
	if !ok {
		return out, fmt.Errorf("archive clip: missing frame timestamps")
	}
	out.Times = make([]float64, len(out.Frames))
	for i := range out.Frames {
		t, ok := pts[i]
		if !ok || (i > 0 && t-first < out.Times[i-1]) {
			return out, fmt.Errorf("archive clip: missing or nonmonotonic frame timestamp %d", i)
		}
		out.Times[i] = t - first
	}
	if len(out.Times) > 1 && out.Times[len(out.Times)-1] > 0 {
		out.FPS = float64(len(out.Times)-1) / out.Times[len(out.Times)-1]
	}
	tail := out.Times[len(out.Times)-1]
	if out.FPS > 0 {
		tail += 1 / out.FPS
	} else {
		tail += 0.1
	}
	tail = math.Min(duration, tail)
	ps.mu.Lock()
	out.HasPTS = ps.baseSet
	out.FirstPTS = ps.base
	if ps.baseSet {
		audio := make([]byte, int(math.Ceil(tail*8000)))
		for i := range audio {
			audio[i] = 255
		}
		has := false
		for _, p := range ps.packets {
			d := (p.pts-ps.base+(1<<32))%(1<<33) - (1 << 32)
			offset := int(d * 8000 / 90000)
			if offset >= 0 && offset < len(audio) {
				copy(audio[offset:], p.data)
				has = true
			}
		}
		if has {
			out.Audio = audio
		}
	}
	ps.mu.Unlock()
	if isDahua{
		out.Warning="Dahua TEST: время кадров относительно первого декодированного кадра; точность привязки к часам NVR и звук не проверены"
	}
	if tail < duration-0.2 {
		if out.Warning!=""{out.Warning+=". "}
		out.Warning += fmt.Sprintf("Получено %.2f из %.2f секунд; конец клипа может быть неполным", tail, duration)
	}
	l.add("INFO", "clip.end", map[string]any{"frames": len(out.Frames), "duration": tail, "fps": out.FPS, "audio_bytes": len(out.Audio), "first_pts": out.FirstPTS, "warning": out.Warning})
	out.Events = l.snapshot()
	return out, nil
}
