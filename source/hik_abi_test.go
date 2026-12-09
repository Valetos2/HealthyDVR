//go:build amd64

package main

import (
	"testing"
	"unsafe"
)

func TestHikABI(t *testing.T) {
	var d hikDeviceInfo
	var p hikPreviewInfo
	if unsafe.Sizeof(d) != 80 || unsafe.Offsetof(d.StartDigital) != 66 || unsafe.Sizeof(p) != 288 || unsafe.Offsetof(p.Window) != 16 || unsafe.Offsetof(p.DisplayBuffers) != 68 {
		t.Fatalf("ABI mismatch device=%d digital=%d preview=%d hwnd=%d display=%d", unsafe.Sizeof(d), unsafe.Offsetof(d.StartDigital), unsafe.Sizeof(p), unsafe.Offsetof(p.Window), unsafe.Offsetof(p.DisplayBuffers))
	}
}
