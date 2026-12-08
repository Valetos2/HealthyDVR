package main

import (
	"bytes"
	"io"
	"os"
)

// Audio from each recording is positioned by PES PTS, with silence for missing samples.
// Spill directly to disk rather than retaining hours of audio packets in RAM.
var ulawSilence = bytes.Repeat([]byte{255}, 65536)

type audioSpool struct {
	f        *os.File
	n, limit int64
	has      bool
	err      error
}

func newAudioSpool(path string, limit int64) (*audioSpool, error) {
	f, e := os.Create(path)
	if e != nil {
		return nil, e
	}
	return &audioSpool{f: f, limit: limit}, nil
}
func (s *audioSpool) pad(to int64) {
	for s.err == nil && s.n < to {
		n := to - s.n
		if n > int64(len(ulawSilence)) {
			n = int64(len(ulawSilence))
		}
		var w int
		w, s.err = s.f.WriteAt(ulawSilence[:n], s.n)
		s.n += int64(w)
	}
}
func (s *audioSpool) put(pts, base int64, b []byte) {
	if s.err != nil {
		return
	}
	off := ptsDelta(pts, base) * 8000 / 90000
	if off < 0 {
		if -off >= int64(len(b)) {
			return
		}
		b = b[-off:]
		off = 0
	}
	if off >= s.limit {
		return
	}
	if off+int64(len(b)) > s.limit {
		b = b[:s.limit-off]
	}
	if len(b) == 0 {
		return
	}
	s.pad(off)
	if s.err != nil {
		return
	}
	n, e := s.f.WriteAt(b, off)
	s.err = e
	if n > 0 {
		s.has = true
		if off+int64(n) > s.n {
			s.n = off + int64(n)
		}
	}
}
func (s *audioSpool) close() {
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
}
func (s *audioSpool) finish() (bool, error) {
	if s.has {
		s.pad(s.limit)
	}
	if s.f != nil {
		e := s.f.Close()
		s.f = nil
		if s.err == nil {
			s.err = e
		}
	}
	return s.has, s.err
}
func trimAudioFile(path string, off int64) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	if _, e = f.Seek(off, io.SeekStart); e != nil {
		f.Close()
		return e
	}
	out := path + ".trim"
	g, e := os.Create(out)
	if e != nil {
		f.Close()
		return e
	}
	_, e = io.Copy(g, f)
	f.Close()
	ce := g.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Remove(path); e != nil {
		return e
	}
	return os.Rename(out, path)
}
