//go:build !windows

package lcu

import "os/exec"

func processRunning(string) bool { return false }

func hideWindow(*exec.Cmd) {}
