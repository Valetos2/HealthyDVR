package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed gap.png
var gapImage []byte

type mosaicRequest struct {
	Options
	Channels     []int
	Aspects      map[int]bool
	AspectModes  map[int]string
	Rotations map[int]int
	SoundChannel int
	Width        int
	Encoder      string
}
type tileRect struct{ X, Y, W, H int }
type mosaicPart struct {
	Tile            int
	Start, Duration float64
	File            string
	Audio           bool
}

func tileRects(n, w, h int) []tileRect {
	if n <= 0 {
		return nil
	}
	cols := int(math.Round(math.Sqrt(float64(n))))
	if n == 2 {
		cols = 2
	}
	rows := make([]int, cols)
	base, rem := n/cols, n%cols
	total := 0.0
	for c := range rows {
		rows[c] = base
		if c >= cols-rem {
			rows[c]++
		}
		total += 1 / float64(rows[c])
	}
	x := make([]int, cols+1)
	sum := 0.0
	for c, r := range rows {
		sum += 1 / float64(r)
		x[c+1] = int(math.Round(float64(w)*sum/total/2)) * 2
	}
	x[cols] = w
	v := make([]tileRect, 0, n)
	for r := 0; r <= base; r++ {
		for c, k := range rows {
			if r >= k {
				continue
			}
			y0 := int(math.Round(float64(h)*float64(r)/float64(k)/2)) * 2
			y1 := int(math.Round(float64(h)*float64(r+1)/float64(k)/2)) * 2
			v = append(v, tileRect{x[c], y0, x[c+1] - x[c], y1 - y0})
		}
	}
	return v
}

type period struct{ a, b time.Time }

func mergePeriods(spans []RecordSpan, from, to time.Time) []period {
	var p []period
	for _, s := range spans {
		a, e := time.Parse(time.RFC3339, s.Start)
		b, f := time.Parse(time.RFC3339, s.End)
		if e != nil || f != nil {
			continue
		}
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		if b.Sub(a) >= time.Second {
			p = append(p, period{a, b})
		}
	}
	sort.Slice(p, func(i, j int) bool { return p[i].a.Before(p[j].a) })
	var out []period
	for _, x := range p {
		if len(out) > 0 && !x.a.After(out[len(out)-1].b) {
			if x.b.After(out[len(out)-1].b) {
				out[len(out)-1].b = x.b
			}
		} else {
			out = append(out, x)
		}
	}
	return out
}
func (a *app) serveMosaic(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method", 405)
		return
	}
	var q mosaicRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&q) != nil {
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
	ctx,finish,err:=exportBegin(r.Context(),r.URL.Query().Get("job"));if err!=nil{json.NewEncoder(w).Encode(map[string]string{"error":err.Error()});return}
	defer func(){finish(err)}()
	f,warning,err:=a.exportMosaic(ctx,q)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"file": f, "warning": warning})
}
func (a *app) exportMosaic(ctx context.Context, q mosaicRequest) (file, warning string, err error) {
	if nativeTransport(q.Options){return "","",fmt.Errorf("SDK mosaic export is not implemented")}
	if q.Vendor=="dahua"{return "","",fmt.Errorf("Dahua mosaic export is not implemented")}
	from, e := time.Parse(time.RFC3339, q.From)
	if e != nil {
		return "", "", e
	}
	to, e := time.Parse(time.RFC3339, q.To)
	if e != nil {
		return "", "", e
	}
	dur := to.Sub(from).Seconds()
	if dur < 1 || dur > 86400 || from.UTC().Format("2006-01-02") != to.Add(-time.Nanosecond).UTC().Format("2006-01-02") || len(q.Channels) < 2 || len(q.Channels) > maxChannels {
		return "", "", fmt.Errorf("Композиция: 2–32 камеры, один день, до суток")
	}
	if q.Width != 1920 && q.Width != 3840 {
		return "", "", fmt.Errorf("invalid resolution")
	}
	if q.Encoder != "libx264" && q.Encoder != "h264_nvenc" && q.Encoder != "h264_qsv" && q.Encoder != "h264_amf" {
		return "", "", fmt.Errorf("invalid encoder")
	}
	seen := map[int]bool{}
	for _, ch := range q.Channels {
		if ch < 1 || ch > 1024 || seen[ch] {
			return "", "", fmt.Errorf("invalid channels")
		}
		seen[ch] = true
	}
	for _, v := range q.AspectModes {
		if !validAspect(v) {
			return "", "", fmt.Errorf("invalid aspect")
		}
	}
	for ch,v:=range q.Rotations{if !seen[ch]||!validRotation(v){return "","",fmt.Errorf("invalid rotation")}}
	if q.SoundChannel != 0 && !seen[q.SoundChannel] {
		return "", "", fmt.Errorf("invalid audio channel")
	}
	ff := findFFmpeg(a.root)
	if ff == "" {
		return "", "", fmt.Errorf("FFmpeg не найден")
	}
	dir := filepath.Join(a.root, "exports")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", "", e
	}
	tmp, e := os.MkdirTemp(dir, ".mosaic-")
	if e != nil {
		return "", "", e
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	l, e := a.newLogger("mosaic")
	if e != nil {
		return "", "", e
	}
	defer l.close()
	defer func() {
		if err != nil {
			l.add("ERROR", "mosaic.error", err.Error())
		}
	}()
	filterOption, e := mosaicFilterOption(ctx, ff, tmp)
	if e != nil {
		return "", "", e
	}
	l.add("INFO", "mosaic.filter_option", filterOption)
	warnings := []string{"Синхронизация по запрошенному времени, точность до кадра пока не гарантируется."}
	var parts []mosaicPart
	type pending struct {
		tile int
		p    period
	}
	var jobs []pending
	exportStage(ctx,"Поиск записей камер")
	for i, ch := range q.Channels {
		exportPart(ctx,i+1,len(q.Channels),ch);exportMeasure(ctx,float64(i),float64(len(q.Channels)),0)
		o := q.Options
		o.Channel = ch
		o.Sub = false
		v, e := a.archiveQuery(ctx, ArchiveOptions{Options: o, Day: from.UTC().Format("2006-01-02")}, "records")
		if e != nil {
			return "", "", e
		}
		spans, ok := v.([]RecordSpan)
		if !ok {
			return "", "", fmt.Errorf("invalid archive index")
		}
		for _, p := range mergePeriods(spans, from, to) {
			jobs = append(jobs, pending{i, p})
		}
	}
	if len(jobs) == 0 {
		return "", "", fmt.Errorf("Нет записей в выбранном интервале")
	}
	if len(jobs) > 256 {
		return "", "", fmt.Errorf("Более 256 фрагментов; выберите более короткий интервал")
	}
	l.add("INFO", "mosaic.plan", map[string]any{"segments": len(jobs), "channels": q.Channels, "encoder": q.Encoder})
	for i, j := range jobs {
		exportPart(ctx,i+1,len(jobs),q.Channels[j.tile])
		o := q.Options
		o.Channel = q.Channels[j.tile]
		o.From = j.p.a.Format(time.RFC3339)
		o.To = j.p.b.Format(time.RFC3339)
		o.Sub = false
		f, warning, e := a.exportSegment(ctx, exportRequest{Options: o, Sound: o.Channel == q.SoundChannel, Mode: "copy", outputDir: tmp})
		if e != nil {
			return "", "", fmt.Errorf("Канал %d: %w", o.Channel, e)
		}
		requested := j.p.b.Sub(j.p.a).Seconds()
		measured, e := mp4VideoDuration(f)
		if e != nil {
			return "", "", fmt.Errorf("Канал %d: %w", o.Channel, e)
		}
		actual, e := mosaicDuration(requested, measured)
		if e != nil {
			return "", "", fmt.Errorf("Канал %d, %s: %w", o.Channel, j.p.a.Format("15:04:05"), e)
		}
		if requested-actual > .08 || strings.Contains(warning, "Звук не распознан") {
			msg := fmt.Sprintf("Канал %d, %s: видео %.2f из %.2f с. %s", o.Channel, j.p.a.Format("15:04:05"), actual, requested, warning)
			warnings = append(warnings, msg)
			l.add("WARN", "mosaic.segment.short", msg)
		}
		l.add("INFO", "mosaic.segment", map[string]any{"index": i + 1, "total": len(jobs), "channel": o.Channel, "requested": requested, "actual": actual})
		parts = append(parts, mosaicPart{j.tile, j.p.a.Sub(from).Seconds(), actual, f, o.Channel == q.SoundChannel && !strings.Contains(warning, "Звук не распознан")})
	}
	gap := filepath.Join(tmp, "gap.png")
	if e = os.WriteFile(gap, gapImage, 0600); e != nil {
		return "", "", e
	}
	out := filepath.Join(tmp, "mosaic.mp4")
	parts, dur = compactParts(parts)
	for i := range parts {
		parts[i].File = filepath.Base(parts[i].File)
	}
	args := mosaicArgs(q, parts, filepath.Base(gap), filepath.Base(out), dur)
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-filter_complex" {
			if e = os.WriteFile(filepath.Join(tmp, "filters.txt"), []byte(args[i+1]), 0600); e != nil {
				return "", "", e
			}
			args[i] = filterOption
			args[i+1] = "filters.txt"
			break
		}
	}
	l.add("INFO", "mosaic.encode", map[string]any{"seconds": dur, "parts": len(parts)})
	exportPart(ctx,0,0,0);exportStage(ctx,"Композиция, кодирование и звук")
	b,e:=exportFF(ctx,ff,tmp,args,dur)
	if e != nil {
		return "", "", fmt.Errorf("FFmpeg mosaic: %v: %s", e, string(b))
	}
	if st, e := os.Stat(out); e != nil || st.Size() < 1024 {
		return "", "", fmt.Errorf("empty mosaic")
	}
	exportStage(ctx,"Проверка MP4 и сохранение")
	if e=exportValidate(out);e!=nil{return "","",e}
	dest := filepath.Join(dir, fmt.Sprintf("mosaic_%s_%s.mp4", from.Format("20060102-150405"), time.Now().Format("150405.000")))
	if e = os.Rename(out, dest); e != nil {
		return "", "", e
	}
	l.add("INFO", "mosaic.complete", map[string]any{"file": filepath.Base(dest), "seconds": dur})
	return dest, strings.Join(warnings, "\n"), nil
}

// Probe the actual executable before downloading any recordings. FFmpeg 7+
// can read the graph with -/filter_complex; older builds use the legacy flag.
func mosaicFilterOption(ctx context.Context, ff, dir string) (string, error) {
	name := "filter-probe.txt"
	path := filepath.Join(dir, name)
	if e := os.WriteFile(path, []byte("[0:v]null[out]"), 0600); e != nil {
		return "", e
	}
	defer os.Remove(path)
	var failures []string
	for _, option := range []string{"-/filter_complex", "-filter_complex_script"} {
		pc, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(pc, ff, "-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", "color=s=16x16:r=1", option, name, "-map", "[out]", "-frames:v", "1", "-f", "null", "-")
		cmd.Dir = dir
		configureCommand(cmd)
		b, e := cmd.CombinedOutput()
		cancel()
		if e == nil {
			return option, nil
		}
		failures = append(failures, fmt.Sprintf("%s: %v: %s", option, e, strings.TrimSpace(string(b))))
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", fmt.Errorf("FFmpeg не смог прочитать фильтры композиции: %s", strings.Join(failures, "\n"))
}

// DVR index boundaries are rounded; use the measured video coverage for
// small discrepancies, but refuse substantial losses rather than hiding them.
func mosaicDuration(requested, measured float64) (float64, error) {
	if math.IsNaN(measured) || math.IsInf(measured, 0) || measured <= 0 || requested <= 0 {
		return 0, fmt.Errorf("Некорректная длительность видеодорожки")
	}
	if requested-measured > math.Min(2, math.Max(.75, requested*.1)) {
		return 0, fmt.Errorf("Получено %.2f из %.2f с; существенная недостача видео, повторите экспорт", measured, requested)
	}
	return math.Min(requested, measured), nil
}
func mosaicArgs(q mosaicRequest, parts []mosaicPart, gap, out string, dur float64) []string {
	n := len(q.Channels)
	w, h := q.Width, q.Width*9/16
	rects := tileRects(n, w, h)
	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-filter_complex_threads", "2", "-loop", "1", "-framerate", "25", "-i", gap}
	for _, p := range parts {
		args = append(args, "-threads", "2", "-i", p.File)
	}
	var filters []string
	split := "[0:v]split=" + fmt.Sprint(n)
	for i := range rects {
		split += fmt.Sprintf("[g%d]", i)
	}
	filters = append(filters, split)
	var outputs, layout []string
	for i, r := range rects {
		last := fmt.Sprintf("b%d", i)
		filters = append(filters, fmt.Sprintf("[g%d]scale=%d:%d,setsar=1,trim=duration=%.3f[%s]", i, r.W, r.H, dur, last))
		for j, p := range parts {
			if p.Tile != i {
				continue
			}
			v := fmt.Sprintf("v%d", j)
			next := fmt.Sprintf("t%d_%d", i, j)
			scale := fmt.Sprintf("scale=%d:%d", r.W, r.H)
			mode := q.AspectModes[q.Channels[i]]
			if mode == "" && q.Aspects[q.Channels[i]] {
				mode = "auto"
			}
			rot:=q.Rotations[q.Channels[i]]
			prefix:=""
			switch rot{case 90:prefix="transpose=clock,";case -90:prefix="transpose=cclock,";case 180:prefix="hflip,vflip,"}
			if mode != "" && mode != "fill" {
				ratio := "dar"
				if v, ok := aspectRatio(mode); ok {
					ratio = strings.ReplaceAll(v, ":", "/")
					if rot==90||rot== -90{ratio="1/("+ratio+")"}
				}
				// Fit the requested display aspect inside the tile, not the coded raster.
				scale = fmt.Sprintf("scale=w='max(2,trunc(min(%d,%d*(%s))/2)*2)':h='max(2,trunc(min(%d,%d/(%s))/2)*2)',setsar=1,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", r.W, r.H, ratio, r.H, r.W, ratio, r.W, r.H)
			}
			filters = append(filters, fmt.Sprintf("[%d:v]trim=duration=%.3f,%s,setsar=1,fps=25,setpts=PTS-STARTPTS+%.3f/TB[%s]", j+1, p.Duration, prefix+scale, p.Start, v), fmt.Sprintf("[%s][%s]overlay=eof_action=pass:repeatlast=0:enable='gte(t,%.3f)*lt(t,%.3f)'[%s]", last, v, p.Start, p.Start+p.Duration, next))
			last = next
		}
		outputs = append(outputs, "["+last+"]")
		layout = append(layout, fmt.Sprintf("%d_%d", r.X, r.Y))
	}
	filters = append(filters, fmt.Sprintf("%sxstack=inputs=%d:layout=%s:fill=black,pad=%d:%d:0:0,format=yuv420p[vout]", strings.Join(outputs, ""), n, strings.Join(layout, "|"), w, h))
	audioLabels := []string{}
	if q.SoundChannel != 0 {
		filters = append(filters, fmt.Sprintf("anullsrc=r=16000:cl=mono,atrim=duration=%.3f[asilence]", dur))
		audioLabels = append(audioLabels, "[asilence]")
		for i, p := range parts {
			if !p.Audio {
				continue
			}
			label := fmt.Sprintf("a%d", i)
			filters = append(filters, fmt.Sprintf("[%d:a]atrim=duration=%.3f,asetpts=PTS-STARTPTS,aresample=16000,adelay=%d:all=1[%s]", i+1, p.Duration, int(p.Start*1000), label))
			audioLabels = append(audioLabels, "["+label+"]")
		}
		if len(audioLabels) == 1 {
			filters = append(filters, "[asilence]anull[aout]")
		} else {
			filters = append(filters, fmt.Sprintf("%samix=inputs=%d:duration=first:normalize=0[aout]", strings.Join(audioLabels, ""), len(audioLabels)))
		}
	}
	args = append(args, "-filter_complex", strings.Join(filters, ";"), "-map", "[vout]")
	if q.SoundChannel != 0 {
		args = append(args, "-map", "[aout]", "-c:a", "aac", "-ac", "1", "-ar", "16000", "-b:a", "48k")
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-c:v", q.Encoder)
	if q.Encoder == "libx264" {
		args = append(args, "-preset", "fast", "-crf", "18", "-threads", "4")
	} else {
		args = append(args, "-b:v", map[int]string{1920: "8M", 3840: "24M"}[w])
	}
	return append(args, "-pix_fmt", "yuv420p", "-t", fmt.Sprintf("%.3f", dur), "-movflags", "+faststart", "-map_metadata", "-1", "-y", out)
}
