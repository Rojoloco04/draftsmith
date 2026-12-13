package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/meta"
	"github.com/rojoloco04/draftsmith/internal/scout"
	"github.com/rojoloco04/draftsmith/internal/store"
	"github.com/rojoloco04/draftsmith/internal/web"
)

// postGameTries is how many syncs after a game ends look for it before
// giving up (Riot usually has it within a minute or two).
const postGameTries = 8

// postGameEvery spaces those syncs.
const postGameEvery = 45 * time.Second

// liveGames follows games from the client's phases: it scouts the lobby
// once a game is loading, and after the game, syncs until the game is
// archived and then puts its summary up.
type liveGames struct {
	ctl    *syncControl
	store  *store.Store
	db     *db.DB
	meta   *meta.Service
	srv    *web.Server
	logger *log.Logger

	mu        sync.Mutex
	phase     string
	stopScout context.CancelFunc
	champs    *champions
	matchID   string    // the game in progress, once scouting finds it
	started   time.Time // when the game started loading
	waiting   bool      // a finished game isn't archived yet
	tries     int
}

func newLiveGames(ctl *syncControl, s *store.Store, d *db.DB, m *meta.Service, srv *web.Server, logger *log.Logger) *liveGames {
	return &liveGames{ctl: ctl, store: s, db: d, meta: m, srv: srv, logger: logger}
}

// endPhases follow a game.
func endPhase(p string) bool {
	switch p {
	case "PreEndOfGame", "EndOfGame", "WaitingForStats":
		return true
	}
	return false
}

// onPhase hears every gameflow phase change.
func (lg *liveGames) onPhase(ctx context.Context, p string) {
	lg.mu.Lock()
	defer lg.mu.Unlock()
	prev := lg.phase
	lg.phase = p
	switch {
	case inGame(p) && !inGame(prev):
		lg.started = time.Now()
		lg.matchID = ""
		lg.startScout(ctx)
	case endPhase(p) && inGame(prev):
		lg.waiting, lg.tries = true, 0
		lg.srv.PostGameWaiting(true)
		lg.ctl.request()
	case p == lcu.PhaseChampSelect || p == "Lobby" || p == "Matchmaking" || p == "" || p == "None":
		if lg.stopScout != nil {
			lg.stopScout()
			lg.stopScout = nil
		}
	}
}

// startScout reads the lobby in the background. Holds lg.mu.
func (lg *liveGames) startScout(ctx context.Context) {
	if lg.stopScout != nil {
		lg.stopScout()
	}
	sy := lg.ctl.get()
	if sy == nil {
		return // no key yet
	}
	st, err := lg.store.LoadState()
	if err != nil || len(st.Accounts) == 0 {
		return
	}
	sctx, stop := context.WithCancel(ctx)
	lg.stopScout = stop
	go func() {
		champs := lg.champTable(sctx)
		err := scout.Run(sctx, scout.Options{
			API: sy.client, Store: lg.store, Mine: st.PUUIDs(), Log: lg.logger,
			ChampKey: func(id int) string {
				if champs == nil {
					return ""
				}
				return champs.byID[id].Key
			},
			OnUpdate: func(l scout.Lobby) {
				if l.MatchID != "" {
					lg.mu.Lock()
					lg.matchID = l.MatchID
					lg.mu.Unlock()
				}
				lg.srv.WatchScout(l)
			},
		})
		if err != nil && sctx.Err() == nil && !errors.Is(err, context.Canceled) {
			lg.logger.Printf("scout: %v", err)
		}
	}()
}

// champTable loads champion names once (OP.GG's table, cached a week).
func (lg *liveGames) champTable(ctx context.Context) *champions {
	lg.mu.Lock()
	c := lg.champs
	lg.mu.Unlock()
	if c != nil || lg.meta == nil {
		return c
	}
	c = championTable(ctx, lg.meta, lg.logger)
	lg.mu.Lock()
	lg.champs = c
	lg.mu.Unlock()
	return c
}

// afterSync checks whether the game that just ended is archived, and if
// so puts its summary up; if not, it asks for another sync shortly.
func (lg *liveGames) afterSync(ctx context.Context) {
	lg.mu.Lock()
	if !lg.waiting {
		lg.mu.Unlock()
		return
	}
	want, since := lg.matchID, lg.started
	lg.mu.Unlock()

	games, _, err := lg.db.GamePage(ctx, db.GameFilter{}, 0, 1)
	found := ""
	if err == nil && len(games) > 0 {
		g := games[0]
		if (want != "" && g.MatchID == want) || (want == "" && g.Start.After(since.Add(-10*time.Minute))) {
			found = g.MatchID
		}
	}

	lg.mu.Lock()
	defer lg.mu.Unlock()
	if found != "" {
		lg.waiting = false
		lg.srv.SetPostGame(found)
		lg.logger.Printf("post-game: %s is archived", found)
		return
	}
	lg.tries++
	if lg.tries >= postGameTries {
		lg.waiting = false
		lg.srv.PostGameWaiting(false)
		lg.logger.Printf("post-game: the game isn't on Riot's side yet; the next sync will bring it")
		return
	}
	time.AfterFunc(postGameEvery, func() { lg.ctl.request() })
}
