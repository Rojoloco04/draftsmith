package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRankObsAndLobby(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	e1 := []map[string]any{{"queueType": "RANKED_SOLO_5x5", "tier": "EMERALD", "rank": "IV", "leaguePoints": 50}}
	e2 := []map[string]any{{"queueType": "RANKED_SOLO_5x5", "tier": "EMERALD", "rank": "IV", "leaguePoints": 70}}
	for i, e := range []any{e1, e1, e2} {
		if err := s.AppendRankObs("p1", at.Add(time.Duration(i)*time.Hour), e); err != nil {
			t.Fatal(err)
		}
	}
	obs, err := s.RankObs("p1")
	if err != nil || len(obs) != 2 {
		t.Fatalf("log has %d lines (%v), want 2: an unchanged standing isn't repeated", len(obs), err)
	}
	if !obs[1].At.Equal(at.Add(2 * time.Hour)) {
		t.Errorf("second line at %s", obs[1].At)
	}

	live := Lobby{Fetched: at, Source: LobbyLive, Ranks: map[string][]json.RawMessage{"p1": {json.RawMessage(`{"tier":"GOLD"}`)}}}
	if err := s.PutLobby("NA1_1", live); err != nil {
		t.Fatal(err)
	}
	if err := s.PutLobby("NA1_1", Lobby{Fetched: at.Add(time.Hour), Source: LobbySync}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadLobby("NA1_1")
	if err != nil || got.Source != LobbyLive {
		t.Errorf("a live read was replaced by a later one: %+v %v", got, err)
	}
	ids, _ := s.LobbyIDs()
	if len(ids) != 1 || ids[0] != "NA1_1" || !s.HasLobby("NA1_1") {
		t.Errorf("lobby ids %v", ids)
	}

	if err := s.CacheMatch("NA1_9", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if b, err := s.CachedMatch("NA1_9"); err != nil || string(b) != "{}" {
		t.Errorf("cached match: %q %v", b, err)
	}
	if ids, _ := s.MatchIDs(); len(ids) != 0 {
		t.Error("a cached match must not show up in the archive")
	}
}
