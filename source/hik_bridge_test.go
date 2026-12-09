package main

import "testing"

func TestHikKey(t *testing.T) {
	for _, s := range []string{"", "Ab1234", "Ab1234567890"} {
		if validateEncryptionKey(s) != nil {
			t.Fatal("valid key rejected")
		}
	}
	for _, s := range []string{"a", "abcdef!", "1234567890123", " 12345"} {
		if validateEncryptionKey(s) == nil {
			t.Fatal("invalid key accepted")
		}
	}
}
func TestHikYV12(t *testing.T) {
	i, e := hikYV12([]byte{1, 2, 3, 4, 50, 100}, 2, 2)
	if e != nil || i.Cr[0] != 50 || i.Cb[0] != 100 || i.Y[3] != 4 {
		t.Fatal("YV12 plane mapping")
	}
	if _, e := hikYV12([]byte{1, 2}, 2, 2); e == nil {
		t.Fatal("short frame accepted")
	}
}
