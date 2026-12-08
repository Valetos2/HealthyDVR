package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func testLivePacket(seq uint16, payload ...byte) []byte {
	b := make([]byte, 16+len(payload))
	b[0] = 3
	binary.LittleEndian.PutUint16(b[2:4], uint16(len(b)))
	b[4], b[5] = 0x80, 96
	binary.BigEndian.PutUint16(b[6:8], seq)
	b[15] = 1
	copy(b[16:], payload)
	return b
}

func TestLiveFramingRecovery(t *testing.T) {
	first := testLivePacket(1, 0x65, 1)
	second := testLivePacket(2, 0x61, 2)
	third := testLivePacket(3, 0x61, 3)
	// Includes a false framing marker with non-RTP contents.
	garbage := append([]byte{0x46, 0x53, 0x57, 0x50, 3, 0, 16, 0}, make([]byte, 12)...)
	stream := bytes.Join([][]byte{first, garbage, second, third}, nil)
	enabled := &atomic.Bool{}
	l := &logger{enabled: enabled}
	f := newLiveFramer(bytes.NewReader(stream), l)
	p, skip, err := f.next(64)
	if err != nil || skip != 0 || !bytes.Equal(p, first) {
		t.Fatalf("first: %d %v", skip, err)
	}
	p, skip, err = f.next(int64(64+len(first)))
	if err != nil || skip != len(garbage) || !bytes.Equal(p, second) {
		t.Fatalf("recovery: %d %v", skip, err)
	}
	p, skip, err = f.next(0)
	if err != nil || skip != 0 || !bytes.Equal(p, third) {
		t.Fatalf("third: %d %v", skip, err)
	}
	for _, event := range l.snapshot() {
		if event.Event == "packet.framing_context" {
			t.Fatal("disabled diagnostics captured payload")
		}
	}
}

func TestLiveFramingRejectsSingleCandidate(t *testing.T) {
	f := newLiveFramer(bytes.NewReader(append([]byte{1, 2, 3, 4}, testLivePacket(1, 0x65)...)), &logger{})
	_, _, err := f.next(64)
	if !errors.Is(err, errPacketFraming) {
		t.Fatalf("wanted framing error, got %v", err)
	}
}

func TestLiveFramingScanBound(t *testing.T) {
	f := newLiveFramer(bytes.NewReader(make([]byte, liveResyncLimit+10)), &logger{})
	_, skipped, err := f.next(64)
	if !errors.Is(err, errPacketFraming) || skipped != liveResyncLimit {
		t.Fatalf("scan: %d %v", skipped, err)
	}
}

func TestLiveParserDiscardsInterruptedFragment(t *testing.T) {
	header := make([]byte, 64)
	copy(header, magic)
	copy(header[20:], "IMKH")
	b := bytes.Join([][]byte{header, testLivePacket(1, 0x7c, 0x85, 0x11),
		{0x46, 0x53, 0x57, 0x50}, testLivePacket(2, 0x7c, 0x45, 0x22),
		testLivePacket(3, 0x65, 0x33)}, nil)
	var out bytes.Buffer
	p := parser{codec: "h264", out: &out, l: &logger{}, onStats: func(Stats) {}}
	if err := p.consume(bytes.NewReader(b)); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), []byte{0, 0, 0, 1, 0x65, 0x33}) {
		t.Fatalf("unexpected NALs: %x", out.Bytes())
	}
}

func TestLiveFramingDiagnosticBound(t *testing.T) {
	enabled := &atomic.Bool{}
	enabled.Store(true)
	l := &logger{enabled: enabled}
	for i := 0; i < 4; i++ {
		b := bytes.Join([][]byte{{1, 2, 3, 4}, testLivePacket(1, 0x65), testLivePacket(2, 0x61)}, nil)
		f := newLiveFramer(bytes.NewReader(b), l)
		f.remember(make([]byte, liveSampleSize+1))
		if _, _, err := f.next(64); err != nil {
			t.Fatal(err)
		}
	}
	count := 0
	for _, event := range l.snapshot() {
		if event.Event == "packet.framing_context" {
			count++
			v := event.Data.(map[string]any)
			if len(v["before_hex"].(string)) > 2*liveSampleSize || len(v["after_hex"].(string)) > 2*liveSampleSize {
				t.Fatal("unbounded sample")
			}
		}
	}
	if count != 3 {
		t.Fatalf("expected 3 samples, got %d", count)
	}
}

func TestProtocolResearchFilesBound(t *testing.T){
	enabled:=&atomic.Bool{};enabled.Store(true)
	l:=&logger{enabled:enabled,folder:t.TempDir()};defer l.close()
	for i:=0;i<12;i++{
		data:=bytes.Join([][]byte{{1,2,3,byte(i%10)},testLivePacket(1,0x65),testLivePacket(2,0x61)},nil)
		f:=newLiveFramer(bytes.NewReader(data),l);f.research=true;f.remember(make([]byte,liveResyncLimit+10))
		if _,_,err:=f.next(64);err!=nil{t.Fatal(err)}
	}
	matches,e:=filepath.Glob(filepath.Join(l.folder,"research-*.json"))
	if e!=nil||len(matches)!=8{t.Fatal(matches,e)}
	for _,p:=range matches{st,e:=os.Stat(p);if e!=nil||st.Size()>4*liveResyncLimit+4096{t.Fatal("unbounded file",p,e)}}
	for _,e:=range l.snapshot(){if e.Event=="packet.research"{if _,ok:=e.Data.(map[string]any)["before_hex"];ok{t.Fatal("binary leaked into status")}}}
}
