package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync/atomic"
	"time"

	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/store"
)

// recentGame is how soon after a game its lobby has to be read to count as
// the standings it was played at (store.LobbySync rather than Backfill).
const recentGame = 6 * time.Hour

// backfillPace spaces out lobby reads for older games (ten calls each), so
// they use about 60 of a personal key's 100 calls per 2 minutes and leave
// the rest to syncing and scouting.
const backfillPace = 20 * time.Second

// lobbyFetcher reads every player's standings for my games that don't have
// them yet: right after a game is archived, and, more slowly, for older
// games. It stands aside while I'm in champ select or a game, when the
// rate limit belongs to scouting.
type lobbyFetcher struct {
	ctl    *syncControl
	store  *store.Store
	db     *db.DB
	logger *log.Logger
	busy   atomic.Bool
	kick   chan struct{}
	// onImport hears that standings for recent games reached the index
	// (not the slow backfill, which would keep reloading open pages).
	onImport func()
}

func newLobbyFetcher(ctl *syncControl, s *store.Store, d *db.DB, logger *log.Logger) *lobbyFetcher {
	return &lobbyFetcher{ctl: ctl, store: s, db: d, logger: logger, kick: make(chan struct{}, 1)}
}

// wake asks for a pass now (after a sync archived new games).
func (f *lobbyFetcher) wake() {
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

func (f *lobbyFetcher) run(ctx context.Context) {
	t := time.NewTicker(15 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.kick:
		case <-t.C:
		}
		if err := f.pass(ctx); err != nil && ctx.Err() == nil {
			f.logger.Printf("lobby ranks: %v", err)
		}
	}
}

// pass reads lobbies for games without one, newest first.
func (f *lobbyFetcher) pass(ctx context.Context) error {
	games, err := f.db.GamesWithoutLobby(ctx)
	if err != nil || len(games) == 0 {
		return err
	}
	// Standings read now are the same for every old game, so one read per
	// player serves the whole backfill.
	now := map[string][]riot.LeagueEntry{}
	done, late := 0, 0
	defer func() {
		if done > 0 {
			f.importNow(ctx, false)
			f.logger.Printf("lobby ranks: read for %d games (%d older ones with today's standings)", done, late)
		}
	}()
	for _, g := range games {
		for f.busy.Load() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(30 * time.Second):
			}
		}
		sy := f.ctl.get()
		if sy == nil {
			return nil
		}
		end := g.Start.Add(time.Duration(g.Minutes * float64(time.Minute)))
		source := store.LobbySync
		if time.Since(end) > recentGame {
			source = store.LobbyBackfill
		}
		puuids, err := matchPUUIDs(f.store, g.MatchID)
		if err != nil {
			continue
		}
		l := store.Lobby{Source: source, Ranks: map[string][]json.RawMessage{}}
		failed := false
		for _, p := range puuids {
			entries, ok := now[p]
			if !ok || source != store.LobbyBackfill {
				entries, err = sy.client.LeagueEntries(ctx, p)
				if errors.Is(err, riot.ErrAuth) || ctx.Err() != nil {
					return err
				}
				if err != nil {
					failed = true
					break
				}
				now[p] = entries
			}
			for _, e := range entries {
				b, _ := json.Marshal(e)
				l.Ranks[p] = append(l.Ranks[p], b)
			}
		}
		if failed {
			continue
		}
		l.Fetched = time.Now()
		if err := f.store.PutLobby(g.MatchID, l); err != nil {
			return err
		}
		done++
		if source == store.LobbySync {
			f.importNow(ctx, true) // a game just played: show its ranks now
		} else {
			late++
			if done%10 == 0 {
				f.importNow(ctx, false)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backfillPace):
			}
		}
	}
	return nil
}

func (f *lobbyFetcher) importNow(ctx context.Context, recent bool) {
	if err := f.db.ImportLobbies(ctx, f.store); err != nil {
		f.logger.Printf("lobby ranks: %v", err)
		return
	}
	if recent && f.onImport != nil {
		f.onImport()
	}
}

// matchPUUIDs lists the players in an archived match.
func matchPUUIDs(s *store.Store, id string) ([]string, error) {
	raw, err := s.LoadMatch(id)
	if err != nil {
		return nil, err
	}
	var m riot.Match
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range m.Info.Participants {
		if p.PUUID != "" && p.PUUID != "BOT" {
			out = append(out, p.PUUID)
		}
	}
	return out, nil
}
