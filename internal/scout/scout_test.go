package scout

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/store"
)

// fakeAPI is a game where "me" (team 100, on Ahri) plays with p2 and p3,
// against p4..p6. p2 and p3 always queue together; p4 is on a 4-game win
// streak, always on Zed; p5 has never played their champion.
type fakeAPI struct {
	mu    sync.Mutex
	calls map[string]int
}

func (f *fakeAPI) count(k string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[k]++
}

var team = map[string]int{"me": 100, "p2": 100, "p3": 100, "p4": 200, "p5": 200, "p6": 200}
var champOf = map[string]int{"me": 103, "p2": 64, "p3": 99, "p4": 238, "p5": 1, "p6": 22}
var champName = map[int]string{103: "Ahri", 64: "LeeSin", 99: "Lux", 238: "Zed", 1: "Annie", 22: "Ashe"}

func (f *fakeAPI) ActiveGameOf(ctx context.Context, puuid string) (riot.ActiveGame, error) {
	f.count("spectator")
	if team[puuid] == 0 {
		return riot.ActiveGame{}, riot.ErrNotFound
	}
	g := riot.ActiveGame{GameID: 42, PlatformID: "NA1", GameQueueID: riot.QueueSoloDuo}
	for _, p := range []string{"p4", "me", "p2", "p3", "p5", "p6"} {
		ap := riot.ActivePlayer{PUUID: p, RiotID: p + "#TAG", TeamID: team[p], ChampionID: champOf[p], Spell1ID: 4, Spell2ID: 14}
		if p == "p2" {
			ap.Spell2ID = 11 // smite
		}
		g.Participants = append(g.Participants, ap)
	}
	return g, nil
}

func (f *fakeAPI) LeagueEntries(ctx context.Context, puuid string) ([]riot.LeagueEntry, error) {
	f.count("league")
	if puuid == "p6" {
		return nil, nil // unranked
	}
	return []riot.LeagueEntry{{QueueType: "RANKED_SOLO_5x5", Tier: "EMERALD", Rank: "II", LeaguePoints: 40, Wins: 40, Losses: 20}}, nil
}

func (f *fakeAPI) ChampionMastery(ctx context.Context, puuid string, id int) (riot.Mastery, error) {
	f.count("mastery")
	if puuid == "p5" {
		return riot.Mastery{}, riot.ErrNotFound
	}
	return riot.Mastery{ChampionID: id, ChampionLevel: 7, ChampionPoints: 250000}, nil
}

func (f *fakeAPI) MatchIDs(ctx context.Context, puuid string, queue, start, count int) ([]string, error) {
	f.count("ids")
	var out []string
	for i := 0; i < 5; i++ {
		out = append(out, fmt.Sprintf("%s-%d", puuid, i))
	}
	return out, nil
}

// MatchRaw builds the game "<puuid>-<i>": p2 and p3 are teammates in
// every one; p4 wins all of theirs on Zed as a jungler (position JUNGLE).
func (f *fakeAPI) MatchRaw(ctx context.Context, id string) ([]byte, error) {
	f.count("match")
	owner, _, _ := strings.Cut(id, "-")
	type part struct {
		PUUID        string `json:"puuid"`
		ChampionID   int    `json:"championId"`
		ChampionName string `json:"championName"`
		TeamID       int    `json:"teamId"`
		TeamPosition string `json:"teamPosition"`
		Win          bool   `json:"win"`
	}
	parts := []part{{PUUID: owner, ChampionID: champOf[owner], ChampionName: champName[champOf[owner]], TeamID: 100, TeamPosition: "MIDDLE", Win: owner == "p4"}}
	if owner == "p2" || owner == "p3" {
		other := map[string]string{"p2": "p3", "p3": "p2"}[owner]
		parts = append(parts, part{PUUID: other, TeamID: 100})
	}
	if owner == "p4" {
		parts[0].TeamPosition = "JUNGLE"
	}
	parts = append(parts, part{PUUID: "stranger", TeamID: 200})
	var m struct {
		Info struct {
			Participants []part `json:"participants"`
		} `json:"info"`
	}
	m.Info.Participants = parts
	return json.Marshal(m)
}

func TestRun(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{}
	var last Lobby
	var updates int
	err = Run(context.Background(), Options{
		API: api, Store: s, Mine: []string{"other-account", "me"},
		ChampKey: func(id int) string {
			if id == 103 {
				return "Ahri"
			}
			return "" // the rest come from their games
		},
		OnUpdate: func(l Lobby) { last, updates = l, updates+1 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if last.Stage != StageDone || last.MatchID != "NA1_42" || updates < 5 {
		t.Fatalf("stage %s, match %s, %d updates", last.Stage, last.MatchID, updates)
	}
	if !last.Players[0].Me || len(last.Allies()) != 3 || len(last.Enemies()) != 3 {
		t.Fatalf("me first, then my team: %+v", last.Players)
	}
	by := map[string]Player{}
	for _, p := range last.Players {
		by[p.PUUID] = p
	}
	hasTag := func(p, text string) bool {
		for _, tg := range by[p].Tags {
			if tg.Text == text {
				return true
			}
		}
		return false
	}
	if by["p4"].Champion != "Zed" || by["p4"].Streak != 5 || !hasTag("p4", "5W streak") || !hasTag("p4", "One-trick") {
		t.Errorf("p4: %+v", by["p4"])
	}
	if !hasTag("p4", "Off-role") {
		t.Error("p4 mains jungle but has no smite: off-role")
	}
	if !hasTag("p5", "First time") {
		t.Errorf("p5 never played their champion: %+v", by["p5"].Tags)
	}
	if by["p2"].Premade == 0 || by["p2"].Premade != by["p3"].Premade || by["me"].Premade != 0 {
		t.Errorf("premades: p2 %d, p3 %d, me %d", by["p2"].Premade, by["p3"].Premade, by["me"].Premade)
	}
	if !hasTag("p2", "Off-role") {
		t.Error("p2 smites but plays mid: off-role")
	}
	if r := by["p6"].Rank(last.Queue); r != nil {
		t.Errorf("p6 is unranked: %+v", r)
	}
	if tier, div, n := last.Average(true); tier != "EMERALD" || div != "II" || n != 3 {
		t.Errorf("my team's average %s %s over %d", tier, div, n)
	}

	// The standings are kept as the game's live lobby, and mine in my log.
	l, err := s.LoadLobby("NA1_42")
	if err != nil || l.Source != store.LobbyLive || len(l.Ranks) != 5 {
		t.Errorf("lobby %+v %v", l, err)
	}
	if obs, _ := s.RankObs("me"); len(obs) != 1 {
		t.Errorf("my rank log has %d lines, want 1", len(obs))
	}
	// Matches are cached outside the archive; a second run reads none.
	matches := api.calls["match"]
	if matches != 30 {
		t.Errorf("%d match reads, want 30", matches)
	}
	if err := Run(context.Background(), Options{API: api, Store: s, Mine: []string{"me"}}); err != nil {
		t.Fatal(err)
	}
	if api.calls["match"] != matches {
		t.Errorf("second run read %d matches again", api.calls["match"]-matches)
	}
	if ids, _ := s.MatchIDs(); len(ids) != 0 {
		t.Error("scouted games must not enter the archive")
	}
}
