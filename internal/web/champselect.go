package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/draft"
	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/liveclient"
	"github.com/rojoloco04/draftsmith/internal/meta"
	"github.com/rojoloco04/draftsmith/internal/scout"
)

// champSelect is what the champ select page shows. serve's watcher feeds
// it through the Server's Watch* methods; open pages follow it over
// server-sent events. Guarded by Server.mu.
type champSelect struct {
	on    bool   // a watcher feeds this server
	note  string // why there are no suggestions, if there can't be any
	phase string // the client's gameflow phase, "" without a client
	board draft.Board
	have  bool // board is the current champ select
	// game is my locked pick from the champ select that became the game
	// in progress, for its build. nil outside a game.
	game *gameView
	// live is the game's latest scoreboard read, nil outside a game.
	live *liveclient.Snapshot
	// scout is the players in the game, from the Riot API. It stays up
	// after the game until the next queue.
	scout *scout.Lobby
	// changed is closed and replaced on every change, waking every stream.
	changed chan struct{}
	// autoSig is the rune page last put in the client during this champ
	// select (runeSig), and autoMsg what became of it, for the board.
	autoSig, autoMsg string
	// postWait is set from the end of a game until it's archived (or the
	// syncs looking for it give up).
	postWait bool
}

// WatchStarted turns the champ select page on. note, if set, says why
// there will be no suggestions (the page still follows the client).
func (s *Server) WatchStarted(note string) {
	s.csUpdate(func(c *champSelect) bool {
		c.on, c.note = true, note
		return true
	})
}

// WatchPhase records the client's gameflow phase ("" when there's no
// client). Leaving champ select clears the board.
func (s *Server) WatchPhase(phase string) {
	s.csUpdate(func(c *champSelect) bool {
		if c.phase == phase {
			return false
		}
		if c.phase == lcu.PhaseChampSelect && inGame(phase) && c.have && c.board.Locked && len(c.board.Picks) > 0 {
			c.game = &gameView{Pick: c.board.Picks[0], Position: c.board.Position, Patch: c.board.Patch, Opp: laneOpponent(c.board)}
		}
		if inGame(phase) {
			c.postWait = false
		}
		if !inGame(phase) {
			c.game, c.live = nil, nil
		}
		switch phase {
		case "", "None", "Lobby", "Matchmaking", "ReadyCheck", lcu.PhaseChampSelect:
			c.scout = nil
		}
		c.phase = phase
		if phase != lcu.PhaseChampSelect {
			c.board, c.have = draft.Board{}, false
			c.autoSig, c.autoMsg = "", ""
		}
		return true
	})
}

// laneOpponent is champ select's best guess at my lane opponent: the
// champion my rune page was picked against, else the likeliest laner.
func laneOpponent(b draft.Board) draft.Champ {
	if len(b.Picks) > 0 {
		p := b.Picks[0]
		if p.RunesVs.Key != "" {
			return p.RunesVs
		}
		if len(p.Vs) > 0 {
			return p.Vs[0].Champ
		}
	}
	var best draft.Slot
	for _, sl := range b.TheirTeam {
		if sl.Key != "" && sl.Position == b.Position && sl.Odds > best.Odds {
			best = sl
		}
	}
	return best.Champ
}

// WatchBoard shows a champ select. Outside one, it only updates the game
// in progress with a late rune page or build for the champion I locked
// in; anything else for the last draft is dropped.
func (s *Server) WatchBoard(b draft.Board) {
	s.csUpdate(func(c *champSelect) bool {
		if inGame(c.phase) && c.game != nil && b.Locked && len(b.Picks) > 0 && b.Picks[0].Key == c.game.Pick.Key {
			c.game.Pick = b.Picks[0]
			return true
		}
		if c.phase != lcu.PhaseChampSelect {
			return false
		}
		c.board, c.have = b, true
		s.autoImport(c)
		return true
	})
}

// autoImport puts my locked-in champion's rune page in the client once it
// has loaded, and again if it changes (the matchup page replacing the
// usual one when my laner locks in). A page already put there, by hand or
// by this, isn't sent again, so a page I picked myself afterwards stays
// unless Draftsmith's changes. Called with s.mu held.
func (s *Server) autoImport(c *champSelect) {
	b := c.board
	if !s.autoRunes || s.importRunes == nil || !b.Locked || len(b.Picks) == 0 || b.Picks[0].RunesState != draft.RunesOK {
		return
	}
	pick := b.Picks[0]
	sig := runeSig(pick)
	if sig == c.autoSig {
		return
	}
	c.autoSig, c.autoMsg = sig, "Importing runes…"
	imp := s.importRunes
	go func() {
		s.importMu.Lock()
		defer s.importMu.Unlock()
		s.mu.Lock()
		current := s.cs.autoSig == sig
		s.mu.Unlock()
		if !current { // a newer page or champ select took over
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := imp(ctx, clientPage(pick.Runes))
		msg := "Runes imported" + runesFor(pick)
		if err != nil {
			s.log.Printf("auto rune import for %s: %v", pick.Name, err)
			msg = "Couldn't import runes: " + err.Error()
			if errors.Is(err, lcu.ErrNoRoom) {
				msg = sentence(err.Error())
			}
		} else {
			s.log.Printf("imported %s's rune page into the client%s", pick.Name, runesFor(pick))
		}
		s.csUpdate(func(c *champSelect) bool {
			if c.autoSig != sig {
				return false
			}
			if err != nil {
				c.autoSig = "" // try again on the next update
			}
			c.autoMsg = msg
			return true
		})
	}()
}

// runeSig identifies a pick's rune page, to tell whether it's changed.
func runeSig(p draft.Pick) string {
	r := p.Runes
	return fmt.Sprint(p.Key, r.PrimaryStyle, r.Primary, r.SubStyle, r.Sub, r.StatMods)
}

// runesFor is " (vs X)" for a matchup page, "" for the usual one.
func runesFor(p draft.Pick) string {
	if p.RunesVs.Name != "" {
		return " (vs " + p.RunesVs.Name + ")"
	}
	return ""
}

// clientPage is OP.GG's rune page as the client takes it.
func clientPage(r meta.RunePage) lcu.RunePage {
	page := lcu.RunePage{PrimaryStyle: r.PrimaryStyle, SubStyle: r.SubStyle}
	page.Perks = append(append(append(page.Perks, r.Primary...), r.Sub...), r.StatMods...)
	return page
}

// WatchLive records my champion's state in the game in progress, or why
// it can't be read (liveclient.ErrNotReady while the game loads).
func (s *Server) WatchLive(snap liveclient.Snapshot, err error) {
	s.csUpdate(func(c *champSelect) bool {
		if err == nil {
			c.live = &snap
		}
		if c.game == nil {
			return err == nil
		}
		if err != nil {
			c.game.Live, c.game.LiveErr = nil, err
		} else {
			c.game.Live, c.game.LiveErr = &snap, nil
		}
		return true
	})
}

// RuneImporter puts a rune page in the League client.
type RuneImporter func(ctx context.Context, page lcu.RunePage) error

// SetRuneImporter turns on the Import button on rune pages and, with auto,
// importing my locked-in champion's page by itself.
func (s *Server) SetRuneImporter(f RuneImporter, auto bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.importRunes, s.autoRunes = f, auto
}

// importRunesHeader must be on import requests. A page on another site
// can't send a custom header here without a CORS preflight, which this
// server never answers, so only the dashboard can import.
const importRunesHeader = "X-Draftsmith"

// importRunesHandler puts the rune page shown for one champion (form value
// champ, its Riot key) in the client, when I press Import.
func (s *Server) importRunesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(importRunesHeader) != "import" {
		http.Error(w, "import from the dashboard", http.StatusForbidden)
		return
	}
	key := r.FormValue("champ")
	s.mu.Lock()
	imp := s.importRunes
	var pick *draft.Pick
	if s.cs.game != nil && s.cs.game.Pick.Key == key {
		p := s.cs.game.Pick
		pick = &p
	}
	for _, p := range s.cs.board.Picks {
		if pick == nil && p.Key == key {
			p := p
			pick = &p
		}
	}
	s.mu.Unlock()
	switch {
	case imp == nil:
		http.Error(w, "Rune import needs draftsmith running on the PC League runs on, without --no-watch.", http.StatusConflict)
		return
	case pick == nil || pick.RunesState != draft.RunesOK:
		http.Error(w, "That rune page isn't on the board any more.", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	s.importMu.Lock()
	err := imp(ctx, clientPage(pick.Runes))
	s.importMu.Unlock()
	if err != nil {
		s.log.Printf("rune import for %s: %v", pick.Name, err)
		msg := "Couldn't import: " + err.Error()
		if errors.Is(err, lcu.ErrNoRoom) {
			msg = sentence(err.Error())
		}
		http.Error(w, msg, http.StatusBadGateway)
		return
	}
	s.log.Printf("imported %s's rune page into the client", pick.Name)
	// Auto import leaves this page alone from here, and the board stops
	// naming an earlier one.
	sig := runeSig(*pick)
	s.csUpdate(func(c *champSelect) bool {
		if c.autoSig == sig && c.autoMsg == "" {
			return false
		}
		c.autoSig, c.autoMsg = sig, ""
		return true
	})
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, "Imported")
}

// csUpdate applies f and, if it reports a change, wakes every stream.
func (s *Server) csUpdate(f func(*champSelect) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !f(&s.cs) {
		return
	}
	if s.cs.changed != nil {
		close(s.cs.changed)
	}
	s.cs.changed = make(chan struct{})
}

// gameView is the game in progress: the pick I locked in, with its build,
// and my champion's state from the game when it can be read.
type gameView struct {
	Pick     draft.Pick
	Position string
	Patch    string
	// Opp is champ select's guess at my lane opponent, zero if none.
	Opp     draft.Champ
	Live    *liveclient.Snapshot
	LiveErr error
	// Build is Pick's build laid out against Live, filled in by
	// csSnapshot.
	Build gameBuild
}

// inGame reports whether a gameflow phase is a game loading or running.
func inGame(phase string) bool {
	switch phase {
	case "GameStart", "InProgress", "Reconnect":
		return true
	}
	return false
}

// csView is the champ select as the "board" template draws it.
type csView struct {
	On    bool
	Note  string
	Phase string
	Have  bool
	Board draft.Board
	// Game is set during a game that started from a champ select seen here.
	Game *gameView
	// Left is the countdown at render time, in ms (0 for none). The page
	// counts it down itself between updates.
	Left int64
	// CanImport shows the Import button on rune pages; AutoRunes says
	// what auto import did with the locked-in page ("" for nothing yet).
	CanImport bool
	AutoRunes string
	// Scout is everyone in the game in progress; Live the scoreboard;
	// Lanes each lane's item gold; Bench my CS against my usual.
	Scout *scout.Lobby
	Live  *liveclient.Snapshot
	Lanes []laneGold
	Bench *benchView
	// Patch is the game's patch, for icons (my latest game's when the
	// game's own isn't known).
	Patch      string
	ScoutTeams []scoutTeam
	// Tips are about my lane opponent in the game in progress.
	Tips *laneTips
	// After a game: PostWait while it isn't archived yet, then PostID
	// and, on the in-game page, Post its summary.
	PostWait bool
	PostID   string
	Post     *matchData
}

// InGame reports whether a game is loading or running.
func (v csView) InGame() bool { return v.On && inGame(v.Phase) }

// GamePosition is my lane in the game in progress, in OP.GG's spelling:
// from champ select, else from the scoreboard.
func (v csView) GamePosition() string {
	if v.Game != nil && v.Game.Position != "" {
		return v.Game.Position
	}
	if v.Live != nil {
		if me := v.Live.Mine(); me != nil {
			return meta.Position(me.Position)
		}
	}
	return ""
}

// csSnapshot returns the current view and a channel closed on the next
// change.
func (s *Server) csSnapshot() (csView, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cs.changed == nil {
		s.cs.changed = make(chan struct{})
	}
	c := s.cs
	v := csView{On: c.on, Note: c.note, Phase: c.phase, Have: c.have, Board: c.board, CanImport: s.importRunes != nil, AutoRunes: c.autoMsg,
		PostWait: c.postWait && !inGame(c.phase), PostID: s.post.ID}
	patch := ""
	if c.game != nil {
		g := *c.game
		g.Build = newGameBuild(g.Pick.Build, g.Patch, g.Live)
		v.Game = &g
		patch = g.Patch
	}
	if c.scout != nil {
		l := *c.scout
		v.Scout = &l
		v.ScoutTeams = newScoutTeams(&l)
	}
	if c.live != nil && inGame(c.phase) {
		v.Live = c.live
	}
	v.Patch = patch
	if !c.board.Ends.IsZero() {
		v.Left = max(0, time.Until(c.board.Ends).Milliseconds())
	}
	return v, c.changed
}

// livePage is the header's Live tab: the in-game page during a game and
// right after one, the champ select page otherwise.
func (s *Server) livePage(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	phase, post := s.cs.phase, s.cs.postWait || (s.post.ID != "" && endPhase(s.cs.phase))
	s.mu.Unlock()
	to := "/champ-select"
	if inGame(phase) || post {
		to = "/in-game"
	}
	http.Redirect(w, r, to, http.StatusFound)
}

// endPhase is the client's screens after a game.
func endPhase(p string) bool {
	switch p {
	case "PreEndOfGame", "EndOfGame", "WaitingForStats":
		return true
	}
	return false
}

func (s *Server) champSelectPage(w http.ResponseWriter, r *http.Request) {
	v, _ := s.csSnapshot()
	s.render(w, r, "champselect", "", struct {
		Base
		CS csView
	}{s.base(r, "Champ select", "champ-select"), v})
}

// inGamePage is the game in progress (build, lane tips, lobby) and, once
// it's over and archived, its summary.
func (s *Server) inGamePage(w http.ResponseWriter, r *http.Request) {
	v, _ := s.csSnapshot()
	s.enrichGame(r.Context(), &v, true)
	s.render(w, r, "ingame", "", struct {
		Base
		CS csView
	}{s.base(r, "In game", "in-game"), v})
}

// enrichGame fills what the game views need beyond the snapshot: the
// scoreboard extras, the lane tips and, with post, the last game's
// summary once it's archived.
func (s *Server) enrichGame(ctx context.Context, v *csView, post bool) {
	if v.InGame() {
		s.enrichLive(ctx, v)
		v.Tips = s.laneTipsFor(v)
		return
	}
	if post && v.PostID != "" && !v.PostWait {
		if d, err := s.matchSummary(ctx, v.PostID); err == nil {
			v.Post = &d
		} else if !errors.Is(err, db.ErrNotFound) {
			s.log.Printf("post-game summary %s: %v", v.PostID, err)
		}
	}
}

// csKeepAlive is how often an idle event stream gets a comment, so
// proxies and the browser don't give up on it.
const csKeepAlive = 20 * time.Second

func (s *Server) champSelectEvents(w http.ResponseWriter, r *http.Request) {
	s.streamView(w, r, "champselect", "board", func(context.Context, *csView) {})
}

func (s *Server) inGameEvents(w http.ResponseWriter, r *http.Request) {
	s.streamView(w, r, "ingame", "game", func(ctx context.Context, v *csView) { s.enrichGame(ctx, v, true) })
}

// streamView streams one page's live part as server-sent "board" events,
// each carrying the fragment block renders: once on connect, then on
// every change. It ends when the client disconnects or the server shuts
// down.
func (s *Server) streamView(w http.ResponseWriter, r *http.Request, page, block string, enrich func(context.Context, *csView)) {
	rc := http.NewResponseController(w)
	// The server's write timeout is for pages; a stream stays open.
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && err != http.ErrNotSupported {
		s.log.Printf("%s stream: %v", page, err)
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	keep := time.NewTicker(csKeepAlive)
	defer keep.Stop()
	var buf bytes.Buffer
	for {
		v, changed := s.csSnapshot()
		enrich(r.Context(), &v)
		buf.Reset()
		if err := s.pages[page].ExecuteTemplate(&buf, block, v); err != nil {
			s.log.Printf("render %s/%s: %v", page, block, err)
			return
		}
		if err := writeEvent(w, "board", buf.String()); err != nil {
			return
		}
		if rc.Flush() != nil {
			return
		}
	wait:
		for {
			select {
			case <-r.Context().Done():
				return
			case <-changed:
				break wait
			case <-keep.C:
				if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil || rc.Flush() != nil {
					return
				}
			}
		}
	}
}

// writeEvent writes one server-sent event; each line of data becomes a
// data: field, which the browser joins back with newlines.
func writeEvent(w http.ResponseWriter, event, data string) error {
	var b strings.Builder
	b.WriteString("event: " + event + "\n")
	for _, line := range strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n") {
		b.WriteString("data: " + line + "\n")
	}
	b.WriteString("\n")
	_, err := fmt.Fprint(w, b.String())
	return err
}

// clientPhase describes the client's gameflow phase for the waiting card.
func clientPhase(p string) string {
	switch p {
	case "":
		return "Waiting for the League client"
	case "None":
		return "Client open"
	case "Lobby":
		return "In a lobby"
	case "Matchmaking":
		return "In queue"
	case "ReadyCheck":
		return "Ready check"
	case lcu.PhaseChampSelect:
		return "Champ select"
	case "GameStart", "InProgress", "Reconnect":
		return "In game"
	case "WaitingForStats", "PreEndOfGame", "EndOfGame":
		return "Post game"
	}
	return p
}

// champSelectPhase names a champ select timer phase.
func champSelectPhase(p string) string {
	switch p {
	case "PLANNING":
		return "Declaring picks"
	case "BAN_PICK":
		return "Bans and picks"
	case "FINALIZATION":
		return "Finalizing"
	case "GAME_STARTING":
		return "Game starting"
	}
	return "Champ select"
}
