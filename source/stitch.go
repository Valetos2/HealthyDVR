package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var keyPTS = regexp.MustCompile(`pts_time:([0-9.eE+\-]+).*iskey:1`)

func previousKeyframe(ctx context.Context, ff, path string, at float64) (float64, error) {
	cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "info", "-skip_frame", "nokey", "-i", path, "-map", "0:v:0", "-an", "-vf", "showinfo", "-t", fmt.Sprintf("%.3f", at+1), "-f", "null", "-")
	configureCommand(cmd)
	b, e := cmd.CombinedOutput()
	if e != nil {
		return 0, fmt.Errorf("keyframe scan: %w", e)
	}
	best := -1.0
	for _, m := range keyPTS.FindAllSubmatch(b, -1) {
		v, e := strconv.ParseFloat(string(m[1]), 64)
		if e == nil && v <= at+.000001 && v > best {
			best = v
		}
	}
	if best < 0 {
		return 0, fmt.Errorf("Не найден ключевой кадр перед начальной меткой")
	}
	return best, nil
}

// Read only the small MP4 metadata atom, never the media payload.
func mp4Metadata(path string) (float64, []byte, error) { return readMP4Metadata(path, false) }

// For composition, measure the video track rather than the movie (audio may
// have been padded to the requested duration). The export always maps video first.
func mp4VideoDuration(path string) (float64, error) {
	d, _, e := readMP4Metadata(path, true)
	return d, e
}
func readMP4Metadata(path string, videoOnlyDuration bool) (float64, []byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return 0, nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return 0, nil, e
	}
	var moov []byte
	for pos := int64(0); pos+8 <= st.Size(); {
		var h [16]byte
		if _, e = f.ReadAt(h[:8], pos); e != nil {
			return 0, nil, e
		}
		n := int64(binary.BigEndian.Uint32(h[:4]))
		head := int64(8)
		if n == 1 {
			if _, e = f.ReadAt(h[8:], pos+8); e != nil {
				return 0, nil, e
			}
			n = int64(binary.BigEndian.Uint64(h[8:]))
			head = 16
		}
		if n == 0 {
			n = st.Size() - pos
		}
		if n < head || n > st.Size()-pos {
			return 0, nil, fmt.Errorf("invalid MP4 atom")
		}
		if string(h[4:8]) == "moov" {
			if n > 64<<20 {
				return 0, nil, fmt.Errorf("MP4 metadata too large")
			}
			moov = make([]byte, n-head)
			_, e = f.ReadAt(moov, pos+head)
			if e != nil {
				return 0, nil, e
			}
			break
		}
		pos += n
	}
	atom := func(b []byte, typ string) []byte {
		for len(b) >= 8 {
			n := int(binary.BigEndian.Uint32(b[:4]))
			if n < 8 || n > len(b) {
				return nil
			}
			if string(b[4:8]) == typ {
				return b[8:n]
			}
			b = b[n:]
		}
		return nil
	}
	m := atom(moov, "mvhd")
	if len(m) < 20 {
		return 0, nil, fmt.Errorf("missing MP4 movie header")
	}
	off := 12
	size := 4
	if m[0] == 1 {
		off = 20
		size = 8
	}
	if len(m) < off+4+size {
		return 0, nil, fmt.Errorf("short MP4 movie header")
	}
	scale := binary.BigEndian.Uint32(m[off:])
	var duration uint64
	if size == 8 {
		duration = binary.BigEndian.Uint64(m[off+4:])
	} else {
		duration = uint64(binary.BigEndian.Uint32(m[off+4:]))
	}
	if scale == 0 || duration == 0 {
		return 0, nil, fmt.Errorf("invalid MP4 duration")
	}
	if videoOnlyDuration {
		trak := atom(moov, "trak")
		handler := atom(atom(trak, "mdia"), "hdlr")
		if len(handler) < 12 || string(handler[8:12]) != "vide" {
			return 0, nil, fmt.Errorf("missing first video track")
		}
		tk := atom(trak, "tkhd")
		if len(tk) < 24 {
			return 0, nil, fmt.Errorf("missing video track duration")
		}
		if tk[0] == 1 {
			if len(tk) < 36 {
				return 0, nil, fmt.Errorf("short video track header")
			}
			duration = binary.BigEndian.Uint64(tk[28:36])
		} else {
			duration = uint64(binary.BigEndian.Uint32(tk[20:24]))
		}
		if duration == 0 {
			return 0, nil, fmt.Errorf("empty video track")
		}
		return float64(duration) / float64(scale), nil, nil
	}
	// Intermediate files have exactly one video track. Compare codec configuration and coded dimensions.
	stbl := atom(atom(atom(atom(moov, "trak"), "mdia"), "minf"), "stbl")
	if sync := atom(stbl, "stss"); sync != nil && (len(sync) < 12 || binary.BigEndian.Uint32(sync[4:8]) == 0 || binary.BigEndian.Uint32(sync[8:12]) != 1) {
		return 0, nil, fmt.Errorf("Фрагмент не начинается с ключевого кадра; выберите перекодирование")
	}
	entry := atom(stbl, "stsd")
	if len(entry) < 8+86 {
		return 0, nil, fmt.Errorf("missing video sample entry")
	}
	entry = entry[8:]
	n := int(binary.BigEndian.Uint32(entry[:4]))
	if n < 86 || n > len(entry) {
		return 0, nil, fmt.Errorf("invalid video sample entry")
	}
	kind := string(entry[4:8])
	configType := "avcC"
	if kind == "hvc1" || kind == "hev1" {
		configType = "hvcC"
	}
	conf := atom(entry[86:n], configType)
	if len(conf) == 0 {
		return 0, nil, fmt.Errorf("missing codec configuration")
	}
	sig := append([]byte(kind), entry[32:36]...)
	sig = append(sig, conf...)
	return float64(duration) / float64(scale), sig, nil
}

func concatVideo(ctx context.Context, ff, dir string, paths []string, sound bool, aspect string) (string, error) {
	if len(paths) == 0 {
		return "", fmt.Errorf("Нет фрагментов для склейки")
	}

	list := filepath.Join(dir, "concat.txt")
	var text strings.Builder
	var sig []byte
	audio := filepath.Join(dir, "joined.ulaw")
	var af *os.File
	var e error
	if sound {
		af, e = os.Create(audio)
		if e != nil {
			return "", e
		}
		defer af.Close()
	}
	silence := bytes.Repeat([]byte{255}, 65536)
	total := 0.0
	var sampleCount int64
	hasAudio := false
	for _, p := range paths {
		d, s, e := mp4Metadata(p)
		if e != nil {
			return "", e
		}
		if sig != nil && !bytes.Equal(sig, s) {
			return "", fmt.Errorf("Параметры видеопотока меняются между фрагментами; выберите перекодирование")
		}
		sig = s
		// Paths are generated internally. ffconcat escaping also covers apostrophes in the application folder.
		rel, e := filepath.Rel(dir, p)
		if e != nil {
			return "", e
		}
		fmt.Fprintf(&text, "file '%s'\nduration %.9f\n", strings.ReplaceAll(filepath.ToSlash(rel), "'", "'\\''"), d)
		total += d
		if !sound {
			continue
		}
		end := int64(math.Round(total * 8000))
		n := end - sampleCount
		sampleCount = end
		if f, e := os.Open(p + ".ulaw"); e == nil {
			copied, e := io.CopyN(af, f, n)
			f.Close()
			if e != nil && e != io.EOF {
				return "", e
			}
			if copied > 0 {
				hasAudio = true
			}
			n -= copied
		} else if !os.IsNotExist(e) {
			return "", e
		}
		for n > 0 {
			k := int64(len(silence))
			if k > n {
				k = n
			}
			if _, e = af.Write(silence[:k]); e != nil {
				return "", e
			}
			n -= k
		}
	}
	if af != nil {
		if e = af.Close(); e != nil {
			return "", e
		}
	}
	if e = os.WriteFile(list, []byte(text.String()), 0600); e != nil {
		return "", e
	}
	out := filepath.Join(dir, "joined.mp4")
	args := []string{"-hide_banner", "-v", "warning", "-nostdin", "-f", "concat", "-safe", "0", "-i", list}
	if hasAudio {
		args = append(args, "-f", "mulaw", "-ar", "8000", "-ac", "1", "-i", audio)
	}
	args = append(args, "-map", "0:v:0", "-c:v", "copy")
	if string(sig[:4]) == "hvc1" || string(sig[:4]) == "hev1" {
		args = append(args, "-tag:v", "hvc1")
	}
	if hasAudio {
		args = append(args, "-map", "1:a:0", "-c:a", "aac", "-b:a", "48k", "-ac", "1", "-ar", "16000")
	} else {
		args = append(args, "-an")
	}
	if ratio, ok := aspectRatio(aspect); ok {
		args = append(args, "-aspect", ratio)
	}
	args = append(args, "-video_track_timescale", "90000", "-movie_timescale", "90000", "-movflags", "+faststart", "-map_metadata", "-1", "-y", out)
	exportStage(ctx,"Формирование итогового MP4 и звук")
	if b,e:=exportFF(ctx,ff,"",args,total);e!=nil{
		return "", fmt.Errorf("MP4 concat: %v: %s", e, b)
	} else {
		msg := strings.ToLower(string(b))
		if strings.Contains(msg, "non-monoton") || strings.Contains(msg, "invalid dts") {
			return "", fmt.Errorf("Нарушена последовательность DTS при склейке; попробуйте перекодирование: %s", b)
		}
	}
	return out, nil
}

func (a *app) exportOne(ctx context.Context, q exportRequest) (string, string, error) {
	from, e := time.Parse(time.RFC3339, q.From)
	if e != nil {
		return "", "", e
	}
	to, e := time.Parse(time.RFC3339, q.To)
	if e != nil || !to.After(from) || to.Sub(from) > 24*time.Hour || from.UTC().Format("2006-01-02") != to.Add(-time.Nanosecond).UTC().Format("2006-01-02") {
		return "", "", fmt.Errorf("Выберите интервал в пределах одних суток")
	}
	ff := findFFmpeg(a.root)
	if ff == "" {
		return "", "", fmt.Errorf("FFmpeg не найден")
	}
	q.Sub = false
	exportStage(ctx,"Поиск записей")
	v, e := a.archiveQuery(ctx, ArchiveOptions{Options: q.Options, Day: from.UTC().Format("2006-01-02")}, "records")
	if e != nil {
		return "", "", e
	}
	spans, ok := v.([]RecordSpan)
	if !ok {
		return "", "", fmt.Errorf("invalid archive index")
	}
	periods := mergePeriods(spans, from, to)
	if len(periods) == 0 {
		return "", "", fmt.Errorf("Нет записей в выбранном интервале")
	}
	dir := filepath.Join(a.root, "exports")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", "", e
	}
	tmp, e := os.MkdirTemp(dir, ".stitch-")
	if e != nil {
		return "", "", e
	}
	defer os.RemoveAll(tmp)
	var paths []string
	var warns []string
	for i, p := range periods {
		exportPart(ctx,i+1,len(periods),q.Channel)
		r := q
		r.outputDir = tmp
		r.videoOnly = true
		r.From = p.a.Format(time.RFC3339)
		r.To = p.b.Format(time.RFC3339)
		if i == 0 && p.a.Equal(from) && q.Mode == "copy" {
			for _, s := range spans {
				sa, ee := time.Parse(time.RFC3339, s.Start)
				sb, ee2 := time.Parse(time.RFC3339, s.End)
				if ee == nil && ee2 == nil && sa.Before(from) && sb.After(from) {
					pre := from.Add(-15 * time.Second)
					if pre.Before(sa) {
						pre = sa
					}
					r.From = pre.Format(time.RFC3339)
					r.trimBefore = from.Sub(pre).Seconds()
					break
				}
			}
		}
		f, w, e := a.exportSegment(ctx, r)
		if e != nil {
			return "", "", fmt.Errorf("Фрагмент %d/%d: %w", i+1, len(periods), e)
		}
		if w != "" {
			warns = append(warns, fmt.Sprintf("Фрагмент %d: %s", i+1, w))
		}
		paths = append(paths, f)
	}
	exportPart(ctx,0,0,q.Channel)
	if q.Mode == "h264" {
		exportStage(ctx,"Согласование параметров H.264")
		var changed bool
		paths, changed, e = normalizeH264(ctx, ff, tmp, paths)
		if e != nil {
			return "", "", e
		}
		if changed {
			warns = append(warns, "Различающиеся параметры видео приведены к единому H.264 (25 FPS) для совместимости.")
		}
	}
	exportStage(ctx,"Склейка и подготовка звука")
	out, e := concatVideo(ctx, ff, tmp, paths, q.Sound, q.AspectMode)
	if e != nil {
		return "", "", e
	}
	exportStage(ctx,"Проверка MP4 и сохранение")
	if e=exportValidate(out);e!=nil{return "","",e}
	dest := filepath.Join(dir, fmt.Sprintf("ch%03d_%s_%s.mp4", q.Channel, from.Format("20060102-150405"), time.Now().Format("150405.000")))
	if e = os.Rename(out, dest); e != nil {
		return "", "", e
	}
	return dest, fmt.Sprintf("Склеено фрагментов: %d. %s", len(paths), strings.Join(warns, "\n")), nil
}

// Remove only gaps in the union of all selected cameras; map every part to the same compressed time axis.
func compactParts(parts []mosaicPart) ([]mosaicPart, float64) {
	type interval struct{ a, b float64 }
	var spans []interval
	for _, p := range parts {
		spans = append(spans, interval{p.Start, p.Start + p.Duration})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].a < spans[j].a })
	var union []interval
	for _, s := range spans {
		if len(union) > 0 && s.a <= union[len(union)-1].b {
			if s.b > union[len(union)-1].b {
				union[len(union)-1].b = s.b
			}
		} else {
			union = append(union, s)
		}
	}
	out := append([]mosaicPart(nil), parts...)
	total := 0.0
	for _, s := range union {
		for i, p := range parts {
			if p.Start >= s.a && p.Start < s.b {
				out[i].Start = total + p.Start - s.a
			}
		}
		total += s.b - s.a
	}
	return out, total
}

// Compatibility mode normalizes only when independently encoded parts differ.
// Lossless mode never enters this function and never silently re-encodes.
func normalizeH264(ctx context.Context, ff, dir string, paths []string) ([]string, bool, error) {
	var first []byte
	different := false
	for _, p := range paths {
		_, s, e := mp4Metadata(p)
		if e != nil {
			return nil, false, e
		}
		if first == nil {
			first = s
		} else if !bytes.Equal(first, s) {
			different = true
		}
	}
	if !different {
		return paths, false, nil
	}
	w := int(binary.BigEndian.Uint16(first[4:6])) / 2 * 2
	h := int(binary.BigEndian.Uint16(first[6:8])) / 2 * 2
	if w < 2 || h < 2 {
		return nil, false, fmt.Errorf("invalid resolution")
	}
	out := make([]string, 0, len(paths))
	for i, p := range paths {
		exportPart(ctx,i+1,len(paths),0)
		exportStage(ctx,"Согласование параметров H.264")
		dst := filepath.Join(dir, fmt.Sprintf("compatible-%06d.mp4", i))
		filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=25", w, h, w, h)
		cmd := exec.CommandContext(ctx, ff, "-v", "error", "-i", p, "-map", "0:v:0", "-an", "-vf", filter, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "fast", "-crf", "18", "-video_track_timescale", "90000", "-movie_timescale", "90000", "-y", dst)
		configureCommand(cmd)
		if b, e := cmd.CombinedOutput(); e != nil {
			return nil, false, fmt.Errorf("normalize H264: %v: %s", e, b)
		}
		if _, e := os.Stat(p + ".ulaw"); e == nil {
			if e = os.Rename(p+".ulaw", dst+".ulaw"); e != nil {
				return nil, false, e
			}
		}
		out = append(out, dst)
	}
	return out, true, nil
}
