//go:build !windows

package sim

import "os/exec"

func hideWindow(*exec.Cmd) {}
