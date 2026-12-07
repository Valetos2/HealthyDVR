package main

import (
	"bytes"
	"io"
	"testing"
)

func TestPictureInfo(t *testing.T) {
	v, ok := parsePictureInfo("[Parsed_showinfo_0 @ 0x1] n: 1 pts: 100 pts_time:0.04 fmt:yuv420p sar:4/5 s:960x576 i:P")
	if !ok || v.Width != 960 || v.Height != 576 || v.SARNum != 4 || v.SARDen != 5 {
		t.Fatal(v, ok)
	}
	v, ok = parsePictureInfo("sar:0/1 s:960x576")
	if !ok || v.SARNum != 0 {
		t.Fatal(v, ok)
	}
	if _, ok = parsePictureInfo("unrelated"); ok {
		t.Fatal("false match")
	}
}
func TestArchiveMeter(t *testing.T) {
	a := &app{}
	m := &archiveMeter{r: bytes.NewReader(make([]byte, 4097)), a: a}
	n, e := io.Copy(io.Discard, m)
	if e != nil || n != 4097 || a.archiveBytes.Load() != 4097 {
		t.Fatal(n, e, a.archiveBytes.Load())
	}
}
func TestAspectPrefs(t *testing.T) {
	s := loadSettings(t.TempDir())
	p := s.get()
	p.AspectModes["example|1"] = "4:3"
	if e := s.set(p); e != nil {
		t.Fatal(e)
	}
	p = loadSettings(s.path[:len(s.path)-len("settings.json")]).get()
	if p.AspectModes["example|1"] != "4:3" {
		t.Fatal(p)
	}
	p.AspectModes["example|2"] = "invalid"
	if s.set(p) == nil {
		t.Fatal("accepted invalid aspect")
	}
}
