package lcu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The process check finds a running image by name, any case, and not a
// missing one; without the client, discovery gives up before starting
// PowerShell.
func TestProcessRunning(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if name := filepath.Base(exe); !processRunning(name) {
		t.Errorf("%s isn't running, says the snapshot", name)
	}
	if processRunning("NoSuchDraftsmithProcess.exe") {
		t.Error("a missing process is running")
	}
	if processRunning("LeagueClientUx.exe") {
		t.Skip("the League client is open")
	}
	if _, err := Discover(context.Background(), []string{t.TempDir()}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Discover without a client: %v", err)
	}
}
