//go:build !windows

package main

import "os/exec"

func configureCommand(c *exec.Cmd) {}
