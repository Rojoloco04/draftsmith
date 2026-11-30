package web

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/liveclient"
	"github.com/rojoloco04/draftsmith/internal/scout"
)

// The objective marks sit where the gold chart puts the same minute, not
// across the card's full width, and marks that would overlap stack.
func TestObjectiveStripLinesUpWithChart(t *testing.T) {
	tl := analysis.Timeline{Teams: []analysis.TeamFrame{{Minute: 0}, {Minute: 15, BlueGold: 3000}, {Minute: 30, BlueGold: 5000}}}
	c, ok := teamGoldChart(tl, 100)
	if !ok {
		t.Fatal("no chart")
	}
	tl.Objectives = []analysis.Objective{
		{Ms: 0, TeamID: 100, Kind: "grubs"},
		{Ms: 15 * 60000, TeamID: 100, Kind: "tower"},
		{Ms: 15*60000 + 5000, TeamID: 200, Kind: "tower"}, // seconds later: stacks
		{Ms: 30 * 60000, TeamID: 200, Kind: "baron"},
	}
	o := objectiveStrip(tl, 100, c.XPercent)
	f, _ := c.frame()
	left := f.padL / float64(f.w) * 100
	right := (f.padL + f.plotW) / float64(f.w) * 100
	if m := o.Marks[0]; math.Abs(m.Left-left) > 0.01 {
		t.Errorf("minute 0 at %.2f%%, the plot starts at %.2f%%", m.Left, left)
	}
	if m := o.Marks[3]; math.Abs(m.Left-right) > 0.01 {
		t.Errorf("the last minute at %.2f%%, the plot ends at %.2f%%", m.Left, right)
	}
	if o.Marks[1].Row != 0 || o.Marks[2].Row != 1 || o.Marks[3].Row != 0 {
		t.Errorf("rows %d %d %d, want 0 1 0", o.Marks[1].Row, o.Marks[2].Row, o.Marks[3].Row)
	}
	if o.Rows != 2 || o.Height() != 46 {
		t.Errorf("rows %d height %d", o.Rows, o.Height())
	}
}

func TestMateLabel(t *testing.T) {
	for _, c := range []struct {
		m    db.Mate
		want string
	}{
		{db.Mate{Games: 3, WithGames: 3}, "3 games together"},
		{db.Mate{Games: 2, VsGames: 2}, "2 games against"},
		{db.Mate{Games: 4, WithGames: 1, VsGames: 3}, "4 games with me"},
	} {
		if got := (playerView{Mate: &c.m}).MateLabel(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.m, got, c.want)
		}
	}
}

// Premade groups are numbered within each team, so the enemy's groups get
// the same two marker colors as mine.
func TestScoutGroupsPerTeam(t *testing.T) {
	l := scout.Lobby{Players: []scout.Player{
		{Ally: true, Premade: 1}, {Ally: true, Premade: 1},
		{Ally: false, Premade: 2}, {Ally: false, Premade: 2}, {Ally: false, Premade: 3}, {Ally: false, Premade: 3}, {Ally: false},
	}}
	teams := newScoutTeams(&l)
	var got []int
	for _, p := range teams[1].Players {
		got = append(got, p.Group)
	}
	if want := []int{1, 1, 2, 2, 0}; !slices.Equal(got, want) {
		t.Errorf("enemy groups %v, want %v", got, want)
	}
	if teams[0].Players[0].Group != 1 {
		t.Errorf("my group %d", teams[0].Players[0].Group)
	}
}

func TestChampKey(t *testing.T) {
	for name, want := range map[string]string{"Kai'Sa": "Kaisa", "Wukong": "MonkeyKing", "Dr. Mundo": "DrMundo", "Ahri": "Ahri", "Nunu & Willump": "Nunu"} {
		if got := champKey(name); got != want {
			t.Errorf("champKey(%q) = %q, want %q", name, got, want)
		}
	}
}

// Without scouting (no API key), a game still shows the lanes' item gold
// from the scoreboard.
func TestLiveExtrasWithoutScout(t *testing.T) {
	srv, ts := newTestApp(t, nil)
	srv.WatchStarted("")
	srv.WatchPhase("InProgress")
	srv.WatchLive(liveclient.Snapshot{Me: "Me#NA1", GameTime: 30, Players: []liveclient.Player{
		{RiotID: "Me#NA1", Champion: "Ahri", Team: "ORDER", Position: "MIDDLE", Items: []liveclient.Item{{ID: 1056, Count: 1, Price: 400}}},
		{RiotID: "Rival#EUW", Champion: "Zed", Team: "CHAOS", Position: "MIDDLE", Items: []liveclient.Item{{ID: 1036, Count: 1, Price: 350}}},
	}}, nil)
	_, body := get(t, ts, "/champ-select")
	expect(t, body, "This game", "Item gold by lane", ">&#43;50<")
	if strings.Contains(body, "Your team</h3>") {
		t.Error("an empty lobby showed without scouting")
	}
}

// /updates says when a draft or game is on, so the champ select page
// doesn't leave it for the last game's summary.
func TestUpdatesBusy(t *testing.T) {
	srv, ts := newTestApp(t, nil)
	srv.SetPostGame("NA1_9")
	srv.DataChanged()
	for _, c := range []struct {
		phase string
		busy  bool
	}{{"EndOfGame", false}, {lcu.PhaseChampSelect, true}, {"InProgress", true}, {"Lobby", false}} {
		srv.WatchPhase(c.phase)
		_, body := get(t, ts, "/updates")
		var u updates
		if err := json.Unmarshal([]byte(body), &u); err != nil {
			t.Fatal(err)
		}
		if u.Busy != c.busy || u.Post.ID != "NA1_9" || u.Post.Ms == 0 || u.Data == 0 {
			t.Errorf("%s: %+v", c.phase, u)
		}
	}
}
