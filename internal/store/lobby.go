package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// RankObs is an account's standings at one moment.
type RankObs struct {
	At      time.Time         `json:"at"`
	Entries []json.RawMessage `json:"entries"`
}

var logMu sync.Mutex

// AppendRankObs adds one standing to an account's log. entries is the
// league-v4 response; it's skipped when it matches the last line, so
// repeated syncs between games don't pile up.
func (s *Store) AppendRankObs(puuid string, at time.Time, entries any) error {
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	if list == nil {
		list = []json.RawMessage{}
	}
	logMu.Lock()
	defer logMu.Unlock()
	if prev, err := s.RankObs(puuid); err == nil && len(prev) > 0 {
		last, _ := json.Marshal(prev[len(prev)-1].Entries)
		now, _ := json.Marshal(list)
		if bytes.Equal(last, now) {
			return nil
		}
	}
	line, err := json.Marshal(RankObs{At: at, Entries: list})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.ranksDir(puuid), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.ranksDir(puuid), "log.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// RankObs reads an account's standings log, oldest first. A torn line (a
// crash mid-write) is skipped.
func (s *Store) RankObs(puuid string) ([]RankObs, error) {
	b, err := os.ReadFile(filepath.Join(s.ranksDir(puuid), "log.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []RankObs
	for _, line := range bytes.Split(b, []byte("\n")) {
		var o RankObs
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &o) != nil {
			continue
		}
		out = append(out, o)
	}
	return out, nil
}

// RankSnapshotTime is when a daily snapshot was last written (the day's
// last sync), so old snapshots can stand in as observations.
func (s *Store) RankSnapshotTime(puuid, day string) (time.Time, error) {
	fi, err := os.Stat(filepath.Join(s.ranksDir(puuid), safe(day)+".json"))
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

// Lobby sources, from closest to the game to furthest.
const (
	LobbyLive     = "live"     // read at the loading screen, before the result
	LobbySync     = "sync"     // read right after the game was archived
	LobbyBackfill = "backfill" // an older game: standings from long after it
)

// Lobby is every player's standings around one of my games, keyed by
// PUUID, each the league-v4 response. Riot keeps no rank history, so it's
// read once, as close to the game as possible, and kept.
type Lobby struct {
	Fetched time.Time                    `json:"fetched"`
	Source  string                       `json:"source"`
	Ranks   map[string][]json.RawMessage `json:"ranks"`
}

func (s *Store) lobbyPath(matchID string) string {
	return filepath.Join(s.Dir, "lobby", safe(matchID)+".json")
}

// HasLobby reports whether a game's lobby standings are stored.
func (s *Store) HasLobby(matchID string) bool { return exists(s.lobbyPath(matchID)) }

// PutLobby stores a game's lobby standings. A live read is never replaced
// by a later one: it's the closest to the game.
func (s *Store) PutLobby(matchID string, l Lobby) error {
	if old, err := s.LoadLobby(matchID); err == nil && old.Source == LobbyLive && l.Source != LobbyLive {
		return nil
	}
	b, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.lobbyPath(matchID)), 0o755); err != nil {
		return err
	}
	return writeAtomic(s.lobbyPath(matchID), b)
}

// LoadLobby reads a game's lobby standings (os.ErrNotExist if none).
func (s *Store) LoadLobby(matchID string) (Lobby, error) {
	var l Lobby
	b, err := os.ReadFile(s.lobbyPath(matchID))
	if err != nil {
		return l, err
	}
	return l, json.Unmarshal(b, &l)
}

// LobbyIDs lists the games with stored lobby standings.
func (s *Store) LobbyIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, "lobby"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Store) cachePath(id string) string {
	return filepath.Join(s.Dir, "cache", "matches", safe(id)+".json.gz")
}

// CachedMatch returns a match from the archive, or one read while
// scouting another player. os.ErrNotExist if neither has it.
func (s *Store) CachedMatch(id string) ([]byte, error) {
	if s.HasMatch(id) {
		return s.LoadMatch(id)
	}
	return readGzip(s.cachePath(id))
}

// CacheMatch keeps another player's match for later scouting. It isn't
// part of the archive: the index never reads it, and PruneCache drops it.
func (s *Store) CacheMatch(id string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(s.cachePath(id)), 0o755); err != nil {
		return err
	}
	return writeGzip(s.cachePath(id), raw)
}

// PruneCache deletes cached matches older than maxAge.
func (s *Store) PruneCache(maxAge time.Duration) (int, error) {
	dir := filepath.Join(s.Dir, "cache", "matches")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > maxAge {
			if os.Remove(filepath.Join(dir, e.Name())) == nil {
				n++
			}
		}
	}
	return n, nil
}
