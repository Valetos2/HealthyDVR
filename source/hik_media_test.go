package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"unsafe"
)

func TestHikArchiveABI(t *testing.T) {
	var v hikVOD
	var s hikStreamInfo
	if unsafe.Sizeof(s) != 72 || unsafe.Sizeof(v) != 168 || unsafe.Offsetof(v.From) != 76 || unsafe.Offsetof(v.To) != 100 || unsafe.Offsetof(v.Window) != 128 || unsafe.Offsetof(v.FileIndex) != 140 || unsafe.Offsetof(v.Reserved) != 149 {
		t.Fatalf("VOD ABI mismatch: stream=%d vod=%d from=%d to=%d hwnd=%d file=%d reserved=%d", unsafe.Sizeof(s), unsafe.Sizeof(v), unsafe.Offsetof(v.From), unsafe.Offsetof(v.To), unsafe.Offsetof(v.Window), unsafe.Offsetof(v.FileIndex), unsafe.Offsetof(v.Reserved))
	}
}
func TestHikWallClockTime(t *testing.T) {
	for _, c := range []string{"2026-12-09T10:00:00Z", "2026-07-09T10:00:00Z"} {
		v, _ := time.Parse(time.RFC3339, c)
		d, e := hikTime(v)
		if e != nil || d.Hour != 10 || d.Minute != 0 || d.Day != 9 {
			t.Fatalf("%v %v", d, e)
		}
	}
	v, _ := time.Parse(time.RFC3339, "2026-12-09T23:59:58Z")
	if d, _ := hikTime(v); d.String() != "20261209T235958" || !hikDiagnostic.MatchString("archive_request from="+d.String()) {
		t.Fatal(d.String())
	}
}
func TestHikTimePacket(t *testing.T) {
	var b bytes.Buffer
	ms := time.Date(2026, 12, 9, 11, 3, 30, 0, time.UTC).UnixMilli()
	var p [8]byte
	binary.LittleEndian.PutUint64(p[:], uint64(ms))
	if e := hikWritePacket(&b, 'T', 7, p[:]); e != nil {
		t.Fatal(e)
	}
	k, _, data, e := hikReadPacket(&b)
	if e != nil || k != 'T' || int64(binary.LittleEndian.Uint64(data)) != ms {
		t.Fatal(k, data, e)
	}
	if e := hikWritePacket(&b, 'T', 7, []byte{1, 2, 3}); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = hikReadPacket(&b); e == nil {
		t.Fatal("short time packet accepted")
	}
}
func TestHikPacket(t *testing.T) {
	var b bytes.Buffer
	src := []byte{1, 2, 3}
	if e := hikWritePacket(&b, 'v', 123, src); e != nil {
		t.Fatal(e)
	}
	k, s, data, e := hikReadPacket(&b)
	if e != nil || k != 'v' || s != 123 || !bytes.Equal(src, data) {
		t.Fatal(k, s, data, e)
	}
	var bad [9]byte
	bad[0] = 'x'
	binary.LittleEndian.PutUint32(bad[1:], 5)
	if _, _, _, e = hikReadPacket(bytes.NewReader(bad[:])); e == nil {
		t.Fatal("bad kind accepted")
	}
}
func TestHikPCM(t *testing.T) {
	b := make([]byte, 16)
	v := hikPCM(b, 101, 16000)
	if len(v) != 4 || !bytes.Equal(v, []byte{255, 255, 255, 255}) {
		t.Fatal(v)
	}
	if hikPCM(b, 101, 44100) != nil {
		t.Fatal("unsupported rate accepted")
	}
	a := hikAlignAudio([]timedAudio{{stamp: 100, data: []byte{1, 2, 3, 4}}, {stamp: 102, data: []byte{9, 8}}}, 100, .004)
	if len(a) != 32 || a[0] != 1 || a[4] != 255 || a[16] != 9 {
		t.Fatal(a)
	}
}
func TestHikScale(t *testing.T) {
	for _, v := range []struct{ w, h, lim int }{{2688, 1520, 960}, {2048, 1536, 960}, {640, 360, 960}, {2688, 1520, 480}, {2560, 1440, 1280}} {
		src := image.NewYCbCr(image.Rect(0, 0, v.w, v.h), image.YCbCrSubsampleRatio420)
		for i := range src.Y {
			src.Y[i] = 90
		}
		for i := range src.Cb {
			src.Cb[i] = 123
			src.Cr[i] = 45
		}
		dst := hikPreviewScale(src, v.lim)
		w, h := dst.Rect.Dx(), dst.Rect.Dy()
		if w%2 != 0 || h%2 != 0 || w > v.lim || h > v.lim*9/16 || dst.Y[0] != 90 || dst.Cb[len(dst.Cb)-1] != 123 || dst.Cr[0] != 45 {
			t.Fatal(v, w, h)
		}
		if w <= 0 || h <= 0 {
			t.Fatal("empty")
		}
	}
}
func TestHikLimits(t *testing.T) {
	s := loadSettings(t.TempDir())
	p := s.get()
	if p.MaxLiveSlots != 4 || p.WallLayout != "auto" {
		t.Fatal(p)
	}
	p.MaxLiveSlots = 32
	p.WallLayout = "36"
	if e := s.set(p); e != nil {
		t.Fatal(e)
	}
	p.MaxLiveSlots = 100
	if s.set(p) == nil {
		t.Fatal("bad limit accepted")
	}
}

func TestHikMuxArchive(t *testing.T) {
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("FFmpeg not installed")
	}
	probe, e := exec.LookPath("ffprobe")
	if e != nil {
		t.Skip("ffprobe not installed")
	}
	d := t.TempDir()
	stamps := []float64{0, .05, .11, .21, .36, .50, .70, .90}
	im := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for i := range stamps {
		f, e := os.Create(filepath.Join(d, fmt.Sprintf("f%06d.jpg", i)))
		if e != nil {
			t.Fatal(e)
		}
		if e = jpeg.Encode(f, im, nil); e != nil {
			t.Fatal(e)
		}
		f.Close()
	}
	audio := make([]byte, 8000)
	for i := range audio {
		audio[i] = 255
	}
	ctx, c := context.WithTimeout(context.Background(), 15*time.Second)
	defer c()
	if e = hikMuxArchive(ctx, ff, d, stamps, 1, audio); e != nil {
		t.Fatal(e)
	}
	out, e := exec.CommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_name,codec_type:format=duration", "-of", "json", filepath.Join(d, "output.mp4")).Output()
	if e != nil || !bytes.Contains(out, []byte(`"h264"`)) || !bytes.Contains(out, []byte(`"aac"`)) {
		t.Fatal(string(out), e)
	}
	var meta struct{ Format struct{ Duration string } }
	if e = json.Unmarshal(out, &meta); e != nil {
		t.Fatal(e)
	}
	duration, e := strconv.ParseFloat(meta.Format.Duration, 64)
	if e != nil || duration < .9 || duration > 1.3 {
		t.Fatal(string(out))
	}
}
