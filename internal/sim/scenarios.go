package sim

import (
	"fmt"
	"strings"
	"time"

	"github.com/rojoloco04/draftsmith/internal/liveclient"
)

// Scenarios are every run the simulator knows, in the order `draftsmith
// sim` plays them. Each starts from a fresh app.
func Scenarios() []Scenario {
	return []Scenario{
		pages(),
		lockBeforeLaner(),
		counterPick(),
		dodge(),
		blindPick(),
		gameWithoutChampSelect(),
		clientRestart(),
		opggDownAtStart(),
		opggFlaky(),
		opggSlow(),
	}
}

// Find returns the scenarios named (comma separated; "all" or "" for
// every one).
func Find(names string) ([]Scenario, error) {
	all := Scenarios()
	if names == "" || names == "all" {
		return all, nil
	}
	var out []Scenario
	for _, n := range strings.Split(names, ",") {
		n = strings.TrimSpace(n)
		found := false
		for _, s := range all {
			if s.Name == n {
				out, found = append(out, s), true
			}
		}
		if !found {
			var known []string
			for _, s := range all {
				known = append(known, s.Name)
			}
			return nil, fmt.Errorf("no scenario %q (have %s)", n, strings.Join(known, ", "))
		}
	}
	return out, nil
}

func texts(s ...string) func(*World) []string { return func(*World) []string { return s } }

// scoreboardLane is the game's spelling of a client lane.
func scoreboardLane(lane string) string {
	return map[string]string{"top": "TOP", "jungle": "JUNGLE", "middle": "MIDDLE", "bottom": "BOTTOM", "utility": "UTILITY", "": "MIDDLE"}[lane]
}

// startDraft opens the client and starts a champ select.
func startDraft(w *World, blue bool) {
	w.Client.Open()
	w.Client.ChampSelect(w.NewDraft(blue))
}

// teammates declares a champion for every other lane on my team.
func teammates(w *World, d *Draft) {
	for _, l := range Lanes {
		if l != w.Lane {
			d.Declare(l, w.Laners[l][0])
		}
	}
}

// lockTeammates locks every other lane on my team.
func lockTeammates(w *World, d *Draft) {
	for _, l := range Lanes {
		if l != w.Lane {
			d.Lock(l, w.Laners[l][0])
		}
	}
}

// enemyLaneSlot is the enemy slot scenarios put my lane opponent in.
const enemyLaneSlot = 2

// lockEnemies locks the enemies other than my lane opponent, one for
// each other lane.
func lockEnemies(w *World, d *Draft) {
	slot := 0
	for _, l := range Lanes {
		if l == w.Lane {
			continue
		}
		if slot == enemyLaneSlot {
			slot++
		}
		d.EnemyLock(slot, w.Laners[l][1])
		slot++
	}
}

func bans(w *World, d *Draft) {
	// One ban skipped on each side: the client sends champion -1.
	d.Bans([]string{w.Fillers[0], w.Fillers[1], "", w.Fillers[2], w.Fillers[3]},
		[]string{w.Fillers[4], "", w.Fillers[5], w.Fillers[6], w.Fillers[7]})
}

func inGameState(w *World, level int) GameState {
	me := Player(w.Me, w.N(w.Pool[0]), "ORDER", scoreboardLane(w.Lane))
	me.Level = level
	opp := Player("Rival#SIM", w.N(w.Enemies[0]), "CHAOS", scoreboardLane(w.Lane))
	opp.Spells.One.Name, opp.Spells.Two.Name = "Flash", "Ignite"
	return GameState{
		Me: w.Me, Level: level, Skills: map[string]int{"Q": 1, "W": 1, "E": 1},
		Items:    []liveclient.Item{{ID: 1055, Name: "Doran's Blade", Count: 1, Price: 450}, {ID: 2003, Name: "Health Potion", Count: 1, Slot: 1, Price: 50}},
		GameTime: 300, Players: []liveclient.Player{me, opp},
	}
}

// pages looks over the archive pages and the header at a few widths.
func pages() Scenario {
	tabs := texts("[tabs: Overview Matches Champions Tier list Live]")
	return Scenario{
		Name: "pages", About: "The archive pages, and the header from a wide window down to a narrow one.",
		Steps: []Step{
			{Name: "Overview, wide", Page: "/", Want: func(w *World) []string {
				return []string{"[tabs: Overview Matches Champions Tier list Live]", "Champion pool"}
			}, Height: 3000},
			{Name: "Overview at 1100px", Page: "/", Want: tabs, Width: 1100, Height: 900},
			{Name: "Overview at 900px", Page: "/", Want: tabs, Width: 900, Height: 900},
			{Name: "Overview at 520px (narrowest a headless browser renders)", Page: "/", Want: tabs, Width: 520, Height: 900},
			{Name: "Champions", Page: "/champions", Want: tabs},
			{Name: "Matches", Page: "/matches", Want: tabs},
			{Name: "Tier list", Page: "/tier-list", Want: tabs},
			{Name: "Live tab, nothing on", Page: "/live", Want: texts("Champ select In game", "Waiting for the League client")},
		},
	}
}

// lockBeforeLaner is the usual draft: I lock in before my lane opponent
// shows, then play the game through to its summary.
func lockBeforeLaner() Scenario {
	return Scenario{
		Name: "lock-before-laner", About: "Queue, a draft where I lock in before my lane opponent, the game, and its summary.",
		Steps: []Step{
			{Name: "Client open, in a lobby", Do: func(w *World) { w.Client.Open(); w.Client.Phase("Lobby") },
				Page: "/champ-select", Want: texts("In a lobby", "show up here as soon as champ select starts")},
			{Name: "In queue", Do: func(w *World) { w.Client.Phase("Matchmaking") }, Page: "/champ-select", Want: texts("In queue")},
			{Name: "Ready check", Do: func(w *World) { w.Client.Phase("ReadyCheck") }, Page: "/champ-select", Want: texts("Ready check")},
			{Name: "Champ select starts", Do: func(w *World) { w.Client.ChampSelect(w.NewDraft(true)) },
				Page: "/champ-select", Wait: 20 * time.Second,
				Want: func(w *World) []string {
					return []string{"Declaring picks", w.N(w.Top), "Est. win", "No likely lane opponent yet"}
				},
				Not: texts("Suggestions are off", "Waiting for OP.GG", "Loading")},
			{Name: "Teammates and I declare picks", Do: func(w *World) {
				w.Client.Draft(func(d *Draft) { teammates(w, d); d.DeclareMine(w.Pool[1]) })
			}, Page: "/champ-select", Want: func(w *World) []string { return []string{"Your hover", w.N(w.Pool[1]), "Your team"} }, Not: texts("Loading")},
			{Name: "Bans, one skipped on each side", Do: func(w *World) { w.Client.Draft(func(d *Draft) { bans(w, d) }) },
				Page: "/champ-select", Want: texts("Bans and picks"), Not: texts("#-1", "#-")},
			{Name: "I hover and lock my best pick", Do: func(w *World) {
				w.Client.Draft(func(d *Draft) { d.HoverMine(w.Pool[0]); d.LockMine(w.Pool[0]) })
			}, Page: "/champ-select", Want: func(w *World) []string { return []string{"Locked in", w.N(w.Pool[0]), "Runes imported", "Start"} },
				Check: func(w *World) error {
					if w.Client.Imports() < 1 {
						return fmt.Errorf("no rune page imported")
					}
					return nil
				}},
			{Name: "My lane opponent locks in after me", Do: func(w *World) {
				w.Client.Draft(func(d *Draft) { d.EnemyLock(enemyLaneSlot, w.Enemies[0]) })
			}, Page: "/champ-select", Wait: 20 * time.Second,
				// The matchup page is imported only if it differs from the
				// usual one already in the client.
				Want: func(w *World) []string { return []string{"Runes vs " + w.N(w.Enemies[0]), "Runes imported"} }},
			{Name: "Everyone locks; finalization", Do: func(w *World) {
				w.Client.Draft(func(d *Draft) { lockTeammates(w, d); lockEnemies(w, d); d.Timer("FINALIZATION", 30) })
			}, Page: "/champ-select", Want: texts("Finalizing", "Locked in")},
			{Name: "Game loading", Do: func(w *World) { w.Client.Phase("GameStart") }, Page: "/in-game",
				Want: func(w *World) []string {
					return []string{"Build vs " + w.N(w.Enemies[0]), "Lane opponent · likeliest from champ select", "Waiting for the game to load"}
				}},
			{Name: "Champ select page points to the game", Page: "/champ-select", Want: texts("are on the In game page")},
			{Name: "In game: level 3, starting items", Do: func(w *World) { w.Client.Phase("InProgress"); w.Game.Load(inGameState(w, 3)) },
				Page: "/in-game", Want: func(w *World) []string {
					return []string{"Level 3", "Your items", "Build vs " + w.N(w.Enemies[0]), w.N(w.Enemies[0]) + " has Flash + Ignite"}
				}, Not: texts("likeliest from champ select")},
			{Name: "Live tab during the game", Page: "/live", Want: texts("Level 3")},
			{Name: "Game over, waiting for Riot", Do: func(w *World) { w.Game.End(); w.Client.Phase("PreEndOfGame") },
				Page: "/in-game", Want: texts("Game over", "Waiting for Riot to publish the match")},
			{Name: "Riot publishes the game", Do: func(w *World) { w.PostGame() }, Page: "/in-game", Want: texts("Last game")},
			{Name: "Back in the lobby", Do: func(w *World) { w.Client.Phase("Lobby") }, Page: "/champ-select",
				Want: texts("In a lobby"), Not: texts("Locked in")},
			{Name: "Live tab after the game", Do: func(w *World) { w.Client.Phase("EndOfGame") }, Page: "/live", Want: texts("Last game")},
		},
	}
}

// counterPick is the draft the counters card is for: my lane opponent
// locks in while I'm still picking.
func counterPick() Scenario {
	return Scenario{
		Name: "counter-pick", About: "My lane opponent locks in first; counters and matchups must be there before I pick.",
		Steps: []Step{
			{Name: "Champ select on red side, bans done", Do: func(w *World) {
				startDraft(w, false)
				w.Client.Draft(func(d *Draft) { teammates(w, d); bans(w, d) })
			}, Page: "/champ-select", Want: func(w *World) []string { return []string{"Bans and picks", w.N(w.Top)} }},
			{Name: "Enemy laner locks in first", Do: func(w *World) {
				w.Client.Draft(func(d *Draft) { d.EnemyLock(enemyLaneSlot, w.Enemies[0]) })
			}, Page: "/champ-select", Wait: 20 * time.Second,
				Want: func(w *World) []string {
					e := w.N(w.Enemies[0])
					return []string{"Counters to " + e, "your laner", "into " + e, "games"}
				},
				Not: texts("Loading", "OP.GG didn't answer")},
			{Name: "I hover a pick into them", Do: func(w *World) { w.Client.Draft(func(d *Draft) { d.HoverMine(w.Pool[0]) }) },
				Page: "/champ-select", Want: func(w *World) []string { return []string{"Your hover", w.N(w.Pool[0]), "into " + w.N(w.Enemies[0])} },
				Not: texts("Loading")},
			{Name: "I lock it", Do: func(w *World) { w.Client.Draft(func(d *Draft) { d.LockMine(w.Pool[0]) }) },
				Page: "/champ-select", Want: func(w *World) []string {
					return []string{"Locked in", "Runes vs " + w.N(w.Enemies[0]), "Runes imported"}
				}, Not: func(w *World) []string { return []string{"Counters to " + w.N(w.Enemies[0])} }},
		},
	}
}

// dodge leaves champ select halfway; the next one starts clean.
func dodge() Scenario {
	return Scenario{
		Name: "dodge", About: "Champ select ends early (a dodge); the next one starts with a clean board.",
		Steps: []Step{
			{Name: "Draft under way", Do: func(w *World) {
				startDraft(w, true)
				w.Client.Draft(func(d *Draft) { bans(w, d); d.EnemyLock(enemyLaneSlot, w.Enemies[0]); d.HoverMine(w.Pool[0]) })
			}, Page: "/champ-select", Want: func(w *World) []string { return []string{"Counters to " + w.N(w.Enemies[0])} }},
			{Name: "Someone dodges", Do: func(w *World) { w.Client.Phase("Lobby") }, Page: "/champ-select",
				Want: texts("In a lobby"), Not: func(w *World) []string { return []string{"Counters to"} }},
			{Name: "Next champ select", Do: func(w *World) { w.Client.ChampSelect(w.NewDraft(false)) }, Page: "/champ-select",
				Want: func(w *World) []string { return []string{"Declaring picks", w.N(w.Top)} },
				Not:  func(w *World) []string { return []string{"Counters to", "Locked in", "Your hover"} }},
		},
	}
}

// blindPick has no lanes assigned: suggestions come for my main lane.
func blindPick() Scenario {
	return Scenario{
		Name: "blind-pick", About: "A draft with no lanes assigned (blind pick): suggestions for the lane I play most.",
		Steps: []Step{
			{Name: "Blind pick", Do: func(w *World) {
				w.Client.Open()
				w.Client.ChampSelect(NewDraft("", true, w.ID))
			}, Page: "/champ-select", Want: func(w *World) []string { return []string{w.N(w.Top), "Est. win"} },
				Not: texts("No lane assigned")},
		},
	}
}

// gameWithoutChampSelect is Draftsmith starting (or the client
// reconnecting) mid-game: the in-game page works from the scoreboard.
func gameWithoutChampSelect() Scenario {
	return Scenario{
		Name: "game-without-champ-select", About: "Draftsmith first sees the game in progress (started mid-game): tips from the scoreboard alone.",
		Steps: []Step{
			{Name: "Game already running", Do: func(w *World) {
				w.Client.Open()
				w.Client.Phase("InProgress")
				w.Game.Load(inGameState(w, 6))
			}, Page: "/in-game", Wait: 20 * time.Second,
				Want: func(w *World) []string {
					return []string{"Level 6", "Lane opponent", w.N(w.Enemies[0]) + " has Flash + Ignite"}
				}},
			{Name: "Champ select page", Page: "/champ-select", Want: texts("are on the In game page")},
		},
	}
}

// clientRestart closes the League client mid-draft and reopens it.
func clientRestart() Scenario {
	return Scenario{
		Name: "client-restart", About: "The League client closes during champ select and comes back.",
		Steps: []Step{
			{Name: "Champ select", Do: func(w *World) { startDraft(w, true) }, Page: "/champ-select",
				Want: func(w *World) []string { return []string{"Declaring picks", w.N(w.Top)} }},
			{Name: "Client closes", Do: func(w *World) { w.Client.Close() }, Page: "/champ-select", Wait: 15 * time.Second,
				Want: texts("Waiting for the League client"), Not: texts("Declaring picks")},
			{Name: "Client back, still in champ select", Do: func(w *World) { startDraft(w, true) }, Page: "/champ-select", Wait: 20 * time.Second,
				Want: func(w *World) []string { return []string{"Declaring picks", w.N(w.Top)} }},
		},
	}
}

// opggDownAtStart is OP.GG unreachable when Draftsmith starts (a PC just
// booted, say). Suggestions used to stay off until the next restart.
func opggDownAtStart() Scenario {
	return Scenario{
		Name: "opgg-down-at-start", About: "OP.GG is unreachable for the first 8 seconds; suggestions must show up once it's back, without a restart.",
		Setup: func(w *World) { w.OPGG.Down(8 * time.Second) },
		Steps: []Step{
			{Name: "Champ select while OP.GG is down", Do: func(w *World) { startDraft(w, true) }, Page: "/champ-select",
				Want: texts("Waiting for OP.GG's tier list")},
			{Name: "OP.GG back: suggestions arrive", Page: "/champ-select", Wait: 45 * time.Second,
				Want: func(w *World) []string { return []string{w.N(w.Top), "Est. win"} },
				Not:  texts("Waiting for OP.GG", "Loading")},
		},
	}
}

// opggFlaky fails every third OP.GG call; what failed is fetched again.
func opggFlaky() Scenario {
	return Scenario{
		Name: "opgg-flaky", About: "Every third OP.GG call fails. Failed fetches are retried, so everything still loads.",
		Setup: func(w *World) { w.OPGG.Flaky(3) },
		Steps: []Step{
			{Name: "Draft with my lane opponent locked", Do: func(w *World) {
				startDraft(w, true)
				w.Client.Draft(func(d *Draft) {
					teammates(w, d)
					bans(w, d)
					d.EnemyLock(enemyLaneSlot, w.Enemies[0])
					d.DeclareMine(w.Pool[1])
				})
			}, Page: "/champ-select", Wait: 60 * time.Second,
				Want: func(w *World) []string {
					e := w.N(w.Enemies[0])
					return []string{"Counters to " + e, "into " + e, "Your hover", "Runes vs " + e}
				},
				Not: texts("Loading", "didn't answer")},
		},
	}
}

// opggSlow answers every OP.GG call after 3 seconds.
func opggSlow() Scenario {
	return Scenario{
		Name: "opgg-slow", About: "OP.GG takes 3 seconds per answer: the board shows what's loading, then fills in.",
		Setup: func(w *World) { w.OPGG.Delay = 3 * time.Second },
		Steps: []Step{
			{Name: "Draft starts, my lane opponent locks in", Do: func(w *World) {
				startDraft(w, true)
				w.Client.Draft(func(d *Draft) { d.EnemyLock(enemyLaneSlot, w.Enemies[0]) })
			}, Page: "/champ-select", Wait: 5 * time.Second, Want: texts("Loading")},
			{Name: "Everything in", Page: "/champ-select", Wait: 90 * time.Second,
				Want: func(w *World) []string { e := w.N(w.Enemies[0]); return []string{"Counters to " + e, "into " + e} },
				Not:  texts("Loading")},
		},
	}
}
