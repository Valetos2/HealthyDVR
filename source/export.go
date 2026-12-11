package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var errEnough = errors.New("requested timestamp reached")

type exportRequest struct {
	Options
	Sound      bool
	Mode       string
	AspectMode string
	outputDir  string
	videoOnly  bool
	trimBefore float64
}
type captureExport struct {
	f      io.Writer
	ps     *psAudio
	target int64
	bytes  int64
	ctx context.Context
	lastProgress time.Time
}

func (x *captureExport) Write(b []byte) (int, error) {
	x.bytes += int64(len(b))
	if x.bytes > 2<<30 {
		return 0, fmt.Errorf("export source exceeds 2 GiB")
	}
	n, e := x.f.Write(b)
	if e != nil {
		return n, e
	}
	x.ps.Write(b)
	if x.ctx!=nil&&time.Since(x.lastProgress)>250*time.Millisecond{
		x.lastProgress=time.Now()
		if x.ps.baseSet{exportMeasure(x.ctx,float64(ptsDelta(x.ps.lastVideo,x.ps.base)),float64(x.target),x.bytes)}else{exportMeasure(x.ctx,0,0,x.bytes)}
	}
	if x.ps.baseSet && ptsDelta(x.ps.lastVideo, x.ps.base) >= x.target {
		return n, errEnough
	}
	return n, nil
}
func ptsDelta(p, b int64) int64 { return (p-b+(1<<32))%(1<<33) - (1 << 32) }
func (a *app) serveExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method", 405)
		return
	}
	var q exportRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&q) != nil {
		http.Error(w, "Bad request", 400)
		return
	}
	updateMu.Lock()
	if updateStatus.Running {
		updateMu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"error": "Дождитесь завершения операции FFmpeg"})
		return
	}
	done := a.jobStart()
	updateMu.Unlock()
	defer done()
	ctx,finish,e:=exportBegin(r.Context(),r.URL.Query().Get("job"));if e!=nil{json.NewEncoder(w).Encode(map[string]string{"error":e.Error()});return}
	var p,warning string
	defer func(){finish(e)}()
	if nativeTransport(q.Options){p,warning,e=a.nativeExport(ctx,q)}else{p,warning,e=a.exportOne(ctx,q)}
	if e != nil {
		json.NewEncoder(w).Encode(map[string]string{"error": e.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"file": p, "warning": warning})
}
func (a *app) exportSegment(parent context.Context, q exportRequest) (file, warning string, err error) {
	o := q.Options
	if nativeTransport(o){return "","",errors.New("SDK: используйте отдельный экспорт H.264")}
	if o.Vendor=="dahua"{return "","",fmt.Errorf("Dahua export is not implemented")}
	o.Archive = true
	o.Sub = false
	u, e := baseURL(o.Address)
	if e != nil {
		return "", "", e
	}
	from, e := time.Parse(time.RFC3339, o.From)
	if e != nil {
		return "", "", e
	}
	to, e := time.Parse(time.RFC3339, o.To)
	if e != nil {
		return "", "", e
	}
	duration := to.Sub(from).Seconds()
	if duration < 1 || duration > 86400 || o.Channel < 1 || o.Channel > 1024 || o.User == "" || o.Password == "" {
		return "", "", fmt.Errorf("Экспорт: один непрерывный интервал до суток")
	}
	if q.AspectMode != "" && !validAspect(q.AspectMode) {
		return "", "", fmt.Errorf("invalid aspect")
	}
	if q.Mode != "copy" && q.Mode != "h264" {
		return "", "", fmt.Errorf("invalid export mode")
	}
	ff := findFFmpeg(a.root)
	if ff == "" {
		return "", "", fmt.Errorf("FFmpeg не найден")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(duration*2+90)*time.Second)
	defer cancel()
	l, e := a.newLogger(fmt.Sprintf("export-ch%d", o.Channel))
	if e != nil {
		return "", "", e
	}
	defer l.close()
	defer func() {
		if err != nil {
			l.add("ERROR", "export.error", err.Error())
		}
	}()
	dir := q.outputDir
	if dir == "" {
		dir = filepath.Join(a.root, "exports")
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", "", e
	}
	temp, e := os.MkdirTemp(dir, ".export-")
	if e != nil {
		return "", "", e
	}
	defer os.RemoveAll(temp)
	c := client()
	defer c.CloseIdleConnections()
	exportStage(ctx,"Подключение к архиву")
	session, e := authenticate(ctx, c, u, o, l)
	o.Password = ""
	if e != nil {
		return "", "", e
	}
	defer func() {
		lc, cc := context.WithTimeout(context.Background(), 3*time.Second)
		defer cc()
		_, _ = api(lc, c, u, "PUT", "/ISAPI/Security/sessionLogout", session, nil, l)
	}()
	conn, res, e := archiveConnect(ctx, u, session, o, l)
	if e != nil {
		return "", "", e
	}
	defer conn.Close()
	defer res.Body.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-stop:
		}
	}()
	psfile := filepath.Join(temp, "source.ps")
	f, e := os.Create(psfile)
	if e != nil {
		return "", "", e
	}
	audio := filepath.Join(temp, "audio.ulaw")
	var spool *audioSpool
	if q.Sound {
		spool, e = newAudioSpool(audio, int64(duration*8000))
		if e != nil {
			f.Close()
			return "", "", e
		}
		defer spool.close()
	}
	ps := &psAudio{packetLimit: 100, l: l, onAudio: func(pts, base int64, b []byte) {
		if spool != nil {
			spool.put(pts, base, b)
		}
	}}
	exportStage(ctx,"Получение видеоданных")
	wr := &captureExport{f: f, ps: ps, target: int64(duration * 90000),ctx:ctx}
	e = consumeArchive(&deadlineReader{conn: conn, r: res.Body}, wr, l, func(Stats) {})
	ce := f.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write(archiveControl(9))
	conn.Close()
	if ce != nil {
		return "", "", ce
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if e != nil && !errors.Is(e, errEnough) && !errors.Is(e, io.EOF) && !errors.Is(e, io.ErrUnexpectedEOF) {
		return "", "", e
	}
	if !ps.baseSet || wr.bytes < 1024 {
		return "", "", fmt.Errorf("Нет пригодных видеоданных")
	}
	actual := float64(ptsDelta(ps.lastVideo, ps.base)) / 90000
	if actual < duration-.5 {
		warning = fmt.Sprintf("Получено %.2f с из %.2f с; проверьте границы записи", actual, duration)
	}
	if actual < 0 {
		return "", "", fmt.Errorf("invalid video timestamps")
	}
	exportStage(ctx,"Подготовка аудио")
	hasAudio := false
	if spool != nil {
		hasAudio, e = spool.finish()
		if e != nil {
			return "", "", e
		}
	}
	if q.Sound && !hasAudio {
		warning = strings.TrimSpace(warning + " Звук не распознан.")
	}
	out := filepath.Join(temp, "video.mp4")
	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-fflags", "+genpts+discardcorrupt", "-f", "mpeg", "-i", psfile}
	if hasAudio && !q.videoOnly {
		args = append(args, "-f", "mulaw", "-ar", "8000", "-ac", "1", "-i", audio)
	}
	args = append(args, "-map", "0:v:0")
	if hasAudio && !q.videoOnly {
		args = append(args, "-map", "1:a:0", "-c:a", "aac", "-b:a", "48k", "-ac", "1", "-ar", "16000")
	} else {
		args = append(args, "-an")
	}
	if q.Mode == "copy" {
		args = append(args, "-c:v", "copy")
		probe := exec.CommandContext(ctx, ff, "-hide_banner", "-f", "mpeg", "-i", psfile)
		configureCommand(probe)
		info, _ := probe.CombinedOutput()
		if strings.Contains(string(info), "Video: hevc") {
			args = append(args, "-tag:v", "hvc1")
		}
	} else {
		args = append(args, "-c:v", "libx264", "-preset", "fast", "-crf", "18", "-pix_fmt", "yuv420p")
	}
	if ratio, ok := aspectRatio(q.AspectMode); ok {
		args = append(args, "-aspect", ratio)
	}
	args = append(args, "-t", strconv.FormatFloat(duration, 'f', 3, 64), "-video_track_timescale", "90000", "-movie_timescale", "90000", "-movflags", "+faststart", "-map_metadata", "-1", "-y", out)
	stage:="Упаковка MP4 и звук";if q.Mode=="h264"{stage="Перекодирование H.264 и звук"}
	exportStage(ctx,stage)
	b,e:=exportFF(ctx,ff,"",args,mathMinDuration(duration,actual))
	if e != nil {
		return "", "", fmt.Errorf("FFmpeg export: %v: %s", e, string(b))
	}
	if q.videoOnly {
		cut := 0.0
		if q.trimBefore > 0 {
			exportStage(ctx,"Поиск и обрезка по ключевому кадру")
			cut, e = previousKeyframe(ctx, ff, out, q.trimBefore)
			if e != nil {
				return "", "", e
			}
			if cut > 0.0001 {
				trimmed := filepath.Join(temp, "trim.mp4")
				cmd := exec.CommandContext(ctx, ff, "-v", "error", "-ss", fmt.Sprintf("%.6f", cut), "-i", out, "-map", "0:v:0", "-c:v", "copy", "-video_track_timescale", "90000", "-movie_timescale", "90000", "-movflags", "+faststart", "-y", trimmed)
				configureCommand(cmd)
				if b, e := cmd.CombinedOutput(); e != nil {
					return "", "", fmt.Errorf("keyframe cut: %v: %s", e, b)
				}
				out = trimmed
			}
			warning = strings.TrimSpace(warning + fmt.Sprintf(" Начало по ключевому кадру (относительно запрошенного DVR начала: %.3f с; абсолютное время не подтверждено).", cut))
		}
		if q.Sound && hasAudio && cut > 0 {
			if e = trimAudioFile(audio, int64(cut*8000+.5)); e != nil {
				return "", "", e
			}
		}

	}
	exportStage(ctx,"Проверка MP4 и сохранение")
	if st, e := os.Stat(out); e != nil || st.Size() < 1024 {
		return "", "", fmt.Errorf("empty MP4")
	}
	if e=exportValidate(out);e!=nil{return "","",e}
	name := fmt.Sprintf("ch%03d_%s_%s.mp4", o.Channel, from.Format("20060102-150405"), time.Now().Format("150405.000"))
	dest := filepath.Join(dir, name)
	if e = os.Rename(out, dest); e != nil {
		return "", "", e
	}
	if q.videoOnly && q.Sound && hasAudio {
		if e = os.Rename(audio, dest+".ulaw"); e != nil {
			os.Remove(dest)
			return "", "", e
		}
	}
	l.add("INFO", "export.complete", map[string]any{"file": name, "seconds": actual, "audio": hasAudio})
	return dest, warning, nil
}

func mathMinDuration(a,b float64)float64{if b>0&&b<a{return b};return a}
