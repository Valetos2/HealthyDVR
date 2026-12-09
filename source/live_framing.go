package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	liveResyncLimit = 64 * 1024
	liveSampleSize = 4096
	liveMaxPacket = 65535
)

var errPacketFraming = errors.New("unknown packet framing")

// Only used for live IMKH. The archive transport has different framing.
type liveFramer struct {
	r *bufio.Reader
	l *logger
	history [liveResyncLimit]byte
	research bool
	lastPacket map[string]any
	pos, used int
}

func newLiveFramer(r io.Reader, l *logger) *liveFramer {
	return &liveFramer{r: bufio.NewReaderSize(r, 2*liveMaxPacket+4), l: l}
}

func (f *liveFramer) historyLimit()int{if f.research{return liveResyncLimit};return liveSampleSize}
func (f *liveFramer) remember(b []byte) {
	limit:=f.historyLimit()
	if len(b)>=limit{copy(f.history[:limit],b[len(b)-limit:]);f.pos,f.used=0,limit;return}
	n:=copy(f.history[f.pos:limit],b);copy(f.history[:limit],b[n:])
	f.pos=(f.pos+len(b))%limit;f.used=min(limit,f.used+len(b))
}
func (f *liveFramer) before() []byte {
	limit:=f.historyLimit()
	if f.used<limit{return append([]byte(nil),f.history[:f.used]...)}
	b:=append([]byte(nil),f.history[f.pos:limit]...);return append(b,f.history[:f.pos]...)
}
func livePacketMeta(b []byte)map[string]any{
	if !plausibleLiveRTP(b){return nil}
	return map[string]any{"size":len(b),"pt":b[5]&127,"seq":binary.BigEndian.Uint16(b[6:8]),"timestamp":binary.BigEndian.Uint32(b[8:12]),"ssrc":fmt.Sprintf("%08x",binary.BigEndian.Uint32(b[12:16]))}
}

func liveLength(h []byte) int {
	if len(h) < 4 || h[0] != 3 || h[1] != 0 {
		return 0
	}
	n := int(binary.LittleEndian.Uint16(h[2:4]))
	if n < 16 {
		return 0
	}
	return n
}

// A potential recovery boundary must contain a complete RTP packet with
// internally consistent CSRC, extension and padding lengths.
func plausibleLiveRTP(packet []byte) bool {
	if liveLength(packet) != len(packet) || len(packet) < 16 {
		return false
	}
	b := packet[4:]
	if b[0]>>6 != 2 {
		return false
	}
	off := 12 + int(b[0]&15)*4
	end := len(b)
	if off > end {
		return false
	}
	if b[0]&16 != 0 {
		if off+4 > end {
			return false
		}
		off += 4 + 4*int(binary.BigEndian.Uint16(b[off+2:off+4]))
	}
	if b[0]&32 != 0 {
		pad := int(b[end-1])
		if pad == 0 || pad > end {
			return false
		}
		end -= pad
	}
	return off < end
}

// Check TWO complete consecutive RTP packets before accepting a new boundary.
// Never assume that a bare 03 00 byte sequence is a framing marker.
func (f *liveFramer) candidate() bool {
	h, err := f.r.Peek(4)
	if err != nil {
		return false
	}
	n := liveLength(h)
	if n == 0 {
		return false
	}
	b, err := f.r.Peek(n+4)
	if err != nil || !plausibleLiveRTP(b[:n]) {
		return false
	}
	m := liveLength(b[n:n+4])
	if m == 0 {
		return false
	}
	b, err = f.r.Peek(n+m)
	return err == nil && plausibleLiveRTP(b[n:])
}

func (f *liveFramer) recover(offset int64, h []byte) (skipped int, err error) {
	f.l.add("WARN", "packet.invalid", map[string]any{"header": hex.EncodeToString(h), "offset": offset})
	var before, after []byte
	research:=f.research&&f.l.enabled!=nil&&f.l.enabled.Load()
	var fullBefore,fullAfter []byte
	var signature string
	if research{
		fullBefore=f.before();signature=hex.EncodeToString(append([]byte(nil),h...))
		defer func(){
			if !f.l.enabled.Load(){return}
			key:=fmt.Sprintf("%s/%d/%t",signature,skipped,err==nil)
			if f.l.researchKeys==nil{f.l.researchKeys=map[string]int{}}
			if _,ok:=f.l.researchKeys[key];!ok&&len(f.l.researchKeys)>=8{return}
			f.l.researchKeys[key]++
			if f.l.researchKeys[key]!=1{
				count:=f.l.researchKeys[key];if count&(count-1)==0{f.l.add("INFO","packet.research.repeat",map[string]any{"signature":key,"count":count,"offset":offset})}
				return
			}
			n:=min(liveResyncLimit-len(fullAfter),f.r.Buffered())
			if n>0{b,_:=f.r.Peek(n);fullAfter=append(fullAfter,b...)}
			var next map[string]any
			if err==nil&&f.r.Buffered()>=4{h,_:=f.r.Peek(4);n:=liveLength(h);if n>0&&n<=f.r.Buffered(){p,_:=f.r.Peek(n);next=livePacketMeta(p)}}
			// Keep large payloads on disk only, never in the browser status ring.
			meta:=map[string]any{"offset":offset,"signature":key,"skipped":skipped,"before_bytes":len(fullBefore),"after_bytes":len(fullAfter),"after_complete":len(fullAfter)==liveResyncLimit,"previous":f.lastPacket,"next":next,"recovered":err==nil}
			sample:=map[string]any{"meta":meta,"before_hex":hex.EncodeToString(fullBefore),"after_hex":hex.EncodeToString(fullAfter)}
			name:=fmt.Sprintf("research-%02d.json",len(f.l.researchKeys))
			if f.l.folder==""{return}
			if e:=os.MkdirAll(f.l.folder,0700);e!=nil{f.l.add("WARN","packet.research.write_failed","cannot create diagnostics folder");return}
			data,e:=json.Marshal(sample)
			if e==nil{e=os.WriteFile(filepath.Join(f.l.folder,name),data,0600)}
			if e!=nil{f.l.add("WARN","packet.research.write_failed","cannot save sample");return}
			meta["file"]=name;f.l.add("INFO","packet.research",meta)
		}()
	}
	capture := f.l.enabled != nil && f.l.enabled.Load() && f.l.framingSamples.Add(1) <= 3
	if capture {
		before = f.before()
		if len(before)>liveSampleSize{before=before[len(before)-liveSampleSize:]}
		defer func() {
			n := min(liveSampleSize-len(after), f.r.Buffered())
			if n > 0 {
				b, _ := f.r.Peek(n)
				after = append(after, b...)
			}
			f.l.add("DEBUG", "packet.framing_context", map[string]any{
				"offset": offset, "skipped": skipped, "before_hex": hex.EncodeToString(before),
				"after_hex": hex.EncodeToString(after), "recovered": err == nil,
			})
		}()
	}
	for skipped < liveResyncLimit {
		b, e := f.r.ReadByte()
		if e != nil {
			return skipped, fmt.Errorf("%w: recovery ended: %v", errPacketFraming, e)
		}
		skipped++
		if research&&len(fullAfter)<liveResyncLimit{fullAfter=append(fullAfter,b)}
		if capture && len(after) < liveSampleSize {
			after = append(after, b)
		}
		f.remember([]byte{b})
		if f.candidate() {
			f.l.add("WARN", "packet.resync", map[string]any{"offset": offset, "skipped": skipped})
			return skipped, nil
		}
	}
	return skipped, fmt.Errorf("%w: no verified RTP boundary in %d bytes", errPacketFraming, liveResyncLimit)
}

func (f *liveFramer) next(offset int64) ([]byte, int, error) {
	h, err := f.r.Peek(4)
	if err != nil {
		return nil, 0, err
	}
	skipped := 0
	if liveLength(h) == 0 {
		skipped, err = f.recover(offset, h)
		if err != nil {
			return nil, skipped, err
		}
		h, err = f.r.Peek(4)
		if err != nil {
			return nil, skipped, fmt.Errorf("%w: %v", errPacketFraming, err)
		}
	}
	packet := make([]byte, liveLength(h))
	if _, err := io.ReadFull(f.r, packet); err != nil {
		return nil, skipped, err
	}
	f.remember(packet)
	if f.research{f.lastPacket=livePacketMeta(packet)}
	return packet, skipped, nil
}

// Research mode also samples internally unrecognized packets, without
// changing validation or reading ahead. Shares the existing 8-file budget.
func(f *liveFramer)captureInner(reason string,offset int64,packet []byte){
	if !f.research||f.l.enabled==nil||!f.l.enabled.Load()||len(packet)<16{return}
	meta:=livePacketMeta(packet)
	key:=fmt.Sprintf("inner/%s/%02x/%02x",reason,packet[4]>>6,packet[5]&127)
	if meta!=nil{key+=fmt.Sprintf("/%08x",binary.BigEndian.Uint32(packet[12:16]))}
	if f.l.researchKeys==nil{f.l.researchKeys=map[string]int{}}
	if n,ok:=f.l.researchKeys[key];ok{n++;f.l.researchKeys[key]=n;if n&(n-1)==0{f.l.add("INFO","packet.research.repeat",map[string]any{"signature":key,"count":n,"offset":offset})};return}
	if len(f.l.researchKeys)>=8{return}
	f.l.researchKeys[key]=1
	if f.l.folder==""{return}
	history:=f.before()
	if len(history)>=len(packet){history=history[:len(history)-len(packet)]}else{history=nil}
	after:=append([]byte(nil),packet...)
	n:=min(liveResyncLimit-len(after),f.r.Buffered());if n>0{b,_:=f.r.Peek(n);after=append(after,b...)}
	m:=map[string]any{"kind":"inner","reason":reason,"offset":offset,"signature":key,"packet_bytes":len(packet),"before_bytes":len(history),"after_bytes":len(after),"after_complete":len(after)==liveResyncLimit,"rtp":meta}
	data,e:=json.Marshal(map[string]any{"meta":m,"before_hex":hex.EncodeToString(history),"after_hex":hex.EncodeToString(after)})
	name:=fmt.Sprintf("research-%02d.json",len(f.l.researchKeys))
	if e==nil{e=os.MkdirAll(f.l.folder,0700)};if e==nil{e=os.WriteFile(filepath.Join(f.l.folder,name),data,0600)}
	if e!=nil{f.l.add("WARN","packet.research.write_failed","cannot save sample");return}
	m["file"]=name;f.l.add("INFO","packet.research",m)
}
