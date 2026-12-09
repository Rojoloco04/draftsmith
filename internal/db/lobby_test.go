package db

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/fixture"
	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/store"
)

func solo(tier, div string, lp, w, l int) []riot.LeagueEntry {
	return []riot.LeagueEntry{{QueueType: QueueSolo, Tier: tier, Rank: div, LeaguePoints: lp, Wins: w, Losses: l}}
}

func TestLPPerGame(t *testing.T) {
	ctx := context.Background()
	d, s := setup(t)
	// specs(): one 30-minute game a day at 20:00 UTC from March 1. Games
	// 1 and 2 (March 2 and 3) are wins, game 3 a loss, then 4 and 5 wins.
	day := func(n, hour int) time.Time { return time.Date(2026, 3, 1+n, hour, 0, 0, 0, time.UTC) }
	for _, o := range []struct {
		at time.Time
		e  []riot.LeagueEntry
	}{
		{day(1, 19), solo("EMERALD", "IV", 85, 10, 10)},
		{day(1, 21), solo("EMERALD", "III", 7, 11, 10)},  // game 1: +22 across a promotion
		{day(2, 21), solo("EMERALD", "III", 30, 12, 10)}, // game 2: +23
		{day(3, 19), solo("EMERALD", "III", 30, 12, 10)}, // unchanged: not logged again
		{day(3, 21), solo("EMERALD", "III", 11, 12, 11)}, // game 3: -19
		{day(5, 21), solo("EMERALD", "III", 50, 14, 11)}, // games 4 and 5: two games, can't split
	} {
		if err := s.AppendRankObs(fixture.MePUUID, o.at, o.e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Index(ctx, s, me); err != nil {
		t.Fatal(err)
	}
	lps, err := d.GameLPs(ctx, []string{"NA1_101", "NA1_102", "NA1_103", "NA1_104", "NA1_105"})
	if err != nil {
		t.Fatal(err)
	}
	if got := lps["NA1_101"]; got.Delta != 22 || got.Tier != "EMERALD" || got.Division != "III" || got.LP != 7 {
		t.Errorf("game 1: %+v, want +22 to Emerald III 7", got)
	}
	if got := lps["NA1_102"]; got.Delta != 23 {
		t.Errorf("game 2: %+v, want +23", got)
	}
	if got := lps["NA1_103"]; got.Delta != -19 {
		t.Errorf("game 3: %+v, want -19", got)
	}
	if _, ok := lps["NA1_105"]; ok {
		t.Error("two games between readings can't be told apart")
	}
	if len(lps) != 3 {
		t.Errorf("LP for %d games, want 3: %v", len(lps), lps)
	}
}

func TestLobbyRanksAndMates(t *testing.T) {
	ctx := context.Background()
	d, s := setup(t)
	raw := func(e []riot.LeagueEntry) []json.RawMessage {
		var out []json.RawMessage
		for _, x := range e {
			b, _ := json.Marshal(x)
			out = append(out, b)
		}
		return out
	}
	l := store.Lobby{Fetched: time.Date(2026, 3, 2, 20, 0, 0, 0, time.UTC), Source: store.LobbyLive, Ranks: map[string][]json.RawMessage{
		fixture.MePUUID: raw(solo("EMERALD", "IV", 50, 10, 10)),
		"p6":            raw(solo("PLATINUM", "I", 50, 30, 20)),
		"p7":            raw(solo("DIAMOND", "IV", 10, 5, 5)),
		"p8":            nil, // unranked
	}}
	if err := s.PutLobby("NA1_101", l); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Index(ctx, s, me); err != nil {
		t.Fatal(err)
	}
	lob, err := d.LobbyOf(ctx, "NA1_101")
	if err != nil || lob == nil {
		t.Fatalf("lobby: %v %v", lob, err)
	}
	// Emerald IV 50 (2050) + Platinum I 50 (1950) + Diamond IV 10 (2410):
	// mean 2137, Emerald III.
	if lob.Avg.Tier != "EMERALD" || lob.Avg.Division != "III" || lob.Avg.N != 3 || lob.Source != store.LobbyLive {
		t.Errorf("average %+v from %s", lob.Avg, lob.Source)
	}
	if r := lob.Ranks["p6"]; r.Short() != "P1" || r.Wins != 30 {
		t.Errorf("p6 rank %+v", r)
	}
	avgs, err := d.LobbyAverages(ctx, []string{"NA1_101", "NA1_102"})
	if err != nil || len(avgs) != 1 || avgs["NA1_101"].Short() != "E3" {
		t.Errorf("averages %v %v", avgs, err)
	}
	missing, err := d.GamesWithoutLobby(ctx)
	if err != nil || len(missing) != 12 { // 11 synthetic games + the real one, less NA1_101
		t.Errorf("%d games without a lobby (%v), want 12", len(missing), err)
	}

	mates, err := d.Mates(ctx, "", me, 2)
	if err != nil {
		t.Fatal(err)
	}
	// p1-p10 minus my slot (MIDDLE, p3) are in all 11 synthetic non-remake games.
	if len(mates) != 9 {
		t.Fatalf("%d mates, want 9", len(mates))
	}
	for _, m := range mates {
		if m.Games != 11 {
			t.Errorf("%s: %d games, want 11", m.PUUID, m.Games)
		}
		if m.PUUID == "p1" && (m.WithGames != 11 || m.VsGames != 0) {
			t.Errorf("p1 is always on my team: %+v", m)
		}
		if m.PUUID == "p6" && (m.VsGames != 11 || m.VsWins == 0) {
			t.Errorf("p6 is always against me: %+v", m)
		}
	}
}

func TestLPGamesBackToBack(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)
	g := func(id string, start time.Time) analysis.Game {
		return analysis.Game{MatchID: id, Start: start, Minutes: 30, Queue: riot.QueueSoloDuo}
	}
	// Two games back to back, each read seconds after it ended.
	a, b := g("a", t0), g("b", t0.Add(35*time.Minute))
	games := []analysis.Game{a, b}
	readA, readB := t0.Add(30*time.Minute+5*time.Second), t0.Add(65*time.Minute+5*time.Second)
	if hit := lpGames(games, QueueSolo, readA, readB); len(hit) != 1 || hit[0].MatchID != "b" {
		t.Errorf("game read just before the first reading counted again: %v", hit)
	}
	// The first reading came a minute after a ended but league-v4 hadn't
	// caught up, and nothing ended after it: a is the game.
	if hit := lpGames([]analysis.Game{a}, QueueSolo, t0.Add(31*time.Minute), t0.Add(90*time.Minute)); len(hit) != 1 || hit[0].MatchID != "a" {
		t.Errorf("lagged reading: %v", hit)
	}
	if hit := lpGames(games, QueueFlex, readA, readB); len(hit) != 0 {
		t.Errorf("other queue: %v", hit)
	}
}

func TestLPSpan(t *testing.T) {
	ctx := context.Background()
	d, s := setup(t)
	day := func(n, hour int) time.Time { return time.Date(2026, 3, 1+n, hour, 0, 0, 0, time.UTC) }
	for _, o := range []struct {
		at time.Time
		e  []riot.LeagueEntry
	}{
		{day(1, 19), solo("EMERALD", "IV", 85, 10, 10)},
		{day(1, 21), solo("EMERALD", "III", 7, 11, 10)},
		{day(5, 21), solo("EMERALD", "III", 50, 14, 11)},
	} {
		if err := s.AppendRankObs(fixture.MePUUID, o.at, o.e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Index(ctx, s, me); err != nil {
		t.Fatal(err)
	}
	if delta, ok, err := d.LPSpan(ctx, fixture.MePUUID, QueueSolo, day(1, 20), 5); err != nil || !ok || delta != 65 {
		t.Errorf("span over 5 games: %d %v %v, want +65", delta, ok, err)
	}
	if _, ok, _ := d.LPSpan(ctx, fixture.MePUUID, QueueSolo, day(1, 20), 4); ok {
		t.Error("readings 5 games apart don't cover 4")
	}
	if _, ok, _ := d.LPSpan(ctx, fixture.MePUUID, QueueSolo, day(0, 0), 1); ok {
		t.Error("no reading before the session")
	}
}
