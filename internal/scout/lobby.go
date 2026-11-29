package scout

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/rojoloco04/draftsmith/internal/ranks"
	"github.com/rojoloco04/draftsmith/internal/riot"
)

// Stages of a scouting run.
const (
	StageFinding = "finding" // waiting for Riot to list the game
	StageRanks   = "ranks"
	StageMastery = "mastery"
	StageHistory = "history"
	StageDone    = "done"
	StageFailed  = "failed"
)

// Lobby is everyone in my game, as far as scouting has got.
type Lobby struct {
	MatchID string
	Queue   int
	Stage   string
	Err     string
	Started time.Time
	Players []Player // my team first, me first on it
	// HistoryRounds is how many of each player's recent games are read.
	HistoryRounds int
}

// Allies and Enemies split Players by team.
func (l Lobby) Allies() []Player  { return l.side(true) }
func (l Lobby) Enemies() []Player { return l.side(false) }

func (l Lobby) side(ally bool) []Player {
	var out []Player
	for _, p := range l.Players {
		if p.Ally == ally {
			out = append(out, p)
		}
	}
	return out
}

// Average is a team's average standing in the game's queue.
func (l Lobby) Average(ally bool) (tier, division string, n int) {
	var vals []int
	for _, p := range l.side(ally) {
		if r := p.Rank(l.Queue); r != nil {
			if v, ok := ranks.Value(r.Tier, r.Rank, r.LeaguePoints); ok {
				vals = append(vals, v)
			}
		}
	}
	tier, division, _ = ranks.Average(vals)
	return tier, division, len(vals)
}

// Player is one player in the game.
type Player struct {
	PUUID      string
	RiotID     string
	TeamID     int
	Ally, Me   bool
	Bot        bool
	ChampionID int
	Champion   string // key ("Ahri"); "" until known
	Spells     [2]int

	RanksRead bool
	Entries   []riot.LeagueEntry

	MasteryRead bool
	Mastery     *riot.Mastery
	NoMastery   bool // never played the champion

	// From recent ranked games (Recent of them read).
	Recent      int
	RecentWins  int
	ChampGames  int
	ChampWins   int
	ChampKills  int
	ChampDeaths int
	ChampAssist int
	Streak      int    // +3: three wins in a row, -2: two losses
	MainRole    string // most played position, "" with too few games
	MainShare   float64
	// Premade numbers each group of players on my or the enemy team who
	// queued together (1, 2, ...); 0 for solo.
	Premade int
	// With names the premade partners.
	With []string

	Tags []Tag
}

// Tag is one thing worth knowing about a player.
type Tag struct {
	Text string
	Kind string // good (for their team), bad, info
	Tip  string
}

// Name is the Riot ID without the tag.
func (p Player) Name() string {
	n, _, _ := strings.Cut(p.RiotID, "#")
	return n
}

// Rank is the standing in the game's queue (solo for anything but flex).
func (p Player) Rank(queue int) *riot.LeagueEntry {
	want := "RANKED_SOLO_5x5"
	if queue == riot.QueueFlex {
		want = "RANKED_FLEX_SR"
	}
	for i := range p.Entries {
		if p.Entries[i].QueueType == want {
			return &p.Entries[i]
		}
	}
	return nil
}

// ChampWinRate is the win rate over their recent games on this champion.
func (p Player) ChampWinRate() float64 {
	if p.ChampGames == 0 {
		return 0
	}
	return float64(p.ChampWins) / float64(p.ChampGames)
}

// RecentWinRate is the win rate over their recent games.
func (p Player) RecentWinRate() float64 {
	if p.Recent == 0 {
		return 0
	}
	return float64(p.RecentWins) / float64(p.Recent)
}

func (l Lobby) clone() Lobby {
	c := l
	c.Players = make([]Player, len(l.Players))
	for i, p := range l.Players {
		p.Entries = append([]riot.LeagueEntry(nil), p.Entries...)
		p.Tags = append([]Tag(nil), p.Tags...)
		p.With = append([]string(nil), p.With...)
		c.Players[i] = p
	}
	return c
}

type recentGame struct {
	Start      time.Time
	ChampionID int
	Champion   string
	Position   string
	Win        bool
	Remake     bool
	Kills      int
	Deaths     int
	Assists    int
	Team       []string // the other players on their team
}

// derive works out each player's form, champion record, role, premades
// and tags from what's been read.
func (l *Lobby) derive(recent map[string][]recentGame) {
	for i := range l.Players {
		p := &l.Players[i]
		games := recent[p.PUUID]
		p.Recent, p.RecentWins, p.ChampGames, p.ChampWins, p.Streak = 0, 0, 0, 0, 0
		p.ChampKills, p.ChampDeaths, p.ChampAssist = 0, 0, 0
		roles := map[string]int{}
		streakOpen := true
		for _, g := range games {
			if g.Remake {
				continue
			}
			if p.Champion == "" && g.ChampionID == p.ChampionID {
				p.Champion = g.Champion
			}
			p.Recent++
			if g.Win {
				p.RecentWins++
			}
			if g.ChampionID == p.ChampionID {
				p.ChampGames++
				p.ChampKills += g.Kills
				p.ChampDeaths += g.Deaths
				p.ChampAssist += g.Assists
				if g.Win {
					p.ChampWins++
				}
			}
			if g.Position != "" {
				roles[g.Position]++
			}
			switch {
			case !streakOpen:
			case p.Streak == 0 && g.Win, p.Streak > 0 && g.Win:
				p.Streak++
			case p.Streak == 0 && !g.Win, p.Streak < 0 && !g.Win:
				p.Streak--
			default:
				streakOpen = false
			}
		}
		p.MainRole, p.MainShare = "", 0
		if p.Recent >= 4 {
			best := ""
			for r, n := range roles {
				if best == "" || n > roles[best] || (n == roles[best] && r < best) {
					best = r
				}
			}
			p.MainRole, p.MainShare = best, float64(roles[best])/float64(p.Recent)
		}
	}
	l.premades(recent)
	for i := range l.Players {
		l.Players[i].Tags = tags(l.Players[i], l.Queue)
	}
}

// premades groups teammates who were on the same team in at least two of
// either one's recent games.
func (l *Lobby) premades(recent map[string][]recentGame) {
	idx := map[string]int{}
	for i, p := range l.Players {
		idx[p.PUUID] = i
	}
	parent := make([]int, len(l.Players))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			i = parent[i]
		}
		return i
	}
	together := map[[2]int]int{}
	for i, p := range l.Players {
		for _, g := range recent[p.PUUID] {
			for _, mate := range g.Team {
				j, ok := idx[mate]
				if !ok || l.Players[j].TeamID != p.TeamID || j == i {
					continue
				}
				k := [2]int{min(i, j), max(i, j)}
				together[k]++
			}
		}
	}
	for k, n := range together {
		if n >= 2 {
			parent[find(k[0])] = find(k[1])
		}
	}
	groups := map[int][]int{}
	for i := range l.Players {
		groups[find(i)] = append(groups[find(i)], i)
	}
	var roots []int
	for r, members := range groups {
		if len(members) > 1 {
			roots = append(roots, r)
		}
	}
	sort.Ints(roots)
	for i := range l.Players {
		l.Players[i].Premade, l.Players[i].With = 0, nil
	}
	for n, r := range roots {
		for _, i := range groups[r] {
			l.Players[i].Premade = n + 1
			for _, j := range groups[r] {
				if j != i {
					l.Players[i].With = append(l.Players[i].With, l.Players[j].Name())
				}
			}
		}
	}
}

// smite is the summoner spell id of Smite.
const smite = 11

var roleNames = map[string]string{"TOP": "top", "JUNGLE": "jungle", "MIDDLE": "mid", "BOTTOM": "bot", "UTILITY": "support"}

func tags(p Player, queue int) []Tag {
	if p.Bot {
		return nil
	}
	var out []Tag
	champ := p.Champion
	if champ == "" {
		champ = "this champion"
	}
	switch {
	case p.MasteryRead && p.NoMastery:
		out = append(out, Tag{"First time", "bad", "Has never played " + champ})
	case p.Mastery != nil && p.Mastery.ChampionPoints < 10000 && p.ChampGames == 0:
		out = append(out, Tag{"New to champ", "bad", fmt.Sprintf("%d mastery points on %s", p.Mastery.ChampionPoints, champ)})
	}
	if p.Recent >= 5 && float64(p.ChampGames)/float64(p.Recent) >= 0.7 {
		out = append(out, Tag{"One-trick", "good", fmt.Sprintf("%d of their last %d ranked games on %s", p.ChampGames, p.Recent, champ)})
	}
	switch {
	case p.Streak >= 3:
		out = append(out, Tag{fmt.Sprintf("%dW streak", p.Streak), "good", "Won their last " + fmt.Sprint(p.Streak) + " ranked games"})
	case p.Streak <= -3:
		out = append(out, Tag{fmt.Sprintf("%dL streak", -p.Streak), "bad", "Lost their last " + fmt.Sprint(-p.Streak) + " ranked games"})
	}
	if p.MainRole != "" && p.MainShare >= 0.5 {
		hasSmite := p.Spells[0] == smite || p.Spells[1] == smite
		switch {
		case hasSmite && p.MainRole != "JUNGLE":
			out = append(out, Tag{"Off-role", "bad", "Jungling; usually plays " + roleNames[p.MainRole]})
		case !hasSmite && p.MainRole == "JUNGLE":
			out = append(out, Tag{"Off-role", "bad", "Usually jungles"})
		}
	}
	if r := p.Rank(queue); r != nil && r.Wins+r.Losses >= 30 {
		wr := float64(r.Wins) / float64(r.Wins+r.Losses)
		if wr >= 0.58 {
			out = append(out, Tag{fmt.Sprintf("%.0f%% WR", wr*100), "good", fmt.Sprintf("%dW %dL this split", r.Wins, r.Losses)})
		}
	}
	if p.Premade > 0 {
		out = append(out, Tag{"Premade", "info", "Queued with " + strings.Join(p.With, ", ")})
	}
	return out
}
