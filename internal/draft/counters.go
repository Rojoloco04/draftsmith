package draft

import (
	"sort"

	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/meta"
)

// TopCounters is how many counters Live lists for each lane opponent.
const TopCounters = 5

// CounterOdds is the least chance a locked-in enemy is my laner for Live
// to list counters to them.
const CounterOdds = 0.25

// CounterMinGames is the fewest OP.GG games a matchup needs to be listed.
const CounterMinGames = 200

// Counters are the champions that do best into one enemy who has locked in
// and is likely my lane opponent.
type Counters struct {
	Enemy Champ
	Odds  float64 // chance they're my laner
	// State is RunesLoading while the enemy's matchup table loads,
	// RunesNone if OP.GG has none, else RunesOK (Picks may still be empty
	// if nothing available beats them).
	State string
	Picks []CounterPick // best first
}

// CounterPick is one counter, with my record on it in my lane.
type CounterPick struct {
	Champ
	WinRate float64 // the counter's win rate into the enemy, OP.GG Emerald+
	Games   int     // OP.GG games in the matchup
	MyGames int
	MyWins  int
}

// counterPicks ranks the champions that beat the enemy whose matchup
// table this is (Win counts the enemy's wins), leaving out those in gone.
// Thin matchups are pulled toward even by MatchupWeight games, so a lucky
// small sample doesn't top the list; the shown win rate is OP.GG's own.
func counterPicks(table []meta.Counter, gone map[string]bool, n int) []CounterPick {
	type scored struct {
		CounterPick
		score float64
	}
	var all []scored
	for _, c := range table {
		if c.Key == "" || c.Play < CounterMinGames || gone[norm(c.Key)] {
			continue
		}
		wins := float64(c.Play - c.Win)
		all = append(all, scored{
			CounterPick: CounterPick{Champ: Champ{Key: c.Key}, WinRate: wins / float64(c.Play), Games: c.Play},
			score:       (wins + MatchupWeight*0.5) / (float64(c.Play) + MatchupWeight),
		})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	var out []CounterPick
	for _, s := range all {
		if len(out) == n || s.WinRate <= 0.5 {
			break
		}
		out = append(out, s.CounterPick)
	}
	return out
}

// counters lists counters to each locked-in enemy who's at least
// CounterOdds likely to be my laner, likeliest first (at most two),
// queuing fetches for their matchup tables.
func (l *Live) counters(s lcu.Session, odds RoleOdds, position string, taken []string) []Counters {
	lane := odds.Lane(position)
	type cand struct {
		key  string
		odds float64
	}
	var cands []cand
	for i, m := range s.TheirTeam {
		if m.ChampionID == 0 || !s.Locked(m.CellID) || i >= len(lane) || lane[i] < CounterOdds {
			continue
		}
		if k := l.key(m.ChampionID); k != "" {
			cands = append(cands, cand{k, lane[i]})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].odds > cands[j].odds })
	if len(cands) > 2 {
		cands = cands[:2]
	}
	gone := keySet(taken)
	role := meta.Role(position)
	var out []Counters
	for _, c := range cands {
		cs := Counters{Enemy: Champ{Key: c.key, Name: l.name(c.key)}, Odds: c.odds, State: RunesLoading}
		// Urgent: this is what I'm picking into right now.
		if t, ok := l.urgentTables([]string{c.key}, position)[c.key]; ok && len(t) == 0 {
			cs.State = RunesNone
		} else if ok {
			cs.State = RunesOK
			cs.Picks = counterPicks(t, gone, TopCounters)
			for i := range cs.Picks {
				p := &cs.Picks[i]
				p.Name = l.name(p.Key)
				for _, g := range l.Games {
					if !g.Remake && g.Role == role && norm(g.Champion) == norm(p.Key) {
						p.MyGames++
						if g.Win {
							p.MyWins++
						}
					}
				}
			}
		}
		out = append(out, cs)
	}
	return out
}
