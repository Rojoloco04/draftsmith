//go:build windows

package main

import "testing"

func TestListenerPID(t *testing.T) {
	out := []byte("\r\nActive Connections\r\n\r\n" +
		"  Proto  Local Address          Foreign Address        State           PID\r\n" +
		"  TCP    0.0.0.0:135            0.0.0.0:0              LISTENING       1180\r\n" +
		"  TCP    127.0.0.1:8080         0.0.0.0:0              LISTENING       12152\r\n" +
		"  TCP    127.0.0.1:8080         127.0.0.1:53000        ESTABLISHED     12152\r\n" +
		"  TCP    127.0.0.1:18080        0.0.0.0:0              LISTENING       99\r\n")
	if pid := listenerPID(out, "8080"); pid != 12152 {
		t.Errorf("pid %d, want 12152", pid)
	}
	if pid := listenerPID(out, "9999"); pid != 0 {
		t.Errorf("pid %d for a free port", pid)
	}
}
