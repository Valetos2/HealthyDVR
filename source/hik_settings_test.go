package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sdkFixture(t *testing.T, root string) (string, string, map[string]string) {
	t.Helper()
	p := filepath.Join(root, "fixture.zip")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	m := map[string]string{}
	for k, v := range map[string]string{"HCNetSDK.dll": "library", "HCNetSDKCom/HCPreview.dll": "preview"} {
		w, e := z.Create("vendor/lib/" + k)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(v)); e != nil {
			t.Fatal(e)
		}
		m[k] = fmt.Sprintf("%x", sha256.Sum256([]byte(v)))
	}
	w, _ := z.Create("vendor/lib/../../bad.exe")
	w.Write([]byte("ignore"))
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	f.Close()
	h, e := fileSHA(p)
	if e != nil {
		t.Fatal(e)
	}
	return p, h, m
}
func TestSDKInstallAndRepair(t *testing.T) {
	root := t.TempDir()
	p, h, m := sdkFixture(t, root)
	install := func(hash string) error { return sdkInstallZip(context.Background(), root, p, hash, m, "vendor/lib/") }
	if inspectSDK(filepath.Join(root, "sdk"), m).Installed {
		t.Fatal("false ready")
	}
	if e := install("wrong"); e == nil {
		t.Fatal("accepted wrong hash")
	}
	if e := install(h); e != nil {
		t.Fatal(e)
	}
	if !inspectSDK(filepath.Join(root, "sdk"), m).Installed {
		t.Fatal("not installed")
	}
	if e := install(h); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "sdk", "HCNetSDK.dll"), []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := install(h); e != nil {
		t.Fatal(e)
	}
	b, _ := filepath.Glob(filepath.Join(root, "sdk.previous-*", "HCNetSDK.dll"))
	if len(b) != 1 {
		t.Fatalf("backup %v", b)
	}
	data, _ := os.ReadFile(b[0])
	if string(data) != "old" {
		t.Fatal("backup not preserved")
	}
	if _, e := os.Stat(filepath.Join(root, "bad.exe")); !os.IsNotExist(e) {
		t.Fatal("unexpected file")
	}
	if !inspectSDK(filepath.Join(root, "sdk"), m).Installed {
		t.Fatal("repair failed")
	}
}
func TestSDKRouteAuthAndActiveStream(t *testing.T) {
	a := &app{root: t.TempDir(), token: "test", slots: map[int]*app{1: {s: Stats{Running: true}}}}
	r := httptest.NewRequest(http.MethodGet, "/sdk", nil)
	w := httptest.NewRecorder()
	a.serve(w, r)
	if w.Code != 403 {
		t.Fatalf("auth %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/sdk?action=local", nil)
	r.Header.Set("X-Bridge-Key", "test")
	w = httptest.NewRecorder()
	a.serve(w, r)
	if !strings.Contains(w.Body.String(), "Остановите камеры") {
		t.Fatal(w.Body.String())
	}
}
func TestActualSDKArchive(t *testing.T) {
	p := os.Getenv("TEST_HIK_SDK_ZIP")
	if p == "" {
		t.Skip("vendor ZIP optional")
	}
	root := t.TempDir()
	if e := sdkInstallZip(context.Background(), root, p, hikSDKHash, hikManifest, strings.TrimSuffix(hikSDKArchive, ".zip")+"/lib/"); e != nil {
		t.Fatal(e)
	}
	if s := inspectSDK(filepath.Join(root, "sdk"), hikManifest); !s.Installed || s.Verified != 35 {
		t.Fatalf("%+v", s)
	}
}
