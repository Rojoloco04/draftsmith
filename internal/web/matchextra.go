package web

import (
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/db"
)

// playerView is a player's line on the match page with their standing in
// the game's queue and our history together.
type playerView struct {
	analysis.PlayerLine
	Rank *db.PlayerRank
	Mate *db.Mate // set when we've shared another game
}

// Name is the Riot ID without the tag, for tight spots.
func (p playerView) Name() string {
	name, _, _ := strings.Cut(p.RiotID, "#")
	return name
}

// trip is one visit to the shop: purchases less than a minute apart.
type trip struct {
	Minute int
	Items  []tripItem
}

type tripItem struct {
	ID   int
	Sold bool
}

// buildView is one player's purchases and skill order.
type buildView struct {
	Champion string
	Me       bool
	Trips    []trip
	// Skills[slot][level-1] is set when that level's point went to slot
	// (0-3: Q, W, E, R).
	Skills [4][18]bool
	Levels int
	// MaxOrder is the basic abilities in the order they were maxed (or
	// most levelled): "Q > E > W".
	MaxOrder string
}

// skipItem leaves out trinkets and wards from the build path: every
// player buys them and they crowd out the real choices.
func skipItem(id int) bool {
	switch id {
	case 3340, 3363, 3364, 3330, 2055: // trinkets, control ward
		return true
	}
	return false
}

func newBuildView(t analysis.Timeline, p analysis.PlayerLine) buildView {
	b := buildView{Champion: p.Champion, Me: p.Me}
	var last int64 = -1
	for _, e := range t.Items {
		if e.ParticipantID != p.ParticipantID || skipItem(e.Item) {
			continue
		}
		if last < 0 || e.Ms-last > 60000 || len(b.Trips) == 0 {
			b.Trips = append(b.Trips, trip{Minute: int(e.Ms / 60000)})
		}
		tr := &b.Trips[len(b.Trips)-1]
		tr.Items = append(tr.Items, tripItem{ID: e.Item, Sold: e.Sold})
		last = e.Ms
	}
	var points [4]int
	var maxedAt [4]int
	for _, e := range t.Skills {
		if e.ParticipantID != p.ParticipantID || b.Levels >= 18 {
			continue
		}
		b.Skills[e.Slot-1][b.Levels] = true
		b.Levels++
		points[e.Slot-1]++
		if points[e.Slot-1] == 5 && e.Slot != 4 {
			maxedAt[e.Slot-1] = b.Levels
		}
	}
	order := []int{0, 1, 2}
	// Maxed first comes first; unmaxed by points, most first.
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			a, c := order[i], order[j]
			ka, kc := maxedAt[a], maxedAt[c]
			if ka == 0 {
				ka = 100 - points[a]
			}
			if kc == 0 {
				kc = 100 - points[c]
			}
			if kc < ka {
				order[i], order[j] = order[j], order[i]
			}
		}
	}
	if b.Levels > 0 {
		var names []string
		for _, s := range order {
			if points[s] > 0 {
				names = append(names, skillKeys[s])
			}
		}
		b.MaxOrder = strings.Join(names, " > ")
	}
	return b
}

var skillKeys = [4]string{"Q", "W", "E", "R"}

// objMark is one objective on the match's strip, placed by time.
type objMark struct {
	Left  float64 // percent along the game
	Mine  bool
	Kind  string
	Glyph string
	Tip   string
}

// objCount is one team's tally of a kind of objective.
type objCount struct {
	Kind   string
	Label  string
	Mine   int
	Theirs int
}

var objGlyph = map[string]string{
	"dragon": "D", "elder": "E", "baron": "B", "herald": "H", "grubs": "G", "atakhan": "A", "tower": "T", "inhibitor": "I",
}

var objName = map[string]string{
	"dragon": "Dragon", "elder": "Elder dragon", "baron": "Baron", "herald": "Rift Herald", "grubs": "Voidgrubs",
	"atakhan": "Atakhan", "tower": "Tower", "inhibitor": "Inhibitor",
}

func objectiveStrip(t analysis.Timeline, myTeam int, minutes float64) ([]objMark, []objCount) {
	var marks []objMark
	counts := map[string]*objCount{}
	for _, o := range t.Objectives {
		mine := o.TeamID == myTeam
		name := objName[o.Kind]
		if o.Sub != "" {
			name = strings.ToUpper(o.Sub[:1]) + o.Sub[1:] + " dragon"
		}
		who := "Enemy team"
		if mine {
			who = "My team"
		}
		marks = append(marks, objMark{
			Left: math.Min(100, float64(o.Ms)/600/math.Max(minutes, 1)), Mine: mine, Kind: o.Kind, Glyph: objGlyph[o.Kind],
			Tip: fmt.Sprintf("%s · %s took the %s", duration(float64(o.Ms)/60000), who, strings.ToLower(name)),
		})
		c := counts[o.Kind]
		if c == nil {
			c = &objCount{Kind: o.Kind, Label: objName[o.Kind]}
			counts[o.Kind] = c
		}
		if mine {
			c.Mine++
		} else {
			c.Theirs++
		}
	}
	var out []objCount
	for _, k := range []string{"grubs", "herald", "dragon", "elder", "baron", "atakhan", "tower", "inhibitor"} {
		if c := counts[k]; c != nil {
			out = append(out, *c)
		}
	}
	return marks, out
}

// teamGoldChart draws my team's gold lead over the game.
func teamGoldChart(t analysis.Timeline, myTeam int) template.HTML {
	if len(t.Teams) < 2 {
		return ""
	}
	s := Series{Name: "My team's gold lead", Class: "s1"}
	last := 0.0
	for _, f := range t.Teams {
		lead := f.BlueGold - f.RedGold
		if myTeam == 200 {
			lead = -lead
		}
		s.Points = append(s.Points, Point{X: f.Minute, Y: float64(lead),
			Label: fmt.Sprintf("%s  %+d gold", duration(f.Minute), lead)})
		last = f.Minute
	}
	var xt []float64
	for m := 0.0; m <= last; m += 5 {
		xt = append(xt, m)
	}
	return LineChart{Title: "Team gold lead", Series: []Series{s}, XTicks: xt, RefY: []float64{0},
		XFormat: func(v float64) string { return fmt.Sprintf("%.0fm", v) }, YFormat: goldTick, Width: 1160}.SVG()
}
