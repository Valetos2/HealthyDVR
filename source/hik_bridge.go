package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var hikKeyPattern = regexp.MustCompile(`^[A-Za-z0-9]{6,12}$`)

func validateEncryptionKey(k string) error {
	if k != "" && !hikKeyPattern.MatchString(k) {
		return errors.New("Hik-Connect: ключ должен содержать 6–12 латинских букв или цифр")
	}
	return nil
}

type hikRequest struct {
	Host, User, Password, Key string
	Channel                   int
	Sub                       bool
	FPSLimit                  bool
	Archive                   bool
	From, To                  string
	Preview                   bool
	PreviewWidth              int
	// Stream: continuous archive playback (like iVMS), paced by PlayM4 at Rate.
	Stream bool
	Rate   float64
}

// SDK callback returns tightly packed YV12 (Y, V, U), not I420.
func hikYV12(b []byte, w, h int) (*image.YCbCr, error) {
	if w < 2 || h < 2 || w > 8192 || h > 8192 || w%2 != 0 || h%2 != 0 {
		return nil, errors.New("unsupported frame dimensions")
	}
	n := w * h
	c := n / 4
	if len(b) != n+2*c {
		return nil, errors.New("unexpected YV12 size")
	}
	return &image.YCbCr{Y: b[:n], Cr: b[n : n+c], Cb: b[n+c:], YStride: w, CStride: w / 2, SubsampleRatio: image.YCbCrSubsampleRatio420, Rect: image.Rect(0, 0, w, h)}, nil
}

// Worker stderr contains only fixed operation names and numeric SDK error codes.
var hikDiagnostic = regexp.MustCompile(`^[A-Za-z0-9_.= -]{1,180}$`)

func (a *app) runHikSDK(ctx context.Context, o Options, u *url.URL, l *logger) {
	defer func() {
		l.close()
		a.update(func(s *Stats) {
			s.Running = false
			if s.Error == "" {
				s.State = "Остановлено"
			}
		})
	}()
	fail := func(msg string) {
		if ctx.Err() == nil {
			l.add("ERROR", "hik.stream", msg)
			a.update(func(s *Stats) { s.Error = msg; s.State = "Ошибка" })
		}
	}
	if runtime.GOOS != "windows" {
		fail("Hikvision SDK доступен в Windows x64")
		return
	}
	for _, name := range []string{"HCNetSDK.dll", "PlayCtrl.dll", "HCNetSDKCom/HCPreview.dll"} {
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
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		fail("SDK stdout unavailable")
		return
	}
	errout, e := cmd.StderrPipe()
	if e != nil {
		in.Close()
		fail("SDK stderr unavailable")
		return
	}
	a.update(func(s *Stats) { s.State = "Hikvision SDK: подключение"; s.Codec = "auto" })
	if cmd.Start() != nil {
		in.Close()
		fail("Не удалось запустить SDK worker")
		return
	}
	l.add("INFO", "hik.start", map[string]any{"channel": o.Channel, "sub": o.Sub, "port": 8000, "key_present": true})
	framesDone := make(chan struct{})
	go func() { defer close(framesDone); jpegFrames(out, a, l) }()
	errDone := make(chan struct{})
	diagnostic := make(chan string, 1)
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(errout)
		sc.Buffer(make([]byte, 1024), 8192)
		for sc.Scan() {
			if raw, ok := strings.CutPrefix(sc.Text(), "HIKAUDIO:"); ok {
				if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) <= 4096 {
					a.addAudio(b)
					a.update(func(s *Stats) { s.Audio += int64(len(b)) })
				}
				continue
			}
			line, tagged := strings.CutPrefix(sc.Text(), "HIKSDK:")
			if tagged && hikDiagnostic.MatchString(line) {
				l.add("INFO", "hik.sdk", line)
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
		}
		_, _ = io.Copy(io.Discard, errout)
	}()
	// Keep stdin open as the worker's lifetime signal. Secrets are sent over an anonymous pipe, never in process args.
	limit := a.settings == nil || a.settings.get().FPSLimit
	e = json.NewEncoder(in).Encode(hikRequest{Host: u.Hostname(), User: o.User, Password: o.Password, Key: o.EncryptionKey, Channel: o.Channel, Sub: o.Sub, FPSLimit: limit, PreviewWidth: o.PreviewWidth})
	o.Password = ""
	o.EncryptionKey = ""
	reason := ""
	if e != nil {
		reason = "SDK worker: передача параметров не удалась"
	}
	started := time.Now()
	last := started
	var prev int64
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	if reason == "" {
	loop:
		for {
			select {
			case <-ctx.Done():
				break loop
			case <-framesDone:
				reason = "SDK worker завершился"
				break loop
			case <-tick.C:
				now := time.Now()
				a.update(func(s *Stats) {
					s.Elapsed = now.Sub(started).Seconds()
					if s.Frames > prev {
						s.State = "Приём Hikvision SDK"
						s.FPS = float64(s.Frames - prev)
						prev = s.Frames
						last = now
						if s.SourceWidth == 0 {
							s.SourceWidth = s.Width
							s.SourceHeight = s.Height
						}
						s.SARNum = 0
						s.SARDen = 0
					} else {
						s.FPS = 0
					}
				})
				if now.Sub(last) > 30*time.Second {
					reason = "SDK: нет кадров 30 секунд"
					break loop
				}
			}
		}
	}
	in.Close()
	// EOF triggers native stop/logout. Bound the cleanup in case a vendor DLL hangs.
	drained := make(chan struct{})
	go func() { <-framesDone; <-errDone; close(drained) }()
	select {
	case <-drained:
	case <-time.After(4 * time.Second):
		_ = cmd.Process.Kill()
		<-drained
	}
	waitErr := cmd.Wait()
	code := cmd.ProcessState.ExitCode()
	l.add("INFO", "hik.exit", map[string]any{"exit_code": code, "error": waitErr != nil})
	if reason != "" {
		select {
		case line := <-diagnostic:
			reason = fmt.Sprintf("%s (%s)", reason, line)
		default:
		}
		fail(reason)
	}
}
