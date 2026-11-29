//go:build windows

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// endOldCopy ends the process listening on addr, if it's Draftsmith (a
// build from before copies could ask each other to quit). The caller has
// already seen Draftsmith's dashboard on that port; the process must also
// run from this exe's folder or be named draftsmith*. (A copy started
// before a rebuild runs from a renamed file: draftsmith.exe~, or a hidden
// temporary name go build gave the busy exe.)
func endOldCopy(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	cmd := exec.Command("netstat", "-ano", "-p", "TCP")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("netstat: %w", err)
	}
	pid := listenerPID(out, port)
	if pid == 0 {
		return fmt.Errorf("no process found listening on %s", addr)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return fmt.Errorf("opening process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	image := windows.UTF16ToString(buf[:n])
	sameDir := false
	if exe, err := exePath(); err == nil {
		sameDir = strings.EqualFold(filepath.Dir(exe), filepath.Dir(image))
	}
	if name := filepath.Base(image); !sameDir && !strings.HasPrefix(strings.ToLower(name), "draftsmith") {
		return fmt.Errorf("port %s belongs to %s, not Draftsmith", port, name)
	}
	if err := windows.TerminateProcess(h, 0); err != nil {
		return fmt.Errorf("ending process %d: %w", pid, err)
	}
	windows.WaitForSingleObject(h, 5000)
	return nil
}

// listenerPID finds the PID listening on a TCP port in `netstat -ano`
// output.
func listenerPID(out []byte, port string) uint32 {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || !strings.EqualFold(f[0], "TCP") || f[3] != "LISTENING" {
			continue
		}
		if _, p, err := net.SplitHostPort(f[1]); err != nil || p != port {
			continue
		}
		if pid, err := strconv.ParseUint(f[4], 10, 32); err == nil {
			return uint32(pid)
		}
	}
	return 0
}
