package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMosaicLayout(t *testing.T) {
	r := tileRects(3, 1920, 1080)
	if r[0].W != 1280 || r[1].H != 540 || r[2].Y != 540 {
		t.Fatal(r)
	}
}
func TestMosaicFFmpeg(t *testing.T) {
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("FFmpeg missing")
	}
	dir := t.TempDir()
	gap := filepath.Join(dir, "gap.png")
	if e = os.WriteFile(gap, gapImage, 0600); e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(dir, "src.mp4")
	c := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "color=c=blue:s=320x240:r=25:d=1", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=1", "-c:v", "libx264", "-threads", "1", "-c:a", "aac", "-y", src)
	if b, e := c.CombinedOutput(); e != nil {
		t.Skipf("test source: %s %v", b, e)
	}
	out := filepath.Join(dir, "out.mp4")
	q := mosaicRequest{Channels: []int{1, 2, 3}, Aspects: map[int]bool{1: true, 2: true, 3: true}, SoundChannel: 1, Width: 1920, Encoder: "libx264"}
	parts := []mosaicPart{{0, 0, 1, src, true}, {1, 5, 1, src, false}}
	parts, duration := compactParts(parts)
	if duration != 2 {
		t.Fatal(duration)
	}
	option, e := mosaicFilterOption(context.Background(), ff, dir)
	if e != nil {
		t.Fatal(e)
	}
	args := mosaicArgs(q, parts, gap, out, duration)
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-filter_complex" {
			if e := os.WriteFile(filepath.Join(dir, "filters.txt"), []byte(args[i+1]), 0600); e != nil {
				t.Fatal(e)
			}
			args[i], args[i+1] = option, "filters.txt"
			break
		}
	}
	c = exec.Command(ff, args...)
	c.Dir = dir
	if b, e := c.CombinedOutput(); e != nil {
		t.Fatalf("mosaic: %s %v", b, e)
	}
	b, e := exec.Command(ff, "-v", "error", "-i", out, "-f", "null", "-").CombinedOutput()
	if e != nil || len(b) > 0 {
		t.Fatal(string(b), e)
	}
	for _, tc := range []struct {
		at, x, y string
		blue     bool
	}{{"0.4", "640", "540", true}, {"1.4", "640", "540", false}, {"0.4", "1600", "270", false}, {"1.4", "1600", "270", true}} {
		v, e := exec.Command(ff, "-v", "error", "-ss", tc.at, "-i", out, "-vf", "crop=2:2:"+tc.x+":"+tc.y, "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo", "-").Output()
		if e != nil || len(v) < 3 {
			t.Fatal(e, len(v))
		}
		isBlue := v[2] > 150 && v[2] > v[0]+50
		if isBlue != tc.blue {
			t.Fatal("wrong tile at", tc, v[:3])
		}
	}
}

func TestMosaicShortBoundary(t *testing.T) {
	d, e := mosaicDuration(17, 16.48)
	if e != nil || d != 16.48 {
		t.Fatal(d, e)
	}
	if _, e = mosaicDuration(17, 13); e == nil {
		t.Fatal("large shortage accepted")
	}
	if d, e = mosaicDuration(17, 17.1); e != nil || d != 17 {
		t.Fatal(d, e)
	}
	parts, d := compactParts([]mosaicPart{{0, 0, 16.48, "a", true}, {1, 0, 17, "b", false}, {0, 30, 1, "c", false}})
	if d != 18 || parts[2].Start != 17 {
		t.Fatal(parts, d)
	}
}
func TestMosaicVideoTrackDuration(t *testing.T) {
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("FFmpeg missing")
	}
	f := filepath.Join(t.TempDir(), "short.mp4")
	cmd := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "color=s=64x64:r=25:d=1.48", "-f", "lavfi", "-i", "anullsrc=r=16000:cl=mono:d=2", "-c:v", "libx264", "-threads", "1", "-c:a", "aac", "-y", f)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(string(b), e)
	}
	d, e := mp4VideoDuration(f)
	if e != nil || d < 1.47 || d > 1.49 {
		t.Fatal(d, e)
	}
}

func TestAllMosaicLayouts(t *testing.T) {
	for _, size := range [][2]int{{1920, 1080}, {3840, 2160}} {
		w, h := size[0], size[1]
		for n := 1; n <= maxChannels; n++ {
			rs := tileRects(n, w, h)
			if len(rs) != n {
				t.Fatal(n, len(rs))
			}
			area := 0
			for i, r := range rs {
				if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > w || r.Y+r.H > h || (r.X|r.Y|r.W|r.H)&1 != 0 {
					t.Fatal(n, r)
				}
				area += r.W * r.H
				for _, s := range rs[:i] {
					if r.X < s.X+s.W && s.X < r.X+r.W && r.Y < s.Y+s.H && s.Y < r.Y+r.H {
						t.Fatal("overlap", n, r, s)
					}
				}
			}
			if area != w*h {
				t.Fatal("uncovered pixels", n, area)
			}
		}
	}
}
func TestLegacyFilterFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	ff := filepath.Join(dir, "fake-ffmpeg")
	if e := os.WriteFile(ff, []byte("#!/bin/sh\nfor a in \"$@\"; do\n case \"$a\" in -/filter_complex) exit 1;; -filter_complex_script) exit 0;; esac\ndone\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if option, e := mosaicFilterOption(context.Background(), ff, dir); e != nil || option != "-filter_complex_script" {
		t.Fatal(option, e)
	}
}
