package web

import (
	"testing"
	"time"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/db"
)

func TestCurrentSession(t *testing.T) {
	now := time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC)
	g := func(id string, start time.Time, win, remake bool) analysis.Game {
		return analysis.Game{MatchID: id, Start: start, Minutes: 30, Win: win, Remake: remake}
	}
	games := []analysis.Game{
		g("old", now.Add(-26*time.Hour), true, false),
		g("a", now.Add(-5*time.Hour), true, false),  // ends 4:30 before now
		g("b", now.Add(-4*time.Hour), false, false), // 30 min break
		g("r", now.Add(-3*time.Hour), false, true),  // a remake: skipped, no break
		g("c", now.Add(-2*time.Hour), true, false),
	}
	s := currentSession(games, now)
	if s == nil || len(s.Games) != 3 || s.Wins != 2 || s.Losses != 1 || s.Games[0].MatchID != "a" {
		t.Fatalf("session %+v", s)
	}
	s.addLP(map[string]db.GameLP{"a": {Delta: 20}, "c": {Delta: 18}})
	if s.LP != 38 || s.LPGames != 2 {
		t.Errorf("LP %d over %d games", s.LP, s.LPGames)
	}
	if currentSession(games, now.Add(13*time.Hour)) != nil {
		t.Error("a session over 12 hours old doesn't show")
	}
	if currentSession(nil, now) != nil {
		t.Error("no games, no session")
	}
}
