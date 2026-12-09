package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const hikSDKVersion = "6.1.11.40 build 20260922 Win64"
const hikSDKArchive = "EN-HCNetSDKV6.1.11.40_build20260922_win64.zip"
const hikSDKHash = "a2d450b0bcdc24fbeeb5a9ec59d383e8ccd46eceda1fec85c1b07b7e9b26cd4a"

//go:embed hik_manifest.json
var hikManifestJSON []byte
var hikManifest = func() map[string]string {
	var m map[string]string
	if json.Unmarshal(hikManifestJSON, &m) != nil || len(m) != 35 {
		panic("bad SDK manifest")
	}
	return m
}()

// Serialize dependency replacement with stream startup. No mutations while a stream is active.
var dependencyGate sync.Mutex
var sdkBusy bool

type sdkStatus struct {
	Version      string `json:"version"`
	Installed    bool   `json:"installed"`
	Loadable     bool   `json:"loadable"`
	Verified     int    `json:"verified"`
	Total        int    `json:"total"`
	Running      bool   `json:"running"`
	LocalArchive bool   `json:"localArchive"`
	Message      string `json:"message"`
}

func fileSHA(p string) (string, error) {
	f, e := os.Open(p)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func inspectSDK(dir string, manifest map[string]string) sdkStatus {
	s := sdkStatus{Version: hikSDKVersion, Total: len(manifest)}
	for name, want := range manifest {
		got, e := fileSHA(filepath.Join(dir, filepath.FromSlash(name)))
		if e == nil && got == want {
			s.Verified++
		}
	}
	s.Installed = s.Verified == s.Total
	if s.Installed {
		s.Message = "Файлы SDK проверены (SHA-256)"
	} else if s.Verified == 0 {
		s.Message = "SDK не установлен или версия не совпадает"
	} else {
		s.Message = "SDK неполный или изменён; требуется восстановление"
	}
	return s
}
func sdkInstallZip(ctx context.Context, root, archive, expected string, manifest map[string]string, prefix string) error {
	got, e := fileSHA(archive)
	if e != nil {
		return e
	}
	if got != expected {
		return fmt.Errorf("SHA-256 архива SDK не совпадает с проверенной версией")
	}
	z, e := zip.OpenReader(archive)
	if e != nil {
		return e
	}
	defer z.Close()
	stage, e := os.MkdirTemp(root, "sdk.pending-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	seen := map[string]bool{}
	for _, f := range z.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !strings.HasPrefix(f.Name, prefix) {
			continue
		}
		name := strings.TrimPrefix(f.Name, prefix)
		want, ok := manifest[name]
		if !ok {
			continue
		}
		if seen[name] || f.UncompressedSize64 > 64<<20 {
			return fmt.Errorf("unexpected SDK ZIP contents")
		}
		seen[name] = true
		dst := filepath.Join(stage, filepath.FromSlash(name))
		if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			return e
		}
		in, e := f.Open()
		if e != nil {
			return e
		}
		out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			in.Close()
			return e
		}
		h := sha256.New()
		_, e = io.Copy(io.MultiWriter(out, h), io.LimitReader(in, 64<<20+1))
		ce := out.Close()
		in.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		if hex.EncodeToString(h.Sum(nil)) != want {
			return fmt.Errorf("SDK file checksum mismatch: %s", name)
		}
	}
	if len(seen) != len(manifest) {
		return fmt.Errorf("SDK archive incomplete")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	target := filepath.Join(root, "sdk")
	if inspectSDK(target, manifest).Installed {
		return nil
	}
	// Preserve any existing installation. A unique backup never overwrites an earlier backup.
	var backup string
	if _, e = os.Stat(target); e == nil {
		backup = filepath.Join(root, "sdk.previous-"+time.Now().Format("20060102-150405.000000"))
		if e = os.Rename(target, backup); e != nil {
			return e
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if e = os.Rename(stage, target); e != nil {
		if backup != "" {
			if re := os.Rename(backup, target); re != nil {
				return fmt.Errorf("SDK install failed; previous SDK preserved at %s: %v", filepath.Base(backup), re)
			}
		}
		return e
	}
	return nil
}
func (a *app) serveSDK(w http.ResponseWriter, r *http.Request) {
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	if r.Method == "GET" {
		dependencyGate.Lock()
		defer dependencyGate.Unlock()
		if sdkBusy {
			reply(sdkStatus{Version: hikSDKVersion, Total: len(hikManifest), Running: true, Message: "Установка SDK…"})
			return
		}
		s := inspectSDK(filepath.Join(a.root, "sdk"), hikManifest)
		if s.Installed {
			if runtime.GOOS != "windows" {
				s.Message = "DLL проверены; загрузка доступна только на Windows"
			} else {
				ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
				defer cancel()
				if exe, e := os.Executable(); e == nil {
					cmd := exec.CommandContext(ctx, exe, "--hik-sdk-check")
					cmd.Dir = filepath.Join(a.root, "sdk")
					configureCommand(cmd)
					s.Loadable = cmd.Run() == nil
				}
				if s.Loadable {
					s.Message = "SDK готов; DLL и функции проверены"
				} else {
					s.Message = "DLL проверены, но загрузка SDK не удалась"
				}
			}
		}
		_, e := os.Stat(filepath.Join(a.root, hikSDKArchive))
		s.LocalArchive = e == nil
		reply(s)
		return
	}
	if r.Method != "POST" {
		http.Error(w, "Method", 405)
		return
	}
	action := r.URL.Query().Get("action")
	if action != "import" && action != "local" {
		http.Error(w, "Bad action", 400)
		return
	}
	dependencyGate.Lock()
	if sdkBusy || a.activeStreams() || a.jobCount() > 0 {
		dependencyGate.Unlock()
		reply(map[string]string{"error": "Остановите камеры и дождитесь завершения операций"})
		return
	}
	sdkBusy = true
	done := a.jobStart()
	dependencyGate.Unlock()
	defer func() { dependencyGate.Lock(); sdkBusy = false; done(); dependencyGate.Unlock() }()
	archive := filepath.Join(a.root, hikSDKArchive)
	if action == "import" {
		f, e := os.CreateTemp(a.root, "sdk-upload-*.zip")
		if e != nil {
			reply(map[string]string{"error": e.Error()})
			return
		}
		archive = f.Name()
		defer os.Remove(archive)
		_, e = io.Copy(f, http.MaxBytesReader(w, r.Body, 512<<20))
		ce := f.Close()
		if e != nil || ce != nil {
			reply(map[string]string{"error": "Не удалось принять ZIP SDK (макс. 512 МБ)"})
			return
		}
	}
	if e := sdkInstallZip(r.Context(), a.root, archive, hikSDKHash, hikManifest, strings.TrimSuffix(hikSDKArchive, ".zip")+"/lib/"); e != nil {
		reply(map[string]string{"error": e.Error()})
		return
	}
	reply(map[string]bool{"ok": true})
}
