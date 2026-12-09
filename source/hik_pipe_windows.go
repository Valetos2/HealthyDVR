//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// Archive media uses a private inherited pipe, never the DLL's stdout.
const hikMediaHandleEnv = "HEALTHYDVR_ARCHIVE_MEDIA_HANDLE"

func hikArchivePipe(cmd *exec.Cmd) (read *os.File, release func(), err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		r.Close()
		w.Close()
		return nil, nil, err
	}
	var inherited syscall.Handle
	err = syscall.DuplicateHandle(h, syscall.Handle(w.Fd()), h, &inherited, 0, true, syscall.DUPLICATE_SAME_ACCESS)
	w.Close()
	if err != nil {
		r.Close()
		return nil, nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, inherited)
	cmd.Env = append(cmd.Environ(), hikMediaHandleEnv+"="+strconv.FormatUint(uint64(inherited), 10))
	return r, func() { _ = syscall.CloseHandle(inherited) }, nil
}

func hikArchiveMediaWriter() (*os.File, error) {
	raw := os.Getenv(hikMediaHandleEnv)
	_ = os.Unsetenv(hikMediaHandleEnv)
	v, e := strconv.ParseUint(raw, 10, 64)
	if e != nil || v == 0 || v == ^uint64(0) {
		return nil, errors.New("archive_media_handle_invalid")
	}
	h := syscall.Handle(v)
	if e = syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, 0); e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(h), "archive-media")
	if f == nil {
		return nil, errors.New("archive_media_handle_invalid")
	}
	return f, nil
}
