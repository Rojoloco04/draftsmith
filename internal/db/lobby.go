package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"time"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/ranks"
	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/store"
)

// Queue types as league-v4 names them.
const (
	QueueSolo = "RANKED_SOLO_5x5"
	QueueFlex = "RANKED_FLEX_SR"
)

// QueueType is the league-v4 queue a match queue id counts for.
func QueueType(queue int) string {
	if queue == riot.QueueFlex {
		return QueueFlex
	}
	return QueueSolo
}

func insertTimeline(ctx context.Context, tx *sql.Tx, id string, t analysis.Timeline) error {
	for _, e := range t.Items {
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_events (match_id, participant_id, ms, item_id, sold) VALUES (?, ?, ?, ?, ?)`,
			id, e.ParticipantID, e.Ms, e.Item, e.Sold); err != nil {
			return err
		}
	}
	for _, e := range t.Skills {
		if _, err := tx.ExecContext(ctx, `INSERT INTO skill_events (match_id, participant_id, ms, slot) VALUES (?, ?, ?, ?)`,
			id, e.ParticipantID, e.Ms, e.Slot); err != nil {
			return err
		}
	}
	for _, f := range t.Teams {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO team_frames (match_id, minute, blue_gold, red_gold) VALUES (?, ?, ?, ?)`,
			id, f.Minute, f.BlueGold, f.RedGold); err != nil {
			return err
		}
	}
	for _, o := range t.Objectives {
		if _, err := tx.ExecContext(ctx, `INSERT INTO objectives (match_id, ms, team_id, kind, sub) VALUES (?, ?, ?, ?, ?)`,
			id, o.Ms, o.TeamID, o.Kind, o.Sub); err != nil {
			return err
		}
	}
	return nil
}

// MatchTimeline returns a game's purchases, skill order, team gold and
// objectives (empty without a timeline).
func (d *DB) MatchTimeline(ctx context.Context, id string) (analysis.Timeline, error) {
	var t analysis.Timeline
	rows, err := d.sql.QueryContext(ctx, `SELECT participant_id, ms, item_id, sold FROM item_events WHERE match_id = ? ORDER BY ms, rowid`, id)
	if err != nil {
		return t, err
	}
	for rows.Next() {
		var e analysis.ItemEvent
		if err := rows.Scan(&e.ParticipantID, &e.Ms, &e.Item, &e.Sold); err != nil {
			rows.Close()
			return t, err
		}
		t.Items = append(t.Items, e)
	}
	rows.Close()
	rows, err = d.sql.QueryContext(ctx, `SELECT participant_id, ms, slot FROM skill_events WHERE match_id = ? ORDER BY ms, rowid`, id)
	if err != nil {
		return t, err
	}
	for rows.Next() {
		var e analysis.SkillEvent
		if err := rows.Scan(&e.ParticipantID, &e.Ms, &e.Slot); err != nil {
			rows.Close()
			return t, err
		}
		t.Skills = append(t.Skills, e)
	}
	rows.Close()
	rows, err = d.sql.QueryContext(ctx, `SELECT minute, blue_gold, red_gold FROM team_frames WHERE match_id = ? ORDER BY minute`, id)
	if err != nil {
		return t, err
	}
	for rows.Next() {
		var f analysis.TeamFrame
		if err := rows.Scan(&f.Minute, &f.BlueGold, &f.RedGold); err != nil {
			rows.Close()
			return t, err
		}
		t.Teams = append(t.Teams, f)
	}
	rows.Close()
	rows, err = d.sql.QueryContext(ctx, `SELECT ms, team_id, kind, sub FROM objectives WHERE match_id = ? ORDER BY ms, rowid`, id)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var o analysis.Objective
		if err := rows.Scan(&o.Ms, &o.TeamID, &o.Kind, &o.Sub); err != nil {
			return t, err
		}
		t.Objectives = append(t.Objectives, o)
	}
	return t, rows.Err()
}

// ImportLobbies loads lobby standings files new or changed since the last
// call (Index does too).
func (d *DB) ImportLobbies(ctx context.Context, s *store.Store) error {
	return d.importLobbies(ctx, s)
}

func (d *DB) importLobbies(ctx context.Context, s *store.Store) error {
	ids, err := s.LobbyIDs()
	if err != nil || len(ids) == 0 {
		return err
	}
	have := map[string]int64{}
	rows, err := d.sql.QueryContext(ctx, `SELECT match_id, fetched_ms FROM lobbies`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var ms int64
		if err := rows.Scan(&id, &ms); err != nil {
			rows.Close()
			return err
		}
		have[id] = ms
	}
	rows.Close()
	for _, id := range ids {
		l, err := s.LoadLobby(id)
		if err != nil {
			continue // a torn file; the next fetch rewrites it
		}
		if ms, ok := have[id]; ok && ms == l.Fetched.UnixMilli() {
			continue
		}
		if err := d.putLobby(ctx, id, l); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) putLobby(ctx context.Context, id string, l store.Lobby) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM lobby_ranks WHERE match_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO lobbies (match_id, fetched_ms, source) VALUES (?, ?, ?)`,
		id, l.Fetched.UnixMilli(), l.Source); err != nil {
		return err
	}
	for puuid, raws := range l.Ranks {
		for _, raw := range raws {
			var e riot.LeagueEntry
			if json.Unmarshal(raw, &e) != nil || e.Tier == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO lobby_ranks (match_id, puuid, queue, tier, division, lp, wins, losses)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, puuid, e.QueueType, e.Tier, e.Rank, e.LeaguePoints, e.Wins, e.Losses); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// PlayerRank is one player's standing in one queue.
type PlayerRank struct {
	Tier     string
	Division string
	LP       int
	Wins     int
	Losses   int
}

// Short is "E2"; Label is "Emerald II".
func (r PlayerRank) Short() string { return ranks.Short(r.Tier, r.Division) }
func (r PlayerRank) Label() string { return ranks.Label(r.Tier, r.Division) }

// WinRate is wins over games, 0 with none.
func (r PlayerRank) WinRate() float64 {
	if r.Wins+r.Losses == 0 {
		return 0
	}
	return float64(r.Wins) / float64(r.Wins+r.Losses)
}

// Lobby is every player's standing around one game, for its queue.
type Lobby struct {
	Source  string // store.LobbyLive, LobbySync or LobbyBackfill
	Fetched time.Time
	Ranks   map[string]PlayerRank // by PUUID; unranked players are missing
	Avg     AvgRank
}

// AvgRank is a lobby's average standing.
type AvgRank struct {
	Tier, Division string
	N              int    // ranked players counted
	Source         string // as Lobby.Source
}

func (a AvgRank) Short() string { return ranks.Short(a.Tier, a.Division) }
func (a AvgRank) Label() string { return ranks.Label(a.Tier, a.Division) }

// Late reports whether the standings were read well after the game.
func (a AvgRank) Late() bool { return a.Source == store.LobbyBackfill }

// LobbyOf returns a game's lobby standings in the game's queue, nil if
// they haven't been read.
func (d *DB) LobbyOf(ctx context.Context, matchID string) (*Lobby, error) {
	var l Lobby
	var ms int64
	var queue int
	err := d.sql.QueryRowContext(ctx, `SELECT lb.fetched_ms, lb.source, g.queue FROM lobbies lb JOIN games g USING (match_id)
		WHERE lb.match_id = ?`, matchID).Scan(&ms, &l.Source, &queue)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l.Fetched = time.UnixMilli(ms)
	l.Ranks = map[string]PlayerRank{}
	rows, err := d.sql.QueryContext(ctx, `SELECT puuid, tier, division, lp, wins, losses FROM lobby_ranks
		WHERE match_id = ? AND queue = ?`, matchID, QueueType(queue))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var vals []int
	for rows.Next() {
		var p string
		var r PlayerRank
		if err := rows.Scan(&p, &r.Tier, &r.Division, &r.LP, &r.Wins, &r.Losses); err != nil {
			return nil, err
		}
		l.Ranks[p] = r
		if v, ok := ranks.Value(r.Tier, r.Division, r.LP); ok {
			vals = append(vals, v)
		}
	}
	if t, div, ok := ranks.Average(vals); ok {
		l.Avg = AvgRank{Tier: t, Division: div, N: len(vals), Source: l.Source}
	}
	return &l, rows.Err()
}

// LobbyAverages returns each game's average lobby standing in its queue,
// for the games that have one.
func (d *DB) LobbyAverages(ctx context.Context, ids []string) (map[string]AvgRank, error) {
	out := map[string]AvgRank{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := d.sql.QueryContext(ctx, `SELECT l.match_id, l.tier, l.division, l.lp, lb.source
		FROM lobby_ranks l JOIN games g USING (match_id) JOIN lobbies lb USING (match_id)
		WHERE l.match_id IN (`+placeholders(len(ids))+`)
		AND l.queue = CASE g.queue WHEN 440 THEN 'RANKED_FLEX_SR' ELSE 'RANKED_SOLO_5x5' END`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	vals := map[string][]int{}
	src := map[string]string{}
	for rows.Next() {
		var id, tier, div, source string
		var lp int
		if err := rows.Scan(&id, &tier, &div, &lp, &source); err != nil {
			return nil, err
		}
		if v, ok := ranks.Value(tier, div, lp); ok {
			vals[id] = append(vals[id], v)
		}
		src[id] = source
	}
	for id, vs := range vals {
		if t, div, ok := ranks.Average(vs); ok {
			out[id] = AvgRank{Tier: t, Division: div, N: len(vs), Source: src[id]}
		}
	}
	return out, rows.Err()
}

// GamesWithoutLobby lists my indexed games with no lobby standings yet,
// newest first.
func (d *DB) GamesWithoutLobby(ctx context.Context) ([]analysis.Game, error) {
	return d.queryGames(ctx, `SELECT `+gameColumns+` FROM games WHERE match_id NOT IN (SELECT match_id FROM lobbies)
		ORDER BY start_ms DESC`)
}

// GameLP is the LP one game moved me, and where it left me.
type GameLP struct {
	Delta    int
	Tier     string
	Division string
	LP       int
}

// After is the standing after the game: "Emerald II".
func (g GameLP) After() string { return ranks.Label(g.Tier, g.Division) }

// GameLPs returns the LP change for the given games where it's known.
func (d *DB) GameLPs(ctx context.Context, ids []string) (map[string]GameLP, error) {
	out := map[string]GameLP{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := d.sql.QueryContext(ctx, `SELECT match_id, delta, tier, division, lp FROM game_lp
		WHERE match_id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var g GameLP
		if err := rows.Scan(&id, &g.Delta, &g.Tier, &g.Division, &g.LP); err != nil {
			return nil, err
		}
		out[id] = g
	}
	return out, rows.Err()
}

type obs struct {
	at    time.Time
	entry riot.LeagueEntry
}

// rankObs gathers an account's standings: the rank log, plus the daily
// snapshots (dated by when they were last written) from before it.
func rankObs(s *store.Store, puuid string) ([]obs, error) {
	var out []obs
	days, err := s.RankSnapshotDays(puuid)
	if err != nil {
		return nil, err
	}
	for _, day := range days {
		raw, err := s.LoadRankSnapshot(puuid, day)
		if err != nil {
			return nil, err
		}
		at, err := s.RankSnapshotTime(puuid, day)
		if err != nil {
			return nil, err
		}
		var es []riot.LeagueEntry
		if json.Unmarshal(raw, &es) != nil {
			continue
		}
		for _, e := range es {
			out = append(out, obs{at, e})
		}
	}
	log, err := s.RankObs(puuid)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, o := range log {
		for _, raw := range o.Entries {
			var e riot.LeagueEntry
			if json.Unmarshal(raw, &e) == nil {
				out = append(out, obs{o.At, e})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out, nil
}

// lpLag allows for league-v4 still showing the old standing for a moment
// after a game ends.
const lpLag = 3 * time.Minute

// lpGames are the games in queue q that can account for the change between
// readings taken at a and b: those that ended after a, up to b. A sync
// reads my rank seconds after a game ends and it's usually there already,
// so a game that ended just before a only counts when nothing ended after
// it (league-v4 hadn't caught up when a was read).
func lpGames(games []analysis.Game, q string, a, b time.Time) []analysis.Game {
	var after, lagged []analysis.Game
	for _, g := range games {
		if QueueType(g.Queue) != q {
			continue
		}
		end := g.Start.Add(time.Duration(g.Minutes * float64(time.Minute)))
		switch {
		case end.After(a) && !end.After(b):
			after = append(after, g)
		case end.After(a.Add(-lpLag)) && !end.After(a):
			lagged = append(lagged, g)
		}
	}
	if len(after) > 0 {
		return after
	}
	return lagged
}

// LPSpan is how far an account moved in a queue from its last reading at
// or before since to its latest one. ok is false unless those readings are
// exactly games games apart, so a reading not yet taken after the last
// game (or games missing from the index) doesn't give a wrong total.
func (d *DB) LPSpan(ctx context.Context, account, queue string, since time.Time, games int) (delta int, ok bool, err error) {
	read := func(q string, args ...any) (int, int, bool, error) {
		var tier, div string
		var lp, w, l int
		err := d.sql.QueryRowContext(ctx, `SELECT tier, division, lp, wins, losses FROM rank_obs
			WHERE account = ? AND queue = ?`+q+` ORDER BY at_ms DESC LIMIT 1`, args...).Scan(&tier, &div, &lp, &w, &l)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, 0, false, nil
		}
		if err != nil {
			return 0, 0, false, err
		}
		v, ok := ranks.Value(tier, div, lp)
		return v, w + l, ok, nil
	}
	v0, n0, ok0, err := read(` AND at_ms <= ?`, account, queue, since.UnixMilli())
	if err != nil || !ok0 {
		return 0, false, err
	}
	v1, n1, ok1, err := read(``, account, queue)
	if err != nil || !ok1 || n1-n0 != games {
		return 0, false, err
	}
	return v1 - v0, true, nil
}

// computeLP rebuilds rank_obs and game_lp for my accounts. A game gets an
// LP change when two readings of my standing are one game apart (wins +
// losses went up by one) and exactly one of my games in that queue ended
// between them, and the change agrees with the result.
func (d *DB) computeLP(ctx context.Context, s *store.Store, puuids []string) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM rank_obs`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM game_lp`); err != nil {
		return err
	}
	for _, puuid := range puuids {
		all, err := rankObs(s, puuid)
		if err != nil {
			return err
		}
		for _, o := range all {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO rank_obs (account, at_ms, queue, tier, division, lp, wins, losses)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, puuid, o.at.UnixMilli(), o.entry.QueueType, o.entry.Tier, o.entry.Rank,
				o.entry.LeaguePoints, o.entry.Wins, o.entry.Losses); err != nil {
				return err
			}
		}
		games, err := d.queryGamesTx(ctx, tx, `SELECT `+gameColumns+` FROM games WHERE account = ? AND remake = 0 ORDER BY start_ms`, puuid)
		if err != nil {
			return err
		}
		for _, q := range []string{QueueSolo, QueueFlex} {
			var seq []obs
			for _, o := range all {
				if o.entry.QueueType == q {
					seq = append(seq, o)
				}
			}
			for i := 1; i < len(seq); i++ {
				a, b := seq[i-1].entry, seq[i].entry
				if b.Wins+b.Losses-(a.Wins+a.Losses) != 1 {
					continue
				}
				va, okA := ranks.Value(a.Tier, a.Rank, a.LeaguePoints)
				vb, okB := ranks.Value(b.Tier, b.Rank, b.LeaguePoints)
				if !okA || !okB {
					continue
				}
				hit := lpGames(games, q, seq[i-1].at, seq[i].at)
				if len(hit) != 1 {
					continue
				}
				delta, won := vb-va, b.Wins > a.Wins
				if (won && delta < 0) || (!won && delta > 0) || won != hit[0].Win {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO game_lp (match_id, delta, tier, division, lp) VALUES (?, ?, ?, ?, ?)`,
					hit[0].MatchID, delta, b.Tier, b.Rank, b.LeaguePoints); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

// Mate is someone who's been in more than one of my games.
type Mate struct {
	PUUID     string
	RiotID    string // as of the latest game
	Games     int
	WithGames int // on my team
	WithWins  int
	VsGames   int
	VsWins    int // games I won against them
	Last      time.Time
}

// WithRecord and VsRecord are "3-1" style records from my side.
func (m Mate) WithLosses() int { return m.WithGames - m.WithWins }
func (m Mate) VsLosses() int   { return m.VsGames - m.VsWins }

// Mates lists everyone in at least minGames of my games (for one account,
// or all with ""), most games first. My own accounts are left out.
func (d *DB) Mates(ctx context.Context, account string, mine []string, minGames int) ([]Mate, error) {
	q := `SELECT p.puuid, p.riot_id, g.start_ms, p.team_id = m.team_id, m.win
		FROM participants p
		JOIN participants m ON m.match_id = p.match_id AND m.me = 1
		JOIN games g ON g.match_id = p.match_id
		WHERE p.me = 0 AND p.puuid != '' AND g.remake = 0`
	var args []any
	if account != "" {
		q += ` AND g.account = ?`
		args = append(args, account)
	}
	rows, err := d.sql.QueryContext(ctx, q+` ORDER BY g.start_ms`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*Mate{}
	for rows.Next() {
		var puuid, riotID string
		var ms int64
		var same, won bool
		if err := rows.Scan(&puuid, &riotID, &ms, &same, &won); err != nil {
			return nil, err
		}
		m := by[puuid]
		if m == nil {
			m = &Mate{PUUID: puuid}
			by[puuid] = m
		}
		m.RiotID, m.Last = riotID, time.UnixMilli(ms)
		m.Games++
		if same {
			m.WithGames++
			if won {
				m.WithWins++
			}
		} else {
			m.VsGames++
			if won {
				m.VsWins++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	skip := map[string]bool{}
	for _, p := range mine {
		skip[p] = true
	}
	var out []Mate
	for p, m := range by {
		if m.Games >= minGames && !skip[p] {
			out = append(out, *m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Games != out[j].Games {
			return out[i].Games > out[j].Games
		}
		return out[i].Last.After(out[j].Last)
	})
	return out, nil
}

// ChampBenchmark is my average gold and CS on a champion at one minute.
type ChampBenchmark struct {
	Minute int
	Gold   float64
	CS     float64
	Games  int
}

// ChampAt averages my gold and CS at a minute across my games on a
// champion (for one account, or all with "").
func (d *DB) ChampAt(ctx context.Context, account, champion string, minute int) (ChampBenchmark, error) {
	b := ChampBenchmark{Minute: minute}
	q := `SELECT avg(f.gold), avg(f.cs), count(*) FROM frames f JOIN games g USING (match_id)
		WHERE g.champion = ? AND g.remake = 0 AND CAST(f.minute AS INTEGER) = ?`
	args := []any{champion, minute}
	if account != "" {
		q += ` AND g.account = ?`
		args = append(args, account)
	}
	var gold, cs sql.NullFloat64
	if err := d.sql.QueryRowContext(ctx, q, args...).Scan(&gold, &cs, &b.Games); err != nil {
		return b, err
	}
	b.Gold, b.CS = gold.Float64, cs.Float64
	return b, nil
}
