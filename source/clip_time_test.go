package main

import "testing"

func TestClipTime(t *testing.T) {
	for _, c := range []struct {
		line string
		n    int
		pts  float64
		ok   bool
	}{
		{"[Parsed_showinfo_1 @ 0x123] n:   3 pts:  10800 pts_time:0.12 pos: 100", 3, .12, true},
		{"n: 0 pts: -3600 pts_time:-0.04", 0, -.04, true},
		{"n: 1 pts: NOPTS pts_time:NOPTS", 0, 0, false},
		{"unrelated ffmpeg diagnostic", 0, 0, false},
	} {
		n, p, ok := clipTime(c.line)
		if ok != c.ok || (ok && (n != c.n || p != c.pts)) {
			t.Fatalf("unexpected: %d %f %v", n, p, ok)
		}
	}
}
