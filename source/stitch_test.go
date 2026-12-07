package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestCompactParts(t *testing.T) {
	p := []mosaicPart{{Tile: 0, Start: 1, Duration: 2}, {Tile: 1, Start: 2, Duration: 2}, {Tile: 2, Start: 8, Duration: 1}, {Tile: 0, Start: 8.5, Duration: 2}}
	out, d := compactParts(p)
	if d != 5.5 || out[0].Start != 0 || out[1].Start != 1 || out[2].Start != 3 || out[3].Start != 3.5 {
		t.Fatal(out, d)
	}
}
func TestStitchFFmpeg(t *testing.T) {
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("FFmpeg missing")
	}
	fp, e := exec.LookPath("ffprobe")
	if e != nil {
		t.Skip("ffprobe missing")
	}
	dir := t.TempDir()
	var paths []string
	for i, color := range []string{"blue", "red"} {
		p := filepath.Join(dir, strconv.Itoa(i)+".mp4")
		c := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "color=c="+color+":s=320x240:r=25:d=2", "-c:v", "libx264", "-g", "25", "-keyint_min", "25", "-sc_threshold", "0", "-threads", "1", "-an", "-y", p)
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatal(string(b), e)
		}
		paths = append(paths, p)
		if i == 0 {
			if e = os.WriteFile(p+".ulaw", bytes.Repeat([]byte{0xff}, 16000), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	d, _, e := mp4Metadata(paths[0])
	if e != nil || math.Abs(d-2) > 0.01 {
		t.Fatal(d, e)
	}
	k, e := previousKeyframe(context.Background(), ff, paths[0], 1.6)
	if e != nil || math.Abs(k-1) > 0.01 {
		t.Fatal(k, e)
	}
	trimmed := filepath.Join(dir, "cut.mp4")
	if b, e := exec.Command(ff, "-v", "error", "-ss", "1.000000", "-i", paths[0], "-map", "0:v:0", "-c:v", "copy", "-video_track_timescale", "90000", "-movie_timescale", "90000", "-y", trimmed).CombinedOutput(); e != nil {
		t.Fatal(string(b), e)
	}
	td, _, e := mp4Metadata(trimmed)
	if e != nil || math.Abs(td-1) > .05 {
		t.Fatal(td, e)
	}
	out, e := concatVideo(context.Background(), ff, dir, paths, true, "4:3")
	if e != nil {
		t.Fatal(e)
	}
	b, e := exec.Command(ff, "-v", "error", "-i", out, "-f", "null", "-").CombinedOutput()
	if e != nil || len(b) > 0 {
		t.Fatal(string(b), e)
	}
	b, e = exec.Command(fp, "-v", "error", "-show_streams", "-of", "json", out).Output()
	if e != nil {
		t.Fatal(e)
	}
	var v struct {
		Streams []struct {
			CodecName string `json:"codec_name"`
			Duration  string `json:"duration"`
			NBFrames  string `json:"nb_frames"`
			Channels  int    `json:"channels"`
		}
	}
	if e = json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	if len(v.Streams) != 2 || v.Streams[0].NBFrames != "100" || v.Streams[1].CodecName != "aac" || v.Streams[1].Channels != 1 {
		t.Fatal(string(b))
	}
	for _, s := range v.Streams {
		d, _ := strconv.ParseFloat(s.Duration, 64)
		if math.Abs(d-4) > .1 {
			t.Fatal(string(b))
		}
	}
}

func TestAudioSpool(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audio.ulaw")
	s, e := newAudioSpool(p, 1000)
	if e != nil {
		t.Fatal(e)
	}
	s.put(1800, 0, bytes.Repeat([]byte{22}, 320))
	s.put(7200, 0, bytes.Repeat([]byte{44}, 320))
	has, e := s.finish()
	if !has || e != nil {
		t.Fatal(has, e)
	}
	b, e := os.ReadFile(p)
	if e != nil || len(b) != 1000 || b[159] != 255 || b[160] != 22 || b[479] != 22 || b[480] != 255 || b[639] != 255 || b[640] != 44 || b[960] != 255 {
		t.Fatal(len(b), e)
	}
	if e = trimAudioFile(p, 160); e != nil {
		t.Fatal(e)
	}
	b, e = os.ReadFile(p)
	if e != nil || len(b) != 840 || b[0] != 22 {
		t.Fatal(len(b), e)
	}
}
