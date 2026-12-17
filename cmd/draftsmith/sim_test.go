package main

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rojoloco04/draftsmith/internal/draft"
	"github.com/rojoloco04/draftsmith/internal/sim"
)

// Every simulator scenario, on the synthetic archive: queue, drafts,
// the game and its summary, the client restarting, OP.GG down, flaky
// and slow. A failing step names what its page was missing.
func TestSimScenarios(t *testing.T) {
	if testing.Short() {
		t.Skip("plays every scenario through a running app")
	}
	retry, load := draft.RetryEvery, draft.LoadRetry
	draft.RetryEvery, draft.LoadRetry = time.Second, 500*time.Millisecond
	defer func() { draft.RetryEvery, draft.LoadRetry = retry, load }()

	ctx := context.Background()
	dir := t.TempDir()
	src := simSource{synthetic: true, testdata: filepath.Join("..", "..", "internal", "opgg", "testdata")}
	pristine := filepath.Join(dir, "data")
	bodies, err := src.prepare(ctx, pristine)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range sim.Scenarios() {
		t.Run(sc.Name, func(t *testing.T) {
			res, err := runScenario(ctx, sc, simSetup{
				pristine: pristine, dir: filepath.Join(dir, sc.Name), bodies: bodies, theme: "dark",
				delay: 20 * time.Millisecond, synthetic: true, logger: log.New(simLog(t), "", log.Lmicroseconds),
			}, sim.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res {
				if !r.OK {
					t.Errorf("%s: %v\npage: %s", r.Step, r.Problems, r.Text)
				}
			}
		})
	}
}

// simLog is where a scenario's app logs: DRAFTSMITH_SIM_LOG names a file
// to keep them in; otherwise they're dropped.
func simLog(t *testing.T) io.Writer {
	p := os.Getenv("DRAFTSMITH_SIM_LOG")
	if p == "" {
		return io.Discard
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
