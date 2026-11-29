package web

import (
	"strings"
	"testing"

	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/liveclient"
	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/scout"
)

// In a game, the champ select page lists everyone in it with their rank,
// form and tags, and each lane's item gold from the scoreboard.
func TestScoutCard(t *testing.T) {
	srv, ts := newTestApp(t, nil)
	srv.WatchStarted("")
	srv.WatchPhase("InProgress")

	srv.WatchScout(scout.Lobby{Stage: scout.StageFinding})
	_, body := get(t, ts, "/champ-select")
	expect(t, body, "Looking for your game")

	l := scout.Lobby{MatchID: "NA1_1", Queue: riot.QueueSoloDuo, Stage: scout.StageHistory, HistoryRounds: 4, Players: []scout.Player{
		{PUUID: "me", RiotID: "Me#NA1", Ally: true, Me: true, Champion: "Ahri", RanksRead: true,
			Entries: []riot.LeagueEntry{{QueueType: "RANKED_SOLO_5x5", Tier: "EMERALD", Rank: "II", LeaguePoints: 40, Wins: 30, Losses: 25}},
			Mastery: &riot.Mastery{ChampionLevel: 7, ChampionPoints: 312000}, Recent: 4, RecentWins: 3, ChampGames: 3, ChampWins: 2},
		{PUUID: "p2", RiotID: "Friend#NA1", Ally: true, Champion: "LeeSin", RanksRead: true, Premade: 1, With: []string{"Other"},
			Tags: []scout.Tag{{Text: "Premade", Kind: "info", Tip: "Queued with Other"}}},
		{PUUID: "p6", RiotID: "Rival#EUW", Champion: "Zed", RanksRead: true, NoMastery: true, MasteryRead: true,
			Tags: []scout.Tag{{Text: "First time", Kind: "bad", Tip: "Has never played Zed"}}},
	}}
	srv.WatchScout(l)
	srv.WatchLive(liveclient.Snapshot{Me: "Me#NA1", GameTime: 30, Players: []liveclient.Player{
		{RiotID: "Me#NA1", Champion: "Ahri", Team: "ORDER", Position: "MIDDLE", Items: []liveclient.Item{{ID: 1056, Count: 1, Price: 400}}},
		{RiotID: "Rival#EUW", Champion: "Zed", Team: "CHAOS", Position: "MIDDLE", Items: []liveclient.Item{{ID: 1036, Count: 1, Price: 350}}},
	}}, nil)
	_, body = get(t, ts, "/champ-select")
	expect(t, body, "Reading recent games (4 of 10 each)", ">Friend<", ">Rival<", "Your team", "Enemy team", "Avg E2",
		"M7 · 312k", `class="stag bad"`, "First time", "Unranked", "2-1", "3-1", "Item gold by lane", ">&#43;50<")
	if strings.Contains(body, `"me"`) || strings.Contains(body, "p6") {
		t.Error("PUUIDs reached the page")
	}

	// Back in the queue, the lobby goes.
	srv.WatchPhase(lcu.PhaseChampSelect)
	_, body = get(t, ts, "/champ-select")
	if strings.Contains(body, "Rival") {
		t.Error("the last game's lobby stayed into the next champ select")
	}
}
