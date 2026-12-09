//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"testing"
)

func TestHikArchivePipeChild(t *testing.T) {
	if os.Getenv("HEALTHYDVR_PIPE_TEST_CHILD") != "1" {
		return
	}
	f, e := hikArchiveMediaWriter()
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	fmt.Fprint(os.Stdout, "unframed native DLL output\n")
	if e = hikWritePacket(f, 'v', 123, []byte{1, 2, 3}); e != nil {
		t.Fatal(e)
	}
	if e = hikWritePacket(f, 'a', 124, []byte{4, 5}); e != nil {
		t.Fatal(e)
	}
}

func TestHikArchivePipeIsolation(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	c := exec.Command(exe, "-test.run=^TestHikArchivePipeChild$")
	configureCommand(c)
	c.Env = append(os.Environ(), "HEALTHYDVR_PIPE_TEST_CHILD=1")
	var stdout bytes.Buffer
	c.Stdout = &stdout
	r, release, e := hikArchivePipe(c)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	e = c.Start()
	release()
	if e != nil {
		t.Fatal(e)
	}
	defer c.Process.Kill()
	k, stamp, b, e := hikReadPacket(r)
	if e != nil || k != 'v' || stamp != 123 || !bytes.Equal(b, []byte{1, 2, 3}) {
		t.Fatal(k, stamp, b, e)
	}
	k, stamp, b, e = hikReadPacket(r)
	if e != nil || k != 'a' || stamp != 124 || !bytes.Equal(b, []byte{4, 5}) {
		t.Fatal(k, stamp, b, e)
	}
	if e = c.Wait(); e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(stdout.Bytes(), []byte("unframed native DLL output")) {
		t.Fatal("stdout not separate")
	}
}
