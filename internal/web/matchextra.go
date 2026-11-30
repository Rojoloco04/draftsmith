package web

import (
	"fmt"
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

// MateLabel is the badge for someone in more than one of my games: how
// often, and on which side when it's always the same one.
func (p playerView) MateLabel() string {
	m := p.Mate
	switch {
	case m == nil:
		return ""
	case m.VsGames == 0:
		return fmt.Sprintf("%d games together", m.Games)
	case m.WithGames == 0:
		return fmt.Sprintf("%d games against", m.Games)
	}
	return fmt.Sprintf("%d games with me", m.Games)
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
	Left  float64 // percent across the gold chart, lined up with its plot
	Row   int     // stacked below marks it would overlap
	Mine  bool
	Kind  string
	Glyph string
	Tip   string
}

// Top is the mark's offset in its strip, in px.
func (m objMark) Top() int { return 4 + 20*m.Row }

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

// objStrip is the objectives under the team gold chart.
type objStrip struct {
	Marks  []objMark
	Rows   int
	Counts []objCount
}

// Height is the strip's height in px for its rows.
func (o objStrip) Height() int { return 6 + 20*max(o.Rows, 1) }

// objGap is how close (in percent of the chart's width) two marks can sit
// in one row before the later one drops to the next: a mark is 18px, and
// the chart is about 1000px wide on a desktop.
const objGap = 2.0

// maxObjRows caps the stacking; past it marks share the last row.
const maxObjRows = 4

// objectiveStrip places each objective at its time on the chart (pos maps
// a minute to percent across it).
func objectiveStrip(t analysis.Timeline, myTeam int, pos func(minute float64) float64) objStrip {
	var marks []objMark
	var rowEnd []float64 // the last mark's left in each row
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
		left := pos(float64(o.Ms) / 60000)
		row := 0
		for row < len(rowEnd) && left-rowEnd[row] < objGap && row < maxObjRows-1 {
			row++
		}
		if row == len(rowEnd) {
			rowEnd = append(rowEnd, left)
		}
		rowEnd[row] = left
		marks = append(marks, objMark{
			Left: left, Row: row, Mine: mine, Kind: o.Kind, Glyph: objGlyph[o.Kind],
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
	return objStrip{Marks: marks, Rows: len(rowEnd), Counts: out}
}

// teamGoldChart is my team's gold lead over the game; ok is false
// without enough frames to draw.
func teamGoldChart(t analysis.Timeline, myTeam int) (c LineChart, ok bool) {
	if len(t.Teams) < 2 {
		return c, false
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
		XFormat: func(v float64) string { return fmt.Sprintf("%.0fm", v) }, YFormat: goldTick, Width: 1160}, true
}
