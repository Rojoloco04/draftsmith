// Package sim fakes everything Draftsmith talks to while you play (the
// League client, the game's Live Client Data API and OP.GG) so the real
// dashboard can be driven through a whole session from a script: queue,
// champ select, the game, the post-game summary. Scenarios say what each
// step should show; the runner checks the live pages and can screenshot
// them. `draftsmith sim` runs it against a copy of your archive, and the
// tests run it on synthetic data.
package sim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/watch"
)

// Client is a fake League client: its gameflow phase and champ select
// session are whatever the scenario last set. It implements watch.Client.
type Client struct {
	mu      sync.Mutex
	open    bool
	phase   string
	draft   *Draft
	imports []lcu.RunePage
	// ImportErr, if set, fails rune imports (a full page book).
	ImportErr error
}

// NewClient returns a closed client.
func NewClient() *Client { return &Client{} }

// Discover finds the client while it's open.
func (c *Client) Discover(context.Context) (lcu.Credentials, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.open {
		return lcu.Credentials{}, lcu.ErrNotRunning
	}
	return lcu.Credentials{Port: 1, Password: "sim", Source: "simulation"}, nil
}

// Connect hands back the client itself.
func (c *Client) Connect(lcu.Credentials) watch.Client { return c }

// GameflowPhase is the phase set last; it fails once the client closes.
func (c *Client) GameflowPhase(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.open {
		return "", errors.New("sim: client closed")
	}
	return c.phase, nil
}

// ChampSelectSession is the current draft, during champ select.
func (c *Client) ChampSelectSession(context.Context) (lcu.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.open || c.phase != lcu.PhaseChampSelect || c.draft == nil {
		return lcu.Session{}, fmt.Errorf("sim: no champ select (phase %q)", c.phase)
	}
	return c.draft.session(), nil
}

// ImportRunes records a rune page put in the client.
func (c *Client) ImportRunes(_ context.Context, page lcu.RunePage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ImportErr != nil {
		return c.ImportErr
	}
	c.imports = append(c.imports, page)
	return nil
}

// Imports is how many rune pages were imported so far.
func (c *Client) Imports() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.imports)
}

// Open starts the client (in the "None" phase: open, no lobby).
func (c *Client) Open() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open = true
	if c.phase == "" {
		c.phase = "None"
	}
}

// Close quits the client.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open, c.phase = false, ""
}

// Phase moves the client to a gameflow phase.
func (c *Client) Phase(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.phase = p
}

// ChampSelect starts a new champ select with d as its draft.
func (c *Client) ChampSelect(d *Draft) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.draft, c.phase = d, lcu.PhaseChampSelect
}

// Draft changes the current draft.
func (c *Client) Draft(f func(d *Draft)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.draft != nil {
		f(c.draft)
	}
}

// Draft builds a ranked champ select session step by step. My team is in
// lane order (top to support) on the cells after the enemy's when I'm on
// red side; enemies have no lanes, as in the real client.
type Draft struct {
	s  lcu.Session
	id func(key string) int
}

// Lanes are the client's assignedPosition values in lane order.
var Lanes = []string{"top", "jungle", "middle", "bottom", "utility"}

// NewDraft starts a draft in the planning phase where I play lane (the
// client's spelling, "" for blind pick), on blue side or red. id turns a
// Riot key into a champion id.
func NewDraft(lane string, blue bool, id func(string) int) *Draft {
	d := &Draft{id: id}
	mine, theirs := 0, 5
	if !blue {
		mine, theirs = 5, 0
	}
	for i, l := range Lanes {
		pos := l
		if lane == "" {
			pos = "" // blind pick: no lanes
		}
		m := lcu.Member{CellID: mine + i, Team: 1, AssignedPosition: pos}
		if l == lane || (lane == "" && i == 2) {
			d.s.LocalPlayerCellID = m.CellID
		}
		d.s.MyTeam = append(d.s.MyTeam, m)
		d.s.TheirTeam = append(d.s.TheirTeam, lcu.Member{CellID: theirs + i, Team: 2})
	}
	d.s.QueueID = 420
	d.Timer("PLANNING", 30)
	return d
}

func (d *Draft) session() lcu.Session {
	// A deep copy: the watcher holds on to what it reads.
	b, _ := json.Marshal(d.s)
	var s lcu.Session
	json.Unmarshal(b, &s)
	return s
}

// Timer sets the timer's phase and seconds left.
func (d *Draft) Timer(phase string, seconds int) {
	d.s.Timer = lcu.Timer{Phase: phase, AdjustedTimeLeftInPhase: int64(seconds) * 1000, TotalTimeInPhase: int64(seconds) * 1000}
}

func (d *Draft) ally(lane string) *lcu.Member {
	for i := range d.s.MyTeam {
		if Lanes[i] == lane {
			return &d.s.MyTeam[i]
		}
	}
	panic("sim: no ally in lane " + lane)
}

func (d *Draft) me() *lcu.Member {
	for i := range d.s.MyTeam {
		if d.s.MyTeam[i].CellID == d.s.LocalPlayerCellID {
			return &d.s.MyTeam[i]
		}
	}
	panic("sim: no local player")
}

func (d *Draft) action(a lcu.Action) {
	a.ID = 1
	for _, t := range d.s.Actions {
		a.ID += len(t)
	}
	d.s.Actions = append(d.s.Actions, []lcu.Action{a})
}

// Declare is a teammate's (or my) pick declared in planning.
func (d *Draft) Declare(lane, key string) { d.ally(lane).ChampionPickIntent = d.id(key) }

// DeclareMine declares my own pick.
func (d *Draft) DeclareMine(key string) { d.me().ChampionPickIntent = d.id(key) }

// Bans adds both teams' bans as ranked does them: mine show at once,
// theirs after the reveal. "" is a skipped ban (champion -1).
func (d *Draft) Bans(mine, theirs []string) {
	d.Timer("BAN_PICK", 30)
	id := func(k string) int {
		if k == "" {
			return -1
		}
		return d.id(k)
	}
	for i, k := range mine {
		d.action(lcu.Action{ActorCellID: d.s.MyTeam[i%5].CellID, ChampionID: id(k), Type: "ban", Completed: true, IsAllyAction: true})
	}
	for i, k := range theirs {
		d.action(lcu.Action{ActorCellID: d.s.TheirTeam[i%5].CellID, ChampionID: id(k), Type: "ban", Completed: true})
	}
	d.action(lcu.Action{Type: "ten_bans_reveal", Completed: true})
}

// Hover is a teammate's champion during their turn, not locked yet.
func (d *Draft) Hover(lane, key string) { d.ally(lane).ChampionID = d.id(key) }

// HoverMine is my hover during my turn.
func (d *Draft) HoverMine(key string) { d.me().ChampionID = d.id(key) }

// Lock locks in a teammate.
func (d *Draft) Lock(lane, key string) {
	m := d.ally(lane)
	m.ChampionID = d.id(key)
	d.action(lcu.Action{ActorCellID: m.CellID, ChampionID: m.ChampionID, Type: "pick", Completed: true, IsAllyAction: true})
}

// LockMine locks in my champion.
func (d *Draft) LockMine(key string) {
	m := d.me()
	m.ChampionID = d.id(key)
	d.action(lcu.Action{ActorCellID: m.CellID, ChampionID: m.ChampionID, Type: "pick", Completed: true, IsAllyAction: true})
}

// EnemyLock locks in the enemy in slot i (0-4, the client's order).
func (d *Draft) EnemyLock(i int, key string) {
	m := &d.s.TheirTeam[i]
	m.ChampionID = d.id(key)
	d.action(lcu.Action{ActorCellID: m.CellID, ChampionID: m.ChampionID, Type: "pick", Completed: true})
}
