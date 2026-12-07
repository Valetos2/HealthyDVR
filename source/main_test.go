package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestRequest(t *testing.T) {
	want, _ := hex.DecodeString("0000002c00000000000000000003000000000000000000000000000000000000000000010000000000000400")
	if !bytes.Equal(playBody(1, false), want) {
		t.Fatal("wrong request")
	}
	if len(keepBody()) != 32 {
		t.Fatal("wrong keepalive")
	}
}
