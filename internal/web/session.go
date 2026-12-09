package web

import (
	"time"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/db"
)

// sessionGap is the longest break between games of one session.
const sessionGap = 90 * time.Minute

// sessionFresh is how long after its last game a session still shows.
const sessionFresh = 12 * time.Hour

// sessionView is the current run of games: back to back, the last one
// recent.
type sessionView struct {
	Games  []analysis.Game // oldest first
	Wins   int
	Losses int
	// LP is the sum over the games whose LP change is known (LPGames of
	// them).
	LP      int
	LPGames int
	Start   time.Time
}

// currentSession takes games oldest first and returns the session the
// last one belongs to, or nil if it ended more than sessionFresh ago.
// Remakes don't count but don't break a session either.
func currentSession(games []analysis.Game, now time.Time) *sessionView {
	end := func(g analysis.Game) time.Time { return g.Start.Add(time.Duration(g.Minutes * float64(time.Minute))) }
	i := len(games) - 1
	if i < 0 || now.Sub(end(games[i])) > sessionFresh {
		return nil
	}
	for i > 0 && games[i].Start.Sub(end(games[i-1])) <= sessionGap {
		i--
	}
	v := &sessionView{Start: games[i].Start}
	for _, g := range games[i:] {
		if g.Remake {
			continue
		}
		v.Games = append(v.Games, g)
		if g.Win {
			v.Wins++
		} else {
			v.Losses++
		}
	}
	if len(v.Games) == 0 {
		return nil
	}
	return v
}

// lpSpan is db.LPSpan: an account's LP change in a queue since a time,
// if its readings are exactly that many games apart.
type lpSpan func(account, queue string, since time.Time, games int) (int, bool)

// addLP totals the session's LP. For each account and queue it's the move
// from the reading before the first game to the latest one, when that
// spans exactly the session's games; otherwise the sum of the per-game
// changes that are known.
func (v *sessionView) addLP(lps map[string]db.GameLP, span lpSpan) {
	type group struct {
		account, queue string
		games          []analysis.Game
	}
	var groups []*group
	by := map[[2]string]*group{}
	for _, g := range v.Games {
		k := [2]string{g.Account, db.QueueType(g.Queue)}
		if by[k] == nil {
			by[k] = &group{account: k[0], queue: k[1]}
			groups = append(groups, by[k])
		}
		by[k].games = append(by[k].games, g)
	}
	for _, gr := range groups {
		if span != nil {
			if d, ok := span(gr.account, gr.queue, gr.games[0].Start, len(gr.games)); ok {
				v.LP += d
				v.LPGames += len(gr.games)
				continue
			}
		}
		for _, g := range gr.games {
			if lp, ok := lps[g.MatchID]; ok {
				v.LP += lp.Delta
				v.LPGames++
			}
		}
	}
}

// IDs lists the session's match ids.
func (v *sessionView) IDs() []string {
	out := make([]string, len(v.Games))
	for i, g := range v.Games {
		out[i] = g.MatchID
	}
	return out
}
