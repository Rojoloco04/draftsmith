// Package scout reads every player in my game in progress from the Riot
// API: rank, mastery of the champion they're on, and their recent ranked
// games (form, champion record, main role, who they queue with).
//
// It only ever runs once a game has started (the loading screen or
// later), when every name is visible in the game itself. Never during
// champ select: Riot hides players there, and apps must not reveal them.
package scout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/store"
)

// RecentGames is how many of each player's latest ranked games are read.
const RecentGames = 10

// API is the part of the Riot client scouting uses.
type API interface {
	ActiveGameOf(ctx context.Context, puuid string) (riot.ActiveGame, error)
	LeagueEntries(ctx context.Context, puuid string) ([]riot.LeagueEntry, error)
	ChampionMastery(ctx context.Context, puuid string, championID int) (riot.Mastery, error)
	MatchIDs(ctx context.Context, puuid string, queue, start, count int) ([]string, error)
	MatchRaw(ctx context.Context, matchID string) ([]byte, error)
}

// Options configure a scouting run.
type Options struct {
	API   API
	Store *store.Store
	// Mine are my accounts' PUUIDs; the first one found in a game is me.
	Mine []string
	// ChampKey names a champion id ("Ahri"); "" when unknown, in which
	// case the players' own games fill it in.
	ChampKey func(id int) string
	// OnUpdate hears the lobby after every step. It must not block.
	OnUpdate func(Lobby)
	Log      *log.Logger
	// FindFor is how long to keep looking for the game (spectator data can
	// lag the loading screen a little).
	FindFor time.Duration
}

// Run scouts my game in progress until it's done or ctx ends. It returns
// an error if no game turns up.
func Run(ctx context.Context, o Options) error {
	if o.FindFor == 0 {
		o.FindFor = 2 * time.Minute
	}
	s := &scouting{o: o, lobby: Lobby{Stage: StageFinding}}
	s.emit()
	game, me, err := s.find(ctx)
	if err != nil {
		s.update(func(l *Lobby) { l.Stage, l.Err = StageFailed, err.Error() })
		return err
	}
	s.start(game, me)
	steps := []func(context.Context) error{s.ranks, s.masteries, s.history}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			if ctx.Err() == nil {
				s.update(func(l *Lobby) { l.Err = err.Error() })
				o.logf("scout: %v", err)
			}
			if errors.Is(err, riot.ErrAuth) || ctx.Err() != nil {
				return err
			}
		}
	}
	s.update(func(l *Lobby) { l.Stage = StageDone })
	return nil
}

func (o Options) logf(format string, a ...any) {
	if o.Log != nil {
		o.Log.Printf(format, a...)
	}
}

type scouting struct {
	o     Options
	mu    sync.Mutex
	lobby Lobby
	// recent holds each player's recent games as read, newest first.
	recent map[string][]recentGame
	ids    map[string][]string
}

func (s *scouting) emit() {
	if s.o.OnUpdate == nil {
		return
	}
	s.mu.Lock()
	l := s.lobby.clone()
	s.mu.Unlock()
	s.o.OnUpdate(l)
}

func (s *scouting) update(f func(*Lobby)) {
	s.mu.Lock()
	f(&s.lobby)
	s.lobby.derive(s.recent)
	s.mu.Unlock()
	s.emit()
}

// find looks for a game any of my accounts is in.
func (s *scouting) find(ctx context.Context) (riot.ActiveGame, string, error) {
	deadline := time.Now().Add(s.o.FindFor)
	for {
		for _, p := range s.o.Mine {
			g, err := s.o.API.ActiveGameOf(ctx, p)
			if err == nil {
				return g, p, nil
			}
			if !errors.Is(err, riot.ErrNotFound) {
				return g, "", fmt.Errorf("looking for the game: %w", err)
			}
		}
		if time.Now().After(deadline) {
			return riot.ActiveGame{}, "", errors.New("Riot doesn't list a game in progress for your accounts")
		}
		select {
		case <-ctx.Done():
			return riot.ActiveGame{}, "", ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *scouting) start(g riot.ActiveGame, me string) {
	s.recent = map[string][]recentGame{}
	s.ids = map[string][]string{}
	s.update(func(l *Lobby) {
		l.MatchID, l.Queue, l.Stage, l.Started = g.MatchID(), g.GameQueueID, StageRanks, time.Now()
		myTeam := 0
		for _, p := range g.Participants {
			if p.PUUID == me {
				myTeam = p.TeamID
			}
		}
		for _, p := range g.Participants {
			key := ""
			if s.o.ChampKey != nil {
				key = s.o.ChampKey(p.ChampionID)
			}
			l.Players = append(l.Players, Player{
				PUUID: p.PUUID, RiotID: p.RiotID, TeamID: p.TeamID, Ally: p.TeamID == myTeam, Me: p.PUUID == me,
				ChampionID: p.ChampionID, Champion: key, Spells: [2]int{p.Spell1ID, p.Spell2ID}, Bot: p.Bot || p.PUUID == "",
			})
		}
		// My team first, me first on it.
		sort.SliceStable(l.Players, func(i, j int) bool {
			a, b := l.Players[i], l.Players[j]
			if a.Ally != b.Ally {
				return a.Ally
			}
			return a.Me && !b.Me
		})
	})
}

// ranks reads everyone's standings and keeps them as the game's lobby.
func (s *scouting) ranks(ctx context.Context) error {
	lobby := store.Lobby{Source: store.LobbyLive, Ranks: map[string][]json.RawMessage{}}
	for i := range s.players() {
		p := s.player(i)
		if p.Bot {
			continue
		}
		entries, err := s.o.API.LeagueEntries(ctx, p.PUUID)
		if err != nil {
			if errors.Is(err, riot.ErrAuth) || ctx.Err() != nil {
				return err
			}
			continue
		}
		for _, e := range entries {
			b, _ := json.Marshal(e)
			lobby.Ranks[p.PUUID] = append(lobby.Ranks[p.PUUID], b)
		}
		if p.Me && s.o.Store != nil {
			// My standing before the game, for its LP change later.
			if err := s.o.Store.AppendRankObs(p.PUUID, time.Now(), entries); err != nil {
				s.o.logf("scout: rank log: %v", err)
			}
		}
		s.update(func(l *Lobby) { l.Players[i].Entries = entries; l.Players[i].RanksRead = true })
	}
	lobby.Fetched = time.Now()
	if s.o.Store != nil {
		if err := s.o.Store.PutLobby(s.lobby.MatchID, lobby); err != nil {
			s.o.logf("scout: saving lobby: %v", err)
		}
	}
	s.update(func(l *Lobby) { l.Stage = StageMastery })
	return nil
}

func (s *scouting) masteries(ctx context.Context) error {
	for i := range s.players() {
		p := s.player(i)
		if p.Bot || p.ChampionID == 0 {
			continue
		}
		m, err := s.o.API.ChampionMastery(ctx, p.PUUID, p.ChampionID)
		switch {
		case errors.Is(err, riot.ErrNotFound):
			s.update(func(l *Lobby) { l.Players[i].MasteryRead, l.Players[i].NoMastery = true, true })
		case err == nil:
			s.update(func(l *Lobby) { l.Players[i].MasteryRead, l.Players[i].Mastery = true, &m })
		case errors.Is(err, riot.ErrAuth) || ctx.Err() != nil:
			return err
		}
	}
	s.update(func(l *Lobby) { l.Stage = StageHistory })
	return nil
}

// history reads each player's recent ranked games, a round at a time so
// everyone fills in evenly.
func (s *scouting) history(ctx context.Context) error {
	queue := s.lobby.Queue
	if queue != riot.QueueFlex {
		queue = riot.QueueSoloDuo
	}
	for i := range s.players() {
		p := s.player(i)
		if p.Bot {
			continue
		}
		ids, err := s.o.API.MatchIDs(ctx, p.PUUID, queue, 0, RecentGames)
		if err != nil {
			if errors.Is(err, riot.ErrAuth) || ctx.Err() != nil {
				return err
			}
			continue
		}
		s.mu.Lock()
		s.ids[p.PUUID] = ids
		s.mu.Unlock()
	}
	for round := 0; round < RecentGames; round++ {
		for i := range s.players() {
			p := s.player(i)
			s.mu.Lock()
			ids := s.ids[p.PUUID]
			s.mu.Unlock()
			if round >= len(ids) {
				continue
			}
			g, err := s.game(ctx, ids[round], p.PUUID)
			if err != nil {
				if errors.Is(err, riot.ErrAuth) || ctx.Err() != nil {
					return err
				}
				continue
			}
			s.mu.Lock()
			s.recent[p.PUUID] = append(s.recent[p.PUUID], g)
			s.mu.Unlock()
		}
		s.update(func(l *Lobby) { l.HistoryRounds = round + 1 })
	}
	return nil
}

// game reads one match (from the archive or cache when it can) as seen
// by puuid.
func (s *scouting) game(ctx context.Context, id, puuid string) (recentGame, error) {
	var raw []byte
	var err error
	if s.o.Store != nil {
		raw, err = s.o.Store.CachedMatch(id)
	}
	if s.o.Store == nil || err != nil {
		raw, err = s.o.API.MatchRaw(ctx, id)
		if err != nil {
			return recentGame{}, err
		}
		if s.o.Store != nil && !s.o.Store.HasMatch(id) {
			if err := s.o.Store.CacheMatch(id, raw); err != nil {
				s.o.logf("scout: caching %s: %v", id, err)
			}
		}
	}
	var m struct {
		Info struct {
			GameStartTimestamp int64 `json:"gameStartTimestamp"`
			Participants       []struct {
				PUUID        string `json:"puuid"`
				ChampionID   int    `json:"championId"`
				ChampionName string `json:"championName"`
				TeamID       int    `json:"teamId"`
				TeamPosition string `json:"teamPosition"`
				Win          bool   `json:"win"`
				Kills        int    `json:"kills"`
				Deaths       int    `json:"deaths"`
				Assists      int    `json:"assists"`
				Remake       bool   `json:"gameEndedInEarlySurrender"`
			} `json:"participants"`
		} `json:"info"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return recentGame{}, err
	}
	var g recentGame
	team := 0
	for _, p := range m.Info.Participants {
		if p.PUUID == puuid {
			team = p.TeamID
			g = recentGame{
				Start: time.UnixMilli(m.Info.GameStartTimestamp), ChampionID: p.ChampionID, Champion: p.ChampionName,
				Position: p.TeamPosition, Win: p.Win, Remake: p.Remake, Kills: p.Kills, Deaths: p.Deaths, Assists: p.Assists,
			}
		}
	}
	if team == 0 {
		return g, fmt.Errorf("%s isn't in %s", puuid, id)
	}
	for _, p := range m.Info.Participants {
		if p.TeamID == team && p.PUUID != puuid {
			g.Team = append(g.Team, p.PUUID)
		}
	}
	return g, nil
}

func (s *scouting) players() []Player {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Player(nil), s.lobby.Players...)
}

func (s *scouting) player(i int) Player {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lobby.Players[i]
}
