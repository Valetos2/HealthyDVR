package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestAudioSplitAndRelease(t *testing.T) {
	p := &psAudio{}
	packet := func(id byte, b []byte) []byte {
		q := []byte{0, 0, 1, id, 0, 0, 0x8c, 0x80, 5, 0x21, 0, 1, 0, 1}
		q = append(q, b...)
		binary.BigEndian.PutUint16(q[4:6], uint16(len(q)-6))
		return q
	}
	src := bytes.Repeat([]byte{0x55}, 320)
	b := append(packet(0xe0, []byte{1, 2, 3}), packet(0xc0, src)...)
	for _, v := range b {
		p.Write([]byte{v})
	}
	if p.count() != 1 {
		t.Fatal(p.count())
	}
	var out []byte
	p.release(1, func(b []byte) { out = append(out, b...) })
	if !bytes.Equal(out, src) {
		t.Fatal("wrong audio")
	}
}
func TestSettingsAndToggle(t *testing.T) {
	dir := t.TempDir()
	s := loadSettings(dir)
	l := &logger{folder: filepath.Join(dir, "logs"), enabled: &s.logging}
	defer l.close()
	l.add("INFO", "initially disabled", nil)
	if _, e := os.Stat(l.folder); !os.IsNotExist(e) {
		t.Fatalf("first launch created logs: %v", e)
	}
	p := s.get()
	p.Logging = true
	if e := s.set(p); e != nil {
		t.Fatal(e)
	}
	l.add("INFO", "on", nil)
	p.Logging = false
	p.Codecs["a|1|sub"] = "h264"
	if e := s.set(p); e != nil {
		t.Fatal(e)
	}
	l.add("TRACE", "off", nil)
	l.add("INFO", "off", nil)
	b, e := os.ReadFile(filepath.Join(l.folder, "diagnostic.jsonl"))
	if e != nil || bytes.Contains(b, []byte("off")) {
		t.Fatal(e, string(b))
	}
	p = loadSettings(dir).get()
	if p.Logging || p.Codecs["a|1|sub"] != "h264" {
		t.Fatal(p)
	}
	p.Logging = true
	if e = s.set(p); e != nil {
		t.Fatal(e)
	}
	l.add("INFO", "again", nil)
	l.close()
	b, _ = os.ReadFile(filepath.Join(l.folder, "diagnostic.jsonl"))
	if !bytes.Contains(b, []byte("again")) {
		t.Fatal(string(b))
	}
	var off atomic.Bool
	f := &logger{folder: filepath.Join(dir, "disabled"), enabled: &off}
	f.add("INFO", "off", nil)
	if _, e = os.Stat(f.folder); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
