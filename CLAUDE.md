# Draftsmith

## Large changes: walk through the simulator

For any large change (anything touching champ select, the in-game page, OP.GG fetching, the watcher, the header/navigation or page layout), walk through the whole simulated session before calling it done:

1. `go test ./...` (includes `TestSimScenarios`: every scenario on synthetic data).
2. `go run ./cmd/draftsmith sim --out <scratch dir>` on the real archive (a read-only copy; nothing is sent to Riot or OP.GG). Read `report.md`, then look at the screenshots of every state the change touches. Don't stop at the checks passing: look for layout breaks, wrong or stale data, loading states that never resolve, and text that overlaps.
3. If the change adds a state or flow the scenarios don't cover, add a scenario in `internal/sim/scenarios.go` (or steps to one) so the next walkthrough covers it.

Report what the walkthrough showed, including anything that looked off but wasn't fixed.

## Notes

- The app the user runs (`draftsmith.exe` in this folder) rebuilds itself from source on its next start; don't kill or restart it without asking.
- Working copies are CRLF (git autocrlf); `gofmt -l` lists untouched files for that reason alone.
- OP.GG treats a tool's own error answer ("Invalid position or champion specified") as final (`meta.ErrRefused`); only network/slow failures are retried.
