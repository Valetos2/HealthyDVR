package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceFF(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ffmpeg.exe")
	n := filepath.Join(dir, "download.exe")
	b := filepath.Join(dir, "ffmpeg.previous.exe")
	if e := os.WriteFile(p, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(n, []byte("new"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := replaceFF(p, n, false); e != nil {
		t.Fatal(e)
	}
	read := func(f string) string {
		v, e := os.ReadFile(f)
		if e != nil {
			t.Fatal(e)
		}
		return string(v)
	}
	if read(p) != "new" || read(b) != "old" {
		t.Fatal("wrong install")
	}
	if e := replaceFF(p, b, true); e != nil {
		t.Fatal(e)
	}
	if read(p) != "old" || read(b) != "new" {
		t.Fatal("wrong rollback")
	}
}
