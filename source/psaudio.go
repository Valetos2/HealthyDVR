package main

import (
	"bytes"
	"encoding/binary"
	"sync"
)

// Streaming MPEG-PS parser. Input may split a packet at any byte boundary.
type audioPacket struct {
	pts  int64
	data []byte
}
type psAudio struct {
	mu          sync.Mutex
	buf         []byte
	packets     []audioPacket
	base        int64
	baseSet     bool
	lastVideo   int64
	packetLimit int
	onAudio     func(pts, base int64, data []byte)
	total       int64
	l           *logger
}

func pesPTS(b []byte) int64 {
	return int64(b[0]&14)<<29 | int64(b[1])<<22 | int64(b[2]&254)<<14 | int64(b[3])<<7 | int64(b[4]>>1)
}
func (p *psAudio) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for len(p.buf) >= 6 {
		idx := bytes.Index(p.buf, []byte{0, 0, 1})
		if idx < 0 {
			p.buf = append([]byte(nil), p.buf[len(p.buf)-2:]...)
			break
		}
		p.buf = p.buf[idx:]
		if len(p.buf) < 6 {
			break
		}
		id := p.buf[3]
		n := 0
		switch {
		case id == 0xba:
			if len(p.buf) < 14 {
				return len(b), nil
			}
			n = 14 + int(p.buf[13]&7)
		case id == 0xb9:
			n = 4
		case id >= 0xbb:
			n = 6 + int(binary.BigEndian.Uint16(p.buf[4:6]))
			if n == 6 {
				p.buf = p.buf[4:]
				continue
			}
		default:
			p.buf = p.buf[4:]
			continue
		}
		if len(p.buf) < n {
			break
		}
		q := p.buf[:n]
		if (id == 0xc0 || id == 0xe0) && n >= 14 && q[7]&0x80 != 0 && q[8] >= 5 && 9+int(q[8]) <= n {
			pts := pesPTS(q[9:14])
			if id == 0xe0 {
				p.lastVideo = pts
			}
			if id == 0xe0 && !p.baseSet {
				p.base = pts
				p.baseSet = true
				if p.onAudio != nil {
					for _, a := range p.packets {
						p.onAudio(a.pts, p.base, a.data)
					}
					p.packets = nil
				}
			}
			if id == 0xc0 && n-9-int(q[8]) == 320 {
				p.total++
				if p.total == 1 && p.l != nil {
					p.l.add("INFO", "archive.audio", map[string]any{"codec": "G.711 mu-law (experimental)", "rate": 8000, "bytes": 320, "pts": pts})
				}
				if p.onAudio != nil && p.baseSet {
					p.onAudio(pts, p.base, q[9+int(q[8]):])
					p.buf = p.buf[n:]
					continue
				}
				p.packets = append(p.packets, audioPacket{pts, append([]byte(nil), q[9+int(q[8]):]...)})
				limit := p.packetLimit
				if limit <= 0 {
					limit = 3000
				}
				if len(p.packets) > limit {
					p.packets = p.packets[len(p.packets)-limit:]
				}
			}
		}
		p.buf = p.buf[n:]
	}
	if len(p.buf) > 1<<20 {
		p.buf = nil
	}
	return len(b), nil
}
func (p *psAudio) count() int64 { p.mu.Lock(); defer p.mu.Unlock(); return p.total }

// Pace audio against preview frame count (10 fps). This is provisional, not exact A/V sync.
func (p *psAudio) release(frames int64, emit func([]byte)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.baseSet {
		return
	}
	target := p.base + (frames-1)*9000
	for len(p.packets) > 0 {
		q := p.packets[0]
		delta := (q.pts-target+(1<<32))%(1<<33) - (1 << 32)
		if delta > 9000 {
			break
		}
		p.packets = p.packets[1:]
		if delta >= -45000 {
			emit(q.data)
		}
	}
}
