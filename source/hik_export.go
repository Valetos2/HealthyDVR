package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const hikExportMaxSeconds = 120

// Export the actually decoded archive. VFR uses native relative timestamps;
// it is not bit-exact and must not be presented as forensic source evidence.
func (a *app) hikExport(ctx context.Context, q exportRequest) (string, string, error) {
	ff := findFFmpeg(a.root)
	if ff == "" {
		return "", "", errors.New("Для MP4 установите FFmpeg в Settings")
	}
	from, e := time.Parse(time.RFC3339, q.From)
	to, e2 := time.Parse(time.RFC3339, q.To)
	if e != nil || e2 != nil || to.Sub(from) < time.Second || to.Sub(from) > hikExportMaxSeconds*time.Second {
		return "", "", errors.New("SDK MP4: интервал 1–120 секунд")
	}
	if q.Mode != "h264" {
		return "", "", errors.New("SDK MP4: поддерживается только перекодирование H.264")
	}
	finish, e := a.archiveJob(ctx)
	if e != nil {
		return "", "", e
	}
	defer finish()
	l, e := a.newLogger(fmt.Sprintf("hik-export-ch%d", q.Channel))
	if e != nil {
		return "", "", e
	}
	defer l.close()
	root := filepath.Join(a.root, "exports")
	if e = os.MkdirAll(root, 0700); e != nil {
		return "", "", e
	}
	tmp, e := os.MkdirTemp(root, ".sdk-export-")
	if e != nil {
		return "", "", e
	}
	defer os.RemoveAll(tmp)
	var stamps []float64
	var first uint32
	var audio []timedAudio
	var total int64
	var atotal int
	e = a.hikCapture(ctx, q.Options, false, hikExportMaxSeconds, func(kind byte, stamp uint32, b []byte) error {
		if kind == 'T' {
			return nil
		}
		if kind == 'a' {
			if q.Sound {
				atotal += len(b)
				if atotal > 4<<20 {
					return errors.New("export audio limit")
				}
				audio = append(audio, timedAudio{stamp, b})
			}
			return nil
		}
		w, h := jpegSize(b)
		if w == 0 || h == 0 {
			return errors.New("invalid SDK JPEG")
		}
		if len(stamps) == 0 {
			first = stamp
		}
		t := float64(int32(stamp-first)) / 1000
		if t < 0 || (len(stamps) > 0 && t < stamps[len(stamps)-1]) {
			return errors.New("nonmonotonic SDK export timestamps")
		}
		if len(stamps) > 0 && t == stamps[len(stamps)-1] {
			return nil
		}
		if t >= to.Sub(from).Seconds() {
			return nil
		}
		total += int64(len(b))
		if total > 2<<30 || len(stamps) >= 12000 {
			return errors.New("export disk or frame limit")
		}
		if e := os.WriteFile(filepath.Join(tmp, fmt.Sprintf("f%06d.jpg", len(stamps))), b, 0600); e != nil {
			return e
		}
		stamps = append(stamps, t)
		return nil
	}, l)
	if e != nil {
		return "", "", e
	}
	if len(stamps) < 2 {
		return "", "", errors.New("SDK export: недостаточно кадров")
	}
	avg := (stamps[len(stamps)-1] - stamps[0]) / float64(len(stamps)-1)
	tail := math.Min(to.Sub(from).Seconds(), stamps[len(stamps)-1]+avg)
	if tail <= 0 {
		return "", "", errors.New("SDK export: нет длительности")
	}
	audioBytes := hikAlignAudio(audio, first, tail)
	if e = hikMuxArchive(ctx, ff, tmp, stamps, tail, audioBytes); e != nil {
		return "", "", e
	}
	p := filepath.Join(root, fmt.Sprintf("NVR-CH%02d-%s-%d.mp4", q.Channel, from.UTC().Format("20060102-150405Z"), time.Now().UnixNano()))
	if e = os.Rename(filepath.Join(tmp, "output.mp4"), p); e != nil {
		return "", "", e
	}
	warning := fmt.Sprintf("Перекодировано; %.2f с, время относительно первого кадра (абсолютное время не подтверждено)", tail)
	if q.Sound && len(audioBytes) == 0 {
		warning += "; аудиокадры не получены"
	}
	if tail < to.Sub(from).Seconds()-.5 {
		warning += "; получен неполный интервал"
	}
	l.add("INFO", "hik.export.complete", map[string]any{"frames": len(stamps), "duration": tail, "audio_bytes": len(audioBytes)})
	return p, warning, nil
}

func hikMuxArchive(ctx context.Context, ff, tmp string, stamps []float64, tail float64, audioBytes []byte) error {
	var list strings.Builder
	list.WriteString("ffconcat version 1.0\n")
	for i, t := range stamps {
		end := tail
		if i+1 < len(stamps) {
			end = stamps[i+1]
		}
		fmt.Fprintf(&list, "file f%06d.jpg\noption framerate 1000\nduration %.6f\n", i, math.Max(.001, end-t))
	}
	fmt.Fprintf(&list, "file f%06d.jpg\noption framerate 1000\n", len(stamps)-1)
	if e := os.WriteFile(filepath.Join(tmp, "frames.ffconcat"), []byte(list.String()), 0600); e != nil {
		return e
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "concat", "-safe", "0", "-i", "frames.ffconcat"}
	if len(audioBytes) > 0 {
		if e := os.WriteFile(filepath.Join(tmp, "audio.ulaw"), audioBytes, 0600); e != nil {
			return e
		}
		args = append(args, "-f", "mulaw", "-ar", "8000", "-ac", "1", "-i", "audio.ulaw")
	}
	args = append(args, "-map", "0:v:0", "-c:v", "libx264", "-preset", "veryfast", "-threads", "2", "-crf", "20", "-pix_fmt", "yuv420p", "-fps_mode", "vfr")
	if len(audioBytes) > 0 {
		args = append(args, "-map", "1:a:0", "-c:a", "aac", "-b:a", "64k")
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-t", fmt.Sprintf("%.3f", tail), "-movflags", "+faststart", "output.mp4")
	cmd := exec.CommandContext(ctx, ff, args...)
	cmd.Dir = tmp
	configureCommand(cmd)
	if e := cmd.Run(); e != nil {
		return errors.New("FFmpeg: не удалось сформировать MP4")
	}
	return nil
}
