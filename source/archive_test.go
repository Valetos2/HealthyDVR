package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
)

func TestArchiveRequest(t *testing.T) {
	o := Options{Channel: 1, From: "2025-01-02T03:04:05Z", To: "2025-01-03T06:07:08Z"}
	b, e := archiveBody(o)
	if e != nil {
		t.Fatal(e)
	}
	want, _ := hex.DecodeString("000000600000000000000000000301020000000000000000000000000000000000000001000007e90000000100000002000000030000000400000005000007e90000000100000003000000060000000700000008000000000000000000000000")
	if !bytes.Equal(b, want) {
		t.Fatalf("request mismatch: %x", b)
	}
}
func TestArchiveHandshake(t *testing.T) {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		c, e := ln.Accept()
		if e != nil {
			done <- e
			return
		}
		defer c.Close()
		r, e := http.ReadRequest(bufio.NewReader(c))
		if e != nil {
			done <- e
			return
		}
		b, e := io.ReadAll(r.Body)
		if e != nil {
			done <- e
			return
		}
		if r.URL.Path != "/SDK/playback" || len(b) != 96 {
			done <- io.ErrUnexpectedEOF
			return
		}
		_, e = c.Write([]byte("HTTP/1.1 100 Continue\r\nConnection: close\r\nContent-Type: Opaque/data\r\n\r\n"))
		if e != nil {
			done <- e
			return
		}
		cmd := make([]byte, 36)
		_, e = io.ReadFull(c, cmd)
		if e != nil || !bytes.Equal(cmd, archiveControl(3)) {
			done <- io.ErrUnexpectedEOF
			return
		}
		_, e = c.Write([]byte{0, 0, 0, 11, 0, 0, 0, 20, 1, 2, 3})
		done <- e
	}()
	u, _ := url.Parse("http://" + ln.Addr().String())
	c, r, e := archiveConnect(context.Background(), u, "test", Options{Channel: 1, From: "2025-01-02T03:04:05Z", To: "2025-01-02T23:59:59Z"}, &logger{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var out bytes.Buffer
	e = consumeArchive(r.Body, &out, &logger{}, func(Stats) {})
	if e != io.EOF || !bytes.Equal(out.Bytes(), []byte{1, 2, 3}) {
		t.Fatal(e, out.Bytes())
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
func TestIndexXML(t *testing.T) {
	var day struct {
		Days []RecordDay `xml:"dayList>day"`
	}
	if e := xml.Unmarshal([]byte(`<trackDailyDistribution><dayList><day><dayOfMonth>7</dayOfMonth><record>true</record><recordType>event</recordType></day></dayList></trackDailyDistribution>`), &day); e != nil || len(day.Days) != 1 || !day.Days[0].Recorded {
		t.Fatal(e, day)
	}
	var span RecordSpan
	if e := xml.Unmarshal([]byte(`<searchMatchItem><timeSpan><startTime>2025-01-02T00:00:00Z</startTime><endTime>2025-01-02T00:01:00Z</endTime></timeSpan><metadataMatches><metadataDescriptor>motionOrAlarm</metadataDescriptor></metadataMatches></searchMatchItem>`), &span); e != nil || span.Kind != "motionOrAlarm" || span.Start == "" {
		t.Fatal(e, span)
	}
}
