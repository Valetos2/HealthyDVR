package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"time"
)

// ISAPI ContentMgmt (search, dailyDistribution) on Hikvision NVR firmware 4.x
// returns and accepts recorder-local wall-clock values with a literal "Z"
// suffix. The UI timeline therefore already holds recorder-local time, and
// HCNetSDK V40 also takes recorder-local NET_DVR_TIME. Pass the fields through
// unchanged; converting "UTC" to a local time zone shifted every request by hours,
// so the initial archive view (latest record - 5 min) asked for the future.
func hikTime(t time.Time) (hikDate, error) {
	t = t.UTC()
	return hikDate{uint32(t.Year()), uint32(t.Month()), uint32(t.Day()), uint32(t.Hour()), uint32(t.Minute()), uint32(t.Second())}, nil
}

func (d hikDate) String() string {
	return fmt.Sprintf("%04d%02d%02dT%02d%02d%02d", d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second)
}

// PlayM4 callback PCM -> existing browser G.711 mu-law mono 8kHz contract.
func pcmMuLaw(v int) byte {
	sign := 0
	if v < 0 {
		sign = 0x80
		v = -v
	}
	if v > 32635 {
		v = 32635
	}
	v += 132
	exp := 7
	for exp > 0 && v&(1<<(exp+7)) == 0 {
		exp--
	}
	mantissa := (v >> (exp + 3)) & 15
	return byte(^(sign | exp<<4 | mantissa))
}
func hikPCM(b []byte, typ, rate int32) []byte {
	if rate < 8000 || rate > 48000 || rate%8000 != 0 {
		return nil
	}
	stride := 1
	if typ == 101 {
		stride = 2
	} else if typ != 100 {
		return nil
	}
	factor := int(rate / 8000)
	n := len(b) / (stride * factor)
	out := make([]byte, n)
	for i := range out {
		sum := 0
		for j := 0; j < factor; j++ {
			k := (i*factor + j) * stride
			if stride == 2 {
				sum += int(int16(binary.LittleEndian.Uint16(b[k:])))
			} else {
				sum += (int(b[k]) - 128) * 256
			}
		}
		out[i] = pcmMuLaw(sum / factor)
	}
	return out
}

// Framed archive IPC: kind, length, decoder timestamp in milliseconds, JPEG or mu-law.
// Live video remains byte-for-byte compatible with nvr.5 JPEG IPC.
func hikWritePacket(w io.Writer, kind byte, stamp uint32, b []byte) error {
	if len(b) == 0 || len(b) > 16<<20 {
		return fmt.Errorf("invalid SDK packet size")
	}
	var h [9]byte
	h[0] = kind
	binary.LittleEndian.PutUint32(h[1:5], uint32(len(b)))
	binary.LittleEndian.PutUint32(h[5:9], stamp)
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err := w.Write(b)
	return err
}
func hikReadPacket(r io.Reader) (byte, uint32, []byte, error) {
	var h [9]byte
	if _, e := io.ReadFull(r, h[:]); e != nil {
		return 0, 0, nil, e
	}
	n := binary.LittleEndian.Uint32(h[1:5])
	if n == 0 || n > 16<<20 || (h[0] != 'v' && h[0] != 'a' && h[0] != 'T') || (h[0] == 'a' && n > 65536) || (h[0] == 'T' && n != 8) {
		return 0, 0, nil, fmt.Errorf("invalid SDK packet header (kind=%d, length=%d)", h[0], n)
	}
	b := make([]byte, int(n))
	_, e := io.ReadFull(r, b)
	return h[0], binary.LittleEndian.Uint32(h[5:]), b, e
}

// Nearest-neighbor YUV420 preview downscale. No RGB conversion and no NVR configuration changes.
// Output dimensions remain even; the source buffer is not retained by the worker.
func hikPreviewScale(src *image.YCbCr, maxWidth int) *image.YCbCr {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	maxHeight := maxWidth * 9 / 16
	if w <= maxWidth && h <= maxHeight {
		return src
	}
	nw, nh := w, h
	if nw > maxWidth {
		nh = nh * maxWidth / nw
		nw = maxWidth
	}
	if nh > maxHeight {
		nw = nw * maxHeight / nh
		nh = maxHeight
	}
	nw &= ^1
	nh &= ^1
	if nw < 2 {
		nw = 2
	}
	if nh < 2 {
		nh = 2
	}
	dst := image.NewYCbCr(image.Rect(0, 0, nw, nh), image.YCbCrSubsampleRatio420)
	scale := func(dst, src []byte, dw, dh, sw, sh, ds, ss int) {
		xs := make([]int, dw)
		for x := range xs {
			xs[x] = x * sw / dw
		}
		for y := 0; y < dh; y++ {
			row := src[y*sh/dh*ss:]
			d := dst[y*ds:]
			for x, sx := range xs {
				d[x] = row[sx]
			}
		}
	}
	scale(dst.Y, src.Y, nw, nh, w, h, dst.YStride, src.YStride)
	scale(dst.Cb, src.Cb, nw/2, nh/2, w/2, h/2, dst.CStride, src.CStride)
	scale(dst.Cr, src.Cr, nw/2, nh/2, w/2, h/2, dst.CStride, src.CStride)
	return dst
}
