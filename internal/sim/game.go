package sim

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/rojoloco04/draftsmith/internal/liveclient"
)

// Game is a fake Live Client Data API: it serves the state the scenario
// sets, or 404 (loading screen, no game) until Load.
type Game struct {
	mu     sync.Mutex
	srv    *httptest.Server
	loaded bool
	st     GameState
}

// GameState is what the game reports.
type GameState struct {
	Me       string // my Riot ID in the game
	Level    int
	Skills   map[string]int // Q W E R points
	Items    []liveclient.Item
	GameTime float64 // seconds
	Players  []liveclient.Player
}

// NewGame starts the fake API; Close stops it.
func NewGame() *Game {
	g := &Game{}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v func(*GameState) any) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !g.loaded {
			http.Error(w, "not loaded", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v(&g.st))
	}
	mux.HandleFunc("/liveclientdata/activeplayer", func(w http.ResponseWriter, r *http.Request) {
		reply(w, func(s *GameState) any {
			ab := map[string]any{}
			for k, n := range s.Skills {
				ab[k] = map[string]int{"abilityLevel": n}
			}
			return map[string]any{"level": s.Level, "riotId": s.Me, "abilities": ab}
		})
	})
	mux.HandleFunc("/liveclientdata/playeritems", func(w http.ResponseWriter, r *http.Request) {
		reply(w, func(s *GameState) any {
			if s.Items == nil {
				return []liveclient.Item{}
			}
			return s.Items
		})
	})
	mux.HandleFunc("/liveclientdata/gamestats", func(w http.ResponseWriter, r *http.Request) {
		reply(w, func(s *GameState) any { return map[string]float64{"gameTime": s.GameTime} })
	})
	mux.HandleFunc("/liveclientdata/playerlist", func(w http.ResponseWriter, r *http.Request) {
		reply(w, func(s *GameState) any { return s.Players })
	})
	g.srv = httptest.NewServer(mux)
	return g
}

// Client reads this fake.
func (g *Game) Client() *liveclient.Client { return liveclient.NewWith(g.srv.URL, g.srv.Client()) }

// Close stops the fake API.
func (g *Game) Close() { g.srv.Close() }

// Load starts serving st (the loading screen is over).
func (g *Game) Load(st GameState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loaded, g.st = true, st
}

// Update changes the state served.
func (g *Game) Update(f func(*GameState)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f(&g.st)
}

// End stops serving (the game closed).
func (g *Game) End() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loaded, g.st = false, GameState{}
}

// Player is a scoreboard line for champion (display name) in position on
// team ORDER or CHAOS.
func Player(riotID, champion, team, position string) liveclient.Player {
	return liveclient.Player{RiotID: riotID, Champion: champion, Team: team, Position: position, Level: 1}
}
