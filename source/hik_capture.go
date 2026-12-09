package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Archive workers are deliberately bounded independently of live wall layout.
var hikArchiveSlots = make(chan struct{}, 4)

func (a *app) archiveJob(ctx context.Context) (func(), error) {
	select {
	case hikArchiveSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	dependencyGate.Lock()
	updateMu.Lock()
	blocked := sdkBusy || ffMutating
	updateMu.Unlock()
	if blocked {
		dependencyGate.Unlock()
		<-hikArchiveSlots
		return nil, errors.New("Дождитесь завершения операции Settings")
	}
	end := a.jobStart()
	dependencyGate.Unlock()
	return func() { end(); <-hikArchiveSlots }, nil
}

// Native playback supplies decoded JPEG + PCM-derived mu-law with decoder timestamps.
// This is not a bit-exact export. No credentials in arguments, environment or logs.
func (a *app) hikCapture(parent context.Context, o Options, preview bool, maxSeconds int, sink func(byte, uint32, []byte) error, l *logger) error {
	if runtime.GOOS != "windows" {
		return errors.New("Hikvision SDK: требуется Windows x64")
	}
	u, e := baseURL(o.Address)
	if e != nil {
		return e
	}
	f, e := time.Parse(time.RFC3339, o.From)
	t, e2 := time.Parse(time.RFC3339, o.To)
	if e != nil || e2 != nil || !t.After(f) || t.Sub(f) > time.Duration(maxSeconds)*time.Second || o.Channel < 1 || o.Channel > 32 || o.User == "" || o.Password == "" || o.EncryptionKey == "" || validateEncryptionKey(o.EncryptionKey) != nil {
		return errors.New("Архив: проверьте канал, ключ Hik-Connect и интервал")
	}
	return a.hikCaptureWorker(parent, u, o, preview, sink, l, t.Sub(f))
}
func (a *app) hikCaptureWorker(parent context.Context, u *url.URL, o Options, preview bool, sink func(byte, uint32, []byte) error, l *logger, duration time.Duration) error {
	for _, name := range []string{"HCNetSDK.dll", "PlayCtrl.dll", "HCNetSDKCom/HCPlayBack.dll"} {
		if _, e := os.Stat(filepath.Join(a.root, "sdk", name)); e != nil {
			return errors.New("SDK не установлен: Settings")
		}
	}
	ctx, cancel := context.WithTimeout(parent, 2*duration+45*time.Second)
	defer cancel()
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	cmd := exec.Command(exe, "--hik-sdk-worker")
	cmd.Dir = filepath.Join(a.root, "sdk")
	configureCommand(cmd)
	in, e := cmd.StdinPipe()
	if e != nil {
		return e
	}
	defer in.Close()
	out, releaseMedia, e := hikArchivePipe(cmd)
	if e != nil {
		return fmt.Errorf("SDK archive media pipe: %w", e)
	}
	defer out.Close()
	// Native vendor stdout is deliberately not the media transport.
	cmd.Stdout = nil
	stderr, e := cmd.StderrPipe()
	if e != nil {
		releaseMedia()
		return e
	}
	e = cmd.Start()
	// Parent must close its copy immediately so EOF reflects worker exit.
	releaseMedia()
	if e != nil {
		return errors.New("Не удалось запустить SDK worker")
	}
	l.add("INFO", "hik.archive.ipc", "private inherited media pipe")
	diagnostic := make(chan string, 1)
	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 1024), 8192)
		for sc.Scan() {
			if line, ok := strings.CutPrefix(sc.Text(), "HIKSDK:"); ok && hikDiagnostic.MatchString(line) {
				l.add("INFO", "hik.archive.sdk", line)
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
		_, _ = io.Copy(io.Discard, stderr)
	}()
	finished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			in.Close()
			select {
			case <-finished:
			case <-time.After(4 * time.Second):
				_ = cmd.Process.Kill()
			}
		case <-finished:
		}
	}()
	e = json.NewEncoder(in).Encode(hikRequest{Host: u.Hostname(), User: o.User, Password: o.Password, Key: o.EncryptionKey, Channel: o.Channel, Archive: true, From: o.From, To: o.To, Preview: preview})
	if e != nil {
		cancel()
	}
	// Count bytes from the SDK worker (decoded media, not network bitrate).
	if e == nil {
		for {
			kind, stamp, b, er := hikReadPacket(out)
			if er == io.EOF {
				break
			}
			if er != nil {
				e = er
				l.add("ERROR", "hik.archive.packet", er.Error())
				cancel()
				break
			}
			a.archiveBytes.Add(uint64(len(b)))
			if er = sink(kind, stamp, b); er != nil {
				e = er
				cancel()
				break
			}
		}
	}
	// Drain on cancellation; worker must not block writing to a pipe during shutdown.
	if ctx.Err() != nil {
		in.Close()
		_, _ = io.Copy(io.Discard, out)
	}
	<-errDone
	we := cmd.Wait()
	l.add("INFO", "hik.archive.exit", map[string]any{"exit_code": cmd.ProcessState.ExitCode(), "error": we != nil})
	close(finished)
	in.Close()
	if ctx.Err() != nil && e == nil {
		e = ctx.Err()
	}
	if e != nil {
		return e
	}
	if we != nil {
		select {
		case line := <-diagnostic:
			if strings.HasPrefix(line, "archive_no_data") || strings.HasPrefix(line, "archive_no_frames_timeout") {
				return fmt.Errorf("SDK архив: в запрошенном интервале нет кадров (%s)", line)
			}
			return fmt.Errorf("SDK архив: %s", line)
		default:
			return errors.New("SDK archive worker failed")
		}
	}
	return nil
}

type timedAudio struct {
	stamp uint32
	data  []byte
}

func hikAlignAudio(packets []timedAudio, first uint32, seconds float64) []byte {
	if len(packets) == 0 || seconds <= 0 {
		return nil
	}
	n := int(math.Ceil(seconds * 8000))
	b := make([]byte, n)
	for i := range b {
		b[i] = 255
	}
	has := false
	for _, p := range packets {
		off := int(int32(p.stamp-first)) * 8
		d := p.data
		if off < 0 {
			if -off >= len(d) {
				continue
			}
			d = d[-off:]
			off = 0
		}
		if off < n {
			copy(b[off:], d)
			has = true
		}
	}
	if !has {
		return nil
	}
	return b
}
func (a *app) hikArchiveClip(ctx context.Context, o Options) (out clipResult, err error) {
	finish, e := a.archiveJob(ctx)
	if e != nil {
		return out, e
	}
	defer finish()
	l, e := a.newLogger(fmt.Sprintf("hik-clip-ch%d", o.Channel))
	if e != nil {
		return out, e
	}
	defer l.close()
	out.Folder = l.folder
	var first uint32
	var audio []timedAudio
	total := 0
	audioTotal := 0
	e = a.hikCapture(ctx, o, true, maxClipSeconds, func(kind byte, stamp uint32, b []byte) error {
		if kind == 'T' {
			return nil
		}
		if kind == 'a' {
			audioTotal += len(b)
			if audioTotal > 2<<20 {
				return errors.New("archive audio limit")
			}
			audio = append(audio, timedAudio{stamp, b})
			return nil
		}
		w, h := jpegSize(b)
		if w == 0 || h == 0 {
			return errors.New("invalid SDK JPEG")
		}
		if len(out.Frames) == 0 {
			first = stamp
			out.Picture = pictureInfo{Width: w, Height: h}
		}
		t := float64(int32(stamp-first)) / 1000
		if t < 0 || (len(out.Times) > 0 && t < out.Times[len(out.Times)-1]) {
			return errors.New("nonmonotonic SDK video timestamps")
		}
		total += len(b)
		if total > 64<<20 || len(out.Frames) >= 4096 {
			return errors.New("archive clip exceeds memory limit")
		}
		out.Frames = append(out.Frames, b)
		out.Times = append(out.Times, t)
		return nil
	}, l)
	if e != nil {
		return out, e
	}
	if len(out.Frames) == 0 {
		return out, errors.New("SDK архив: нет декодированных кадров")
	}
	if end := out.Times[len(out.Times)-1]; end > 0 {
		out.FPS = float64(len(out.Frames)-1) / end
	}
	tail := out.Times[len(out.Times)-1] + .1
	if out.FPS > 0 {
		tail = out.Times[len(out.Times)-1] + 1/out.FPS
	}
	f, _ := time.Parse(time.RFC3339, o.From)
	t, _ := time.Parse(time.RFC3339, o.To)
	tail = math.Min(t.Sub(f).Seconds(), tail)
	out.Audio = hikAlignAudio(audio, first, tail)
	out.Warning = "SDK: временная привязка по первому кадру, абсолютное время не проверено"
	out.Events = l.snapshot()
	return out, nil
}
