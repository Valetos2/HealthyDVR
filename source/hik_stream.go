package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

// Shared across live slots so /archive-traffic shows stream decoder data too.
var archiveStreamBytes atomic.Uint64

// Continuous archive playback on a live slot, like iVMS: one SDK
// PlayBackByTime session per camera from the requested moment to the end of
// the interval, paced by PlayM4 at the requested rate. Frames and audio use
// the same /frame and /audio endpoints as live view; Stats.ArchiveTime carries
// the recorder wall-clock of the last shown frame (PlayM4_GetSystemTime, or
// start + decoder stamp when the stream has no absolute time).
func (a *app) runHikArchiveStream(ctx context.Context, o Options, u *url.URL, l *logger) {
	ended := false
	defer func() {
		l.close()
		a.update(func(s *Stats) {
			s.Running = false
			s.ArchiveEnded = ended
			if s.Error == "" {
				if ended {
					s.State = "Конец записи"
				} else {
					s.State = "Остановлено"
				}
			}
		})
	}()
	fail := func(msg string) {
		if ctx.Err() == nil {
			l.add("ERROR", "hik.archive.stream", msg)
			a.update(func(s *Stats) { s.Error = msg; s.State = "Ошибка" })
		}
	}
	if runtime.GOOS != "windows" {
		fail("Hikvision SDK доступен в Windows x64")
		return
	}
	from, e := time.Parse(time.RFC3339, o.From)
	to, e2 := time.Parse(time.RFC3339, o.To)
	if e != nil || e2 != nil || !to.After(from) || to.Sub(from) > 25*time.Hour || o.Channel < 1 || o.Channel > 32 || o.EncryptionKey == "" {
		fail("Архив: проверьте канал, ключ Hik-Connect и интервал")
		return
	}
	rate := o.Rate
	if rate <= 0 || rate > 16 {
		rate = 1
	}
	for _, name := range []string{"HCNetSDK.dll", "PlayCtrl.dll", "HCNetSDKCom/HCPlayBack.dll"} {
		if _, e := os.Stat(filepath.Join(a.root, "sdk", name)); e != nil {
			fail("SDK не установлен: откройте Settings → Hikvision SDK")
			return
		}
	}
	exe, e := os.Executable()
	if e != nil {
		fail("Не найден SDK worker")
		return
	}
	cmd := exec.Command(exe, "--hik-sdk-worker")
	cmd.Dir = filepath.Join(a.root, "sdk")
	configureCommand(cmd)
	in, e := cmd.StdinPipe()
	if e != nil {
		fail("SDK stdin unavailable")
		return
	}
	media, releaseMedia, e := hikArchivePipe(cmd)
	if e != nil {
		in.Close()
		fail("SDK archive media pipe unavailable")
		return
	}
	cmd.Stdout = nil
	errout, e := cmd.StderrPipe()
	if e != nil {
		releaseMedia()
		media.Close()
		in.Close()
		fail("SDK stderr unavailable")
		return
	}
	a.update(func(s *Stats) {
		s.State = "Архив SDK: подключение"
		s.Codec = "auto"
		s.ArchiveTime = ""
		s.ArchiveEnded = false
	})
	e = cmd.Start()
	releaseMedia()
	if e != nil {
		media.Close()
		in.Close()
		fail("Не удалось запустить SDK worker")
		return
	}
	l.add("INFO", "hik.archive.stream.start", map[string]any{"channel": o.Channel, "from": o.From, "to": o.To, "rate": rate})
	diagnostic := make(chan string, 1)
	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(errout)
		sc.Buffer(make([]byte, 1024), 8192)
		for sc.Scan() {
			line, tagged := strings.CutPrefix(sc.Text(), "HIKSDK:")
			if !tagged || !hikDiagnostic.MatchString(line) {
				continue
			}
			l.add("INFO", "hik.archive.sdk", line)
			if line == "archive_complete" {
				ended = true
			}
			var w, h int
			if n, _ := fmt.Sscanf(line, "decoded_frame width=%d height=%d", &w, &h); n == 2 {
				a.update(func(s *Stats) { s.SourceWidth = w; s.SourceHeight = h })
			}
			select {
			case <-diagnostic:
			default:
			}
			select {
			case diagnostic <- line:
			default:
			}
		}
		_, _ = io.Copy(io.Discard, errout)
	}()
	width := o.PreviewWidth
	if width < 320 || width > 1280 {
		width = 960
	}
	limit := a.settings == nil || a.settings.get().FPSLimit
	e = json.NewEncoder(in).Encode(hikRequest{Host: u.Hostname(), User: o.User, Password: o.Password, Key: o.EncryptionKey, Channel: o.Channel, Archive: true, Stream: true, Rate: rate, From: o.From, To: o.To, FPSLimit: limit, PreviewWidth: width})
	o.Password = ""
	o.EncryptionKey = ""
	mediaDone := make(chan error, 1)
	go func() {
		var first uint32
		var have bool
		var abs int64
		for {
			kind, stamp, b, er := hikReadPacket(media)
			if er != nil {
				if er == io.EOF {
					er = nil
				}
				mediaDone <- er
				return
			}
			archiveStreamBytes.Add(uint64(len(b)))
			switch kind {
			case 'T':
				abs = int64(binary.LittleEndian.Uint64(b))
			case 'a':
				if rate == 1 {
					a.addAudio(b)
					a.update(func(s *Stats) { s.Audio += int64(len(b)) })
				}
			case 'v':
				w, h := jpegSize(b)
				if w == 0 || h == 0 {
					continue
				}
				if !have {
					first, have = stamp, true
				}
				t := from.Add(time.Duration(int32(stamp-first)) * time.Millisecond)
				if abs > 0 {
					t = time.UnixMilli(abs).UTC()
				}
				abs = 0
				a.setFrame(b, w, h)
				a.update(func(s *Stats) { s.ArchiveTime = t.Format("2006-01-02T15:04:05.000Z") })
			}
		}
	}()
	reason := ""
	if e != nil {
		reason = "SDK worker: передача параметров не удалась"
	}
	started := time.Now()
	last := started
	var prev int64
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var mediaErr error
	mediaClosed := false
	if reason == "" {
	loop:
		for {
			select {
			case <-ctx.Done():
				break loop
			case mediaErr = <-mediaDone:
				mediaClosed = true
				if mediaErr != nil {
					reason = "SDK архив: " + mediaErr.Error()
				}
				break loop
			case <-tick.C:
				now := time.Now()
				a.update(func(s *Stats) {
					s.Elapsed = now.Sub(started).Seconds()
					if s.Frames > prev {
						s.State = fmt.Sprintf("Архив SDK %g×", rate)
						s.FPS = float64(s.Frames - prev)
						prev = s.Frames
						last = now
					} else {
						s.FPS = 0
					}
				})
				if now.Sub(last) > 40*time.Second {
					reason = "SDK архив: нет кадров 40 секунд"
					break loop
				}
			}
		}
	}
	in.Close()
	drained := make(chan struct{})
	go func() {
		if !mediaClosed {
			<-mediaDone
		}
		<-errDone
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-drained
	}
	media.Close()
	waitErr := cmd.Wait()
	code := cmd.ProcessState.ExitCode()
	l.add("INFO", "hik.archive.stream.exit", map[string]any{"exit_code": code, "error": waitErr != nil, "ended": ended})
	if ctx.Err() != nil {
		return
	}
	if reason == "" && code != 0 {
		reason = "SDK архив завершился"
	}
	if reason != "" {
		select {
		case line := <-diagnostic:
			if strings.HasPrefix(line, "archive_no_data") || strings.HasPrefix(line, "archive_no_frames_timeout") {
				reason = "Нет записи после этого момента"
			} else {
				reason = fmt.Sprintf("%s (%s)", reason, line)
			}
		default:
		}
		fail(reason)
	}
}
