package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const ffURL = "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip"

type updateState struct {
	Running   bool    `json:"running"`
	Stage     string  `json:"stage"`
	Error     string  `json:"error,omitempty"`
	Bytes     int64   `json:"bytes"`
	Total     int64   `json:"total"`
	Installed string  `json:"installed"`
	Latest    string  `json:"latest"`
	Speed     float64 `json:"speed"`
	ETA       float64 `json:"eta"`
}

var updateMu sync.Mutex
var updateStatus updateState

func ffVersion(ctx context.Context, p string) string {
	if p == "" {
		return ""
	}
	c := exec.CommandContext(ctx, p, "-version")
	configureCommand(c)
	b, e := c.Output()
	if e != nil {
		return ""
	}
	return strings.SplitN(string(b), "\n", 2)[0]
}
func ffGet(ctx context.Context, url string) (*http.Response, error) {
	q, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return nil, e
	}
	c := http.Client{Timeout: 20 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 8 {
			return fmt.Errorf("invalid redirect")
		}
		return nil
	}}
	r, e := c.Do(q)
	if e != nil {
		return nil, e
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		return nil, fmt.Errorf("HTTP %d", r.StatusCode)
	}
	return r, nil
}
func ffText(ctx context.Context, u string) (string, error) {
	r, e := ffGet(ctx, u)
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, 4096))
	return strings.TrimSpace(string(b)), e
}
func (a *app) serveFFmpeg(w http.ResponseWriter, r *http.Request) {
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	if runtime.GOOS=="darwin"{
		// Never download a Windows FFmpeg build on macOS.
		if r.Method!=http.MethodGet{reply(map[string]string{"error":"macOS: установите или обновите FFmpeg через Homebrew (brew install ffmpeg / brew upgrade ffmpeg)"});return}
		ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
		reply(updateState{Installed:ffVersion(ctx,findFFmpeg(a.root)),Stage:"macOS: FFmpeg устанавливается отдельно через Homebrew"});return
	}
	updateMu.Lock()
	if r.Method == "GET" {
		s := updateStatus
		updateMu.Unlock()
		if !s.Running {
			ctx, c := context.WithTimeout(r.Context(), 5*time.Second)
			s.Installed = ffVersion(ctx, findFFmpeg(a.root))
			c()
		}
		reply(s)
		return
	}
	if r.Method != "POST" {
		updateMu.Unlock()
		http.Error(w, "Method", 405)
		return
	}
	var q struct{ Action string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q) != nil {
		updateMu.Unlock()
		http.Error(w, "Bad request", 400)
		return
	}
	if updateStatus.Running {
		updateMu.Unlock()
		reply(map[string]string{"error": "FFmpeg: операция уже выполняется"})
		return
	}
	if q.Action != "check" && q.Action != "install" && q.Action != "rollback" {
		updateMu.Unlock()
		http.Error(w, "Bad action", 400)
		return
	}
	if q.Action != "check" && (a.activeStreams() || a.jobCount() > 0) {
		updateMu.Unlock()
		reply(map[string]string{"error": "Остановите все камеры перед обновлением"})
		return
	}
	updateStatus = updateState{Running: true, Stage: "Проверка"}
	done := a.jobStart()
	updateMu.Unlock()
	go func() {
		defer done()
		base := context.Background()
		if a.life != nil {
			base = a.life.ctx
		}
		ctx, c := context.WithTimeout(base, 20*time.Minute)
		defer c()
		e := a.updateFF(ctx, q.Action)
		updateMu.Lock()
		updateStatus.Running = false
		if e != nil {
			updateStatus.Error = e.Error()
			updateStatus.Stage = "Ошибка"
		} else {
			updateStatus.Stage = "Готово"
		}
		updateMu.Unlock()
	}()
	reply(map[string]bool{"ok": true})
}
func (a *app) updateFF(ctx context.Context, action string) error {
	target := filepath.Join(a.root, "ffmpeg.exe")
	backup := strings.TrimSuffix(target, ".exe") + ".previous.exe"
	if action == "rollback" {
		if ffVersion(ctx, backup) == "" {
			return fmt.Errorf("Нет рабочей предыдущей версии")
		}
		return replaceFF(target, backup, true)
	}
	v, e := ffText(ctx, ffURL+".ver")
	if e != nil {
		return e
	}
	updateMu.Lock()
	updateStatus.Latest = v
	updateMu.Unlock()
	if action == "check" {
		return nil
	}
	hash, e := ffText(ctx, ffURL+".sha256")
	if e != nil {
		return e
	}
	fields := strings.Fields(hash)
	if len(fields) == 0 {
		return fmt.Errorf("empty checksum")
	}
	expected, e := hex.DecodeString(fields[0])
	if e != nil || len(expected) != 32 {
		return fmt.Errorf("invalid SHA-256")
	}
	dir, e := os.MkdirTemp(a.root, "ffmpeg-update-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	zf, e := os.Create(filepath.Join(dir, "download.zip"))
	if e != nil {
		return e
	}
	defer zf.Close()
	r, e := ffGet(ctx, ffURL)
	if e != nil {
		return e
	}
	defer r.Body.Close()
	updateMu.Lock()
	updateStatus.Stage = "Загрузка"
	updateStatus.Total = r.ContentLength
	updateMu.Unlock()
	h := sha256.New()
	buf := make([]byte, 128<<10)
	var total int64
	started := time.Now()
	for {
		n, er := r.Body.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > 512<<20 {
				return fmt.Errorf("archive too large")
			}
			if _, e = io.MultiWriter(zf, h).Write(buf[:n]); e != nil {
				return e
			}
			updateMu.Lock()
			updateStatus.Bytes = total
			updateStatus.Speed = float64(total) / time.Since(started).Seconds()
			if updateStatus.Total > total && updateStatus.Speed > 0 {
				updateStatus.ETA = float64(updateStatus.Total-total) / updateStatus.Speed
			}
			updateMu.Unlock()
		}
		if er == io.EOF {
			break
		}
		if er != nil {
			return er
		}
	}
	zf.Close()
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), hex.EncodeToString(expected)) {
		return fmt.Errorf("SHA-256 mismatch")
	}
	updateMu.Lock()
	updateStatus.Stage = "Распаковка и проверка"
	updateMu.Unlock()
	z, e := zip.OpenReader(zf.Name())
	if e != nil {
		return e
	}
	defer z.Close()
	newExe := filepath.Join(dir, "ffmpeg.exe")
	found := false
	for _, f := range z.File {
		if path.Base(f.Name) != "ffmpeg.exe" {
			continue
		}
		if found || f.UncompressedSize64 > 512<<20 {
			return fmt.Errorf("unexpected ZIP contents")
		}
		found = true
		in, e := f.Open()
		if e != nil {
			return e
		}
		out, e := os.OpenFile(newExe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			in.Close()
			return e
		}
		_, e = io.Copy(out, io.LimitReader(in, 513<<20))
		ce := out.Close()
		in.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	if !found || ffVersion(ctx, newExe) == "" {
		return fmt.Errorf("FFmpeg test failed")
	}
	c := exec.CommandContext(ctx, newExe, "-hide_banner", "-decoders")
	configureCommand(c)
	b, e := c.Output()
	if e != nil || !strings.Contains(string(b), "hevc") || !strings.Contains(string(b), "h264") {
		return fmt.Errorf("required decoders missing")
	}
	if a.activeStreams() {
		return fmt.Errorf("Камеры запущены; остановите их и повторите обновление")
	}
	return replaceFF(target, newExe, false)
}
func replaceFF(target, src string, rollback bool) error {
	backup := strings.TrimSuffix(target, ".exe") + ".previous.exe"
	tmp := target + ".swap"
	if _, e := os.Stat(tmp); e == nil {
		return fmt.Errorf("temporary swap already exists")
	}
	had := false
	if _, e := os.Stat(target); e == nil {
		if e = os.Rename(target, tmp); e != nil {
			return e
		}
		had = true
	}
	if e := os.Rename(src, target); e != nil {
		if had {
			_ = os.Rename(tmp, target)
		}
		return e
	}
	if had {
		if !rollback {
			_ = os.Remove(backup)
		}
		if e := os.Rename(tmp, backup); e != nil {
			return fmt.Errorf("Installed, backup kept as .swap: %w", e)
		}
	}
	return nil
}
