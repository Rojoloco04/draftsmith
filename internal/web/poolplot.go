package web

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"net/url"
	"sort"
	"strings"

	"github.com/rojoloco04/draftsmith/internal/analysis"
)

// poolPlotMax is about how many champions the plot shows before the ones
// with the fewest games move to the strip below it.
const poolPlotMax = 24

// poolCut is the fewest games a champion needs to be plotted: 1 while the
// pool is small, else the least count (up to 5) that keeps the plot near
// poolPlotMax. A champion with one or two games carries almost no signal
// (its adjusted rate only takes two or three values), and a column of
// thirty of them buried the champions that matter.
func poolCut(rows []analysis.Group) int {
	if len(rows) <= poolPlotMax {
		return 1
	}
	for cut := 2; cut <= 5; cut++ {
		n := 0
		for _, r := range rows {
			if r.Games >= cut {
				n++
			}
		}
		if n <= poolPlotMax {
			return cut
		}
	}
	return 5
}

// poolPlot draws my champions as icons: games played across, adjusted
// win rate up. The height is always the champion's own rate: icons that
// would overlap spread sideways within their games column first, and
// only move up or down a little when the column is full. Lines at my
// overall win rate and between occasional and regular picks split it
// into four quadrants. Champions under poolCut games are listed in a
// strip below instead. Each icon links to its champion page; data-tip
// carries the details shown on hover.
func poolPlot(rows []analysis.Group, base float64, patch, queue string) template.HTML {
	if len(rows) == 0 {
		return ""
	}
	cut := poolCut(rows)
	var plotted, rest []analysis.Group
	for _, r := range rows {
		if r.Games >= cut {
			plotted = append(plotted, r)
		} else {
			rest = append(rest, r)
		}
	}
	var b strings.Builder
	if len(plotted) > 0 {
		b.WriteString(poolSVG(plotted, base, cut, patch, queue))
	}
	if len(rest) > 0 {
		b.WriteString(poolRest(rest, base, cut, patch, queue))
	}
	return template.HTML(b.String())
}

// box is a rectangle icons keep clear of (a label).
type box struct{ x0, y0, x1, y1 float64 }

func (r box) hits(x, y, rad float64) bool {
	cx, cy := math.Max(r.x0, math.Min(x, r.x1)), math.Max(r.y0, math.Min(y, r.y1))
	return math.Hypot(x-cx, y-cy) < rad+2
}

// textBox approximates where a label of n characters at size px sits.
func textBox(x, y float64, n int, px float64, anchor string) box {
	w := float64(n) * px * .52
	switch anchor {
	case "end":
		return box{x - w, y - px, x, y + 3}
	case "middle":
		return box{x - w/2, y - px, x + w/2, y + 3}
	}
	return box{x, y - px, x + w, y + 3}
}

func poolSVG(rows []analysis.Group, base float64, cut int, patch, queue string) string {
	const (
		w, h               = 900.0, 440.0
		left, right        = 56.0, 24.0
		top, bottom        = 16.0, 44.0
		plotW, plotBottomY = w - left - right, h - bottom
	)
	gmax := cut
	lo, hi := base-.05, base+.05
	for _, r := range rows {
		gmax = max(gmax, r.Games)
		lo, hi = math.Min(lo, r.Adjusted), math.Max(hi, r.Adjusted)
	}
	// Headroom above and below the data for the quadrant labels.
	pad := math.Max(.025, (hi-lo)*.12)
	lo, hi = lo-pad, hi+pad

	// One column per games count while that's few enough to read;
	// otherwise a log scale.
	cols := gmax - cut + 1
	linear := cols <= 14
	colW := plotW / float64(cols)
	xOf := func(g float64) float64 {
		if linear {
			return left + (g-float64(cut)+.5)*colW
		}
		return left + 24 + math.Log(g/float64(cut))/math.Log(float64(gmax)/float64(cut))*(plotW-48)
	}
	yOf := func(a float64) float64 { return top + (1-(a-lo)/(hi-lo))*(plotBottomY-top) }
	radius := func(games int) float64 { return 9 + math.Sqrt(float64(games))*1.9 }
	band := 34.0 // how far an icon may move sideways off its column
	if linear {
		band = math.Max(colW*.5-4, 12)
	}

	var svg strings.Builder
	fmt.Fprintf(&svg, `<svg class="pool" viewBox="0 0 %.0f %.0f" role="img" aria-label="Champion pool: games played against adjusted win rate">`, w, h)

	var labels []box
	label := func(class, text string, x, y float64, anchor string, px float64) {
		fmt.Fprintf(&svg, `<text class="%s" x="%.1f" y="%.1f" text-anchor="%s">%s</text>`, class, x, y, anchor, html.EscapeString(text))
		labels = append(labels, textBox(x, y, len([]rune(text)), px, anchor))
	}

	// Quadrants, split between occasional and regular picks and at my
	// average.
	yb := yOf(base)
	if gmax > cut {
		var xs float64
		if linear {
			split := float64(cut) + math.Max(1, math.Ceil(float64(gmax-cut)*.5))
			xs = xOf(split - .5)
		} else {
			xs = xOf(math.Sqrt(float64(cut * gmax)))
		}
		fmt.Fprintf(&svg, `<rect class="q-good" x="%.1f" y="%.1f" width="%.1f" height="%.1f"/>`, xs, top, w-right-xs, yb-top)
		fmt.Fprintf(&svg, `<line class="ref" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"/>`, xs, top, xs, plotBottomY)
		label("q-label", "Signature picks", w-right-8, top+18, "end", 14)
		label("q-label", "Hidden weapons", left+8, top+18, "start", 14)
		label("q-label", "Comfort traps", w-right-8, plotBottomY-10, "end", 14)
		label("q-label", "Experiments", left+8, plotBottomY-10, "start", 14)
	}
	fmt.Fprintf(&svg, `<line class="ref" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"/>`, left, yb, w-right, yb)
	label("axis avg", "your average "+analysis.Pct(base), w-right-8, yb-6, "end", 11)

	// Axes.
	var ticks []int
	if linear {
		for g := cut; g <= gmax; g++ {
			ticks = append(ticks, g)
		}
	} else {
		for _, g := range []int{1, 2, 3, 5, 10, 20, 50, 100, 200, 500} {
			if g >= cut && g <= gmax {
				ticks = append(ticks, g)
			}
		}
	}
	for _, g := range ticks {
		fmt.Fprintf(&svg, `<text class="axis" x="%.1f" y="%.1f" text-anchor="middle">%d</text>`, xOf(float64(g)), plotBottomY+20, g)
	}
	fmt.Fprintf(&svg, `<text class="axis title" x="%.1f" y="%.1f" text-anchor="end">games played →</text>`, w-right, h-6)
	for a := math.Ceil(lo*20) / 20; a <= hi; a += .05 {
		fmt.Fprintf(&svg, `<text class="axis" x="%.1f" y="%.1f" text-anchor="end">%s</text>`, left-10, yOf(a)+4, analysis.Pct(a))
	}

	// Place the most played first so they keep their exact spot.
	order := make([]analysis.Group, len(rows))
	copy(order, rows)
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Games != order[j].Games {
			return order[i].Games > order[j].Games
		}
		return order[i].Key < order[j].Key
	})
	type placed struct{ x, y, r float64 }
	var done []placed
	overlap := func(x, y, r float64) float64 {
		worst := 0.0
		for _, p := range done {
			worst = math.Max(worst, p.r+r+2-math.Hypot(p.x-x, p.y-y))
		}
		for _, l := range labels {
			if l.hits(x, y, r) {
				worst = math.Max(worst, r)
			}
		}
		if x-r < left || x+r > w-right || y-r < top-6 || y+r > plotBottomY+4 {
			worst = math.Max(worst, r)
		}
		return worst
	}
	svg.WriteString(`<defs>`)
	var icons strings.Builder
	for i, c := range order {
		r := radius(c.Games)
		x0, y0 := xOf(float64(c.Games)), yOf(c.Adjusted)
		// Sideways first (the height is the data), then a little up or
		// down; with no free spot at all, the least crowded one.
		x, y := x0, y0
		best, bestOver := math.Inf(1), math.Inf(1)
		step := r * .5
		for j := 0; j <= 8; j++ {
			dy := float64((j+1)/2) * step
			if j%2 == 1 {
				dy = -dy
			}
			for k := 0; ; k++ {
				dx := float64((k+1)/2) * step
				if k%2 == 1 {
					dx = -dx
				}
				if math.Abs(dx) > band {
					break
				}
				cost := dx*dx + 9*dy*dy
				o := overlap(x0+dx, y0+dy, r)
				if o <= 0 && cost < best {
					best, bestOver, x, y = cost, 0, x0+dx, y0+dy
				} else if best == math.Inf(1) && o < bestOver {
					bestOver, x, y = o, x0+dx, y0+dy
				}
			}
		}
		done = append(done, placed{x, y, r})
		fmt.Fprintf(&svg, `<clipPath id="pp%d"><circle cx="%.1f" cy="%.1f" r="%.1f"/></clipPath>`, i, x, y, r)

		ring := "down"
		if c.Adjusted >= base {
			ring = "up"
		}
		fmt.Fprintf(&icons, `<a class="pp %s" href="/champions/%s?queue=%s" data-tip="%s" aria-label="%s">`,
			ring, url.PathEscape(c.Key), url.QueryEscape(queue), html.EscapeString(poolTip(c)), html.EscapeString(champName(c.Key)))
		fmt.Fprintf(&icons, `<circle class="pp-ring" cx="%.1f" cy="%.1f" r="%.1f"/>`, x, y, r+2)
		fmt.Fprintf(&icons, `<image href="%s" x="%.1f" y="%.1f" width="%.1f" height="%.1f" clip-path="url(#pp%d)"/>`,
			html.EscapeString(champImg(c.Key, patch)), x-r, y-r, 2*r, 2*r, i)
		icons.WriteString(`</a>`)
	}
	svg.WriteString(`</defs>`)
	svg.WriteString(icons.String())
	svg.WriteString(`</svg>`)
	return svg.String()
}

// poolRest lists the champions with too few games to plot, best adjusted
// rate first, each with its record.
func poolRest(rows []analysis.Group, base float64, cut int, patch, queue string) string {
	order := make([]analysis.Group, len(rows))
	copy(order, rows)
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Adjusted != order[j].Adjusted {
			return order[i].Adjusted > order[j].Adjusted
		}
		return order[i].Key < order[j].Key
	})
	var b strings.Builder
	under := "1 game"
	if cut > 2 {
		under = fmt.Sprintf("1–%d games", cut-1)
	}
	fmt.Fprintf(&b, `<div class="pool-rest"><span class="label">Also played, %s · %s</span><div class="pool-rest-icons">`, under, plural(len(order), "champion"))
	for _, c := range order {
		ring := "down"
		if c.Adjusted >= base {
			ring = "up"
		}
		name := champName(c.Key)
		fmt.Fprintf(&b, `<a class="pr %s" href="/champions/%s?queue=%s" data-tip="%s" aria-label="%s, %d-%d"><span class="icon" data-initials="%s"><img src="%s" alt="" width="28" height="28" loading="lazy"></span><b>%d-%d</b></a>`,
			ring, url.PathEscape(c.Key), url.QueryEscape(queue), html.EscapeString(poolTip(c)), html.EscapeString(name), c.Wins, c.Losses(),
			html.EscapeString(initials(name)), html.EscapeString(champImg(c.Key, patch)), c.Wins, c.Losses())
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func poolTip(c analysis.Group) string {
	return fmt.Sprintf("%s\n%s · %dW %dL\nAdjusted %s · raw %s\nKDA %s · %s CS/min",
		champName(c.Key), plural(c.Games, "game"), c.Wins, c.Losses(), analysis.Pct(c.Adjusted), analysis.Pct(c.WinRate()),
		analysis.Num(c.KDA(), 2), analysis.Num(c.CSPerMin(), 1))
}
