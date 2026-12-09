//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
)

func hikArchivePipe(cmd *exec.Cmd) (*os.File, func(), error) {
	return nil, nil, errors.New("archive media pipe requires Windows")
}
