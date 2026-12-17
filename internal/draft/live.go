package draft

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/meta"
)

// Source is the OP.GG data Live uses; *meta.Service implements it.
type Source interface {
	TierList(ctx context.Context) (meta.TierList, error)
	Champions(ctx context.Context) (meta.Champions, error)
	MatchupTable(ctx context.Context, key, position string) ([]meta.Counter, error)
	Matchup(ctx context.Context, key, opponent, position string) (meta.Matchup, error)
	Analysis(ctx context.Context, key, position string) (meta.Analysis, error)
}

// Top is how many suggestions Live shows.
const Top = 3

// LikelyOdds is how sure Live must be of my lane opponent to show the rune
// page for that matchup rather than the champion's usual one.
const LikelyOdds = 0.5

// ShowOdds is the least chance an enemy is my laner for a pick's card to
// name the matchup. Below it the line was noise ("no matchup data vs
// Ivern, mid 6%").
const ShowOdds = 0.1

// Workers is how many OP.GG fetches Live runs at once.
const Workers = 3

// RetryEvery is how long a fetch that failed (OP.GG down or slow, not
// "no data") waits before it's tried again. Failures used to stick until
// restart, so one bad minute cost every later champ select its matchups.
var RetryEvery = 15 * time.Second

// LoadRetry is the first wait before the tier list or champion table is
// asked for again after a failure; it doubles up to two minutes.
var LoadRetry = 5 * time.Second

// startWait is how long Start waits for the tier list and champion table
// before carrying on without them (they keep loading in the background).
var startWait = 15 * time.Second

// Live turns champ select updates into suggestions. Update scores from
// whatever is cached and returns at once; missing OP.GG data is fetched in
// the background, and the suggestions are logged again when it arrives.
// It only reads and logs: it never acts in the client.
type Live struct {
	Meta     Source
	Games    []analysis.Game // my games, for my record per champion (SetGames to change)
	Base     float64         // my overall win rate
	MinGames int
	// Key maps a champion id to its Riot key ("" if unknown); Name a Riot
	// key to a display name. When nil, both come from OP.GG's champion
	// table, which Start loads and keeps retrying until it has it.
	Key  func(id int) string
	Name func(key string) string
	Log  *log.Logger
	// OnBoard, if set, is called with the champ select whenever anything
	// on it changes, including a rune page arriving. It's called from the
	// goroutine that called Update or from the background fetcher, one
	// call at a time, and must not call back into Live.
	OnBoard func(Board)

	rmu     sync.Mutex // serializes refresh, so "changed" compares in order
	mu      sync.Mutex
	ctx     context.Context
	tl      meta.TierList
	tlErr   error
	tlOK    bool // a tier list has loaded
	champs  map[int]meta.Champion
	names   map[string]string // Riot key -> display name
	sess    lcu.Session
	sessAt  time.Time // when sess was read, for the timer
	have    bool
	tables  map[string][]meta.Counter // key/position
	runes   map[string]runeResult     // key/opponent/position
	loaded  time.Time                 // when tables and runes were last emptied
	pending map[string]bool
	// trouble is the last OP.GG failure while fetching, shown on the
	// board until a fetch succeeds.
	trouble string
	// queue holds background fetches; urgent ones (my own champion, the
	// enemy laner's counters) go first.
	queue, urgent chan func()
	last          view
	lastB         string // last board's fingerprint
}

// cacheFor is how long fetched matchups and rune pages are kept in memory
// between champ selects; OP.GG refreshes daily and the SQLite cache keeps
// refetching cheap.
const cacheFor = 6 * time.Hour

// view is what Live shows for one champ select state: a header, and
// for each suggestion (or my locked pick) its reason and rune page.
type view struct {
	head  string
	items []viewItem
}

type viewItem struct {
	name, reason, runes string
}

const loadingRunes = "(loading from OP.GG)"

// ranking is the view without rune pages: when it changes, the whole view
// is logged again; when only rune pages arrive, just those are.
func (v view) ranking() string {
	var b strings.Builder
	b.WriteString(v.head)
	for _, it := range v.items {
		b.WriteString("\n" + it.name + "\t" + it.reason)
	}
	return b.String()
}

func (v view) String() string {
	if len(v.items) == 1 && v.items[0].reason == "" { // locked in
		return v.head + "; runes " + v.items[0].runes
	}
	var b strings.Builder
	b.WriteString(v.head)
	for i, it := range v.items {
		fmt.Fprintf(&b, "\n  %d. %s\n     runes %s", i+1, it.reason, it.runes)
	}
	return b.String()
}

// runeResult is a rune page and the spells and items from the same OP.GG
// response.
type runeResult struct {
	page  meta.RunePage
	build meta.Build
	vs    string // the opponent the page is for, "" for the champion's usual page
	ok    bool
}

// String is the page and spells in one line.
func (r runeResult) String() string {
	s := r.page.String()
	if sp, ok := r.build.TopSpells(); ok {
		s += "; spells " + meta.SpellNames(sp.IDs)
	}
	return s
}

// Start begins the background fetchers and loads the tier list and (with
// Key unset) the champion table, waiting up to a few seconds for them so
// the first champ select doesn't. Whatever isn't in by then keeps loading
// in the background, retried until it arrives; it stops with ctx.
func (l *Live) Start(ctx context.Context) {
	l.mu.Lock()
	l.ctx = ctx
	l.tables = map[string][]meta.Counter{}
	l.runes = map[string]runeResult{}
	l.loaded = time.Now()
	l.pending = map[string]bool{}
	l.queue = make(chan func(), 256)
	l.urgent = make(chan func(), 64)
	l.tlErr = errors.New("loading OP.GG's tier list")
	l.mu.Unlock()
	for i := 0; i < Workers; i++ {
		go l.work(ctx)
	}
	// Wait for each loader's first answer; they carry on retrying.
	tl, ch := make(chan struct{}), make(chan struct{})
	go l.loadTierList(ctx, tl)
	go l.loadChampions(ctx, ch)
	timeout := time.After(startWait)
	for _, c := range []chan struct{}{tl, ch} {
		select {
		case <-c:
		case <-timeout:
			return
		case <-ctx.Done():
			return
		}
	}
}

// once closes c the first time it's called.
func once(c chan struct{}) func() {
	var o sync.Once
	return func() { o.Do(func() { close(c) }) }
}

// work runs background fetches, urgent ones first, until ctx is done.
func (l *Live) work(ctx context.Context) {
	for {
		select {
		case f := <-l.urgent:
			f()
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return
		case f := <-l.urgent:
			f()
		case f := <-l.queue:
			f()
		}
	}
}

// loadTierList reads the tier list, retrying with backoff until it has
// one, then refreshes it daily. first is closed after the first try.
func (l *Live) loadTierList(ctx context.Context, first chan struct{}) {
	tried := once(first)
	defer tried()
	wait := LoadRetry
	for {
		tl, err := l.Meta.TierList(ctx)
		tried()
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		if err == nil || !l.tlOK { // keep a good list over a failed refresh
			l.tl, l.tlErr = tl, err
		}
		l.tlOK = l.tlOK || err == nil
		l.mu.Unlock()
		next := 24 * time.Hour
		if err != nil {
			l.Log.Printf("OP.GG tier list: %v (retrying in %s)", err, wait)
			next, wait = wait, min(wait*2, 2*time.Minute)
		} else {
			wait = LoadRetry
		}
		l.refresh()
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

// loadChampions reads OP.GG's champion table for ids and names, unless
// Key is set, retrying with backoff until it has it. first is closed
// after the first try.
func (l *Live) loadChampions(ctx context.Context, first chan struct{}) {
	tried := once(first)
	defer tried()
	if l.Key != nil {
		return
	}
	wait := LoadRetry
	for {
		list, err := l.Meta.Champions(ctx)
		tried()
		if ctx.Err() != nil {
			return
		}
		if err == nil && len(list.List) > 0 {
			byID, names := map[int]meta.Champion{}, map[string]string{}
			for _, c := range list.List {
				byID[c.ID], names[c.Key] = c, c.Name
			}
			l.mu.Lock()
			l.champs, l.names = byID, names
			l.mu.Unlock()
			l.refresh()
			return
		}
		if err == nil {
			err = errors.New("empty champion table")
		}
		l.Log.Printf("OP.GG champion table: %v (retrying in %s)", err, wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 2*time.Minute)
	}
}

// ChampName is a champion's display name by id, "" until the champion
// table is in (or with Key set, when it's never loaded).
func (l *Live) ChampName(id int) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.champs[id].Name
}

// SetGames replaces my games and base win rate (after a sync brings new
// ones), so the next champ select scores my current pool.
func (l *Live) SetGames(games []analysis.Game, base float64) {
	l.rmu.Lock()
	defer l.rmu.Unlock()
	l.Games, l.Base = games, base
}

// Warm fetches matchup tables for my pool in position ("" for the lane I
// play most) ahead of champ select, so the first suggestions don't wait on
// OP.GG.
func (l *Live) Warm(position string) {
	l.rmu.Lock()
	defer l.rmu.Unlock()
	if position == "" {
		position = l.mainPosition()
	}
	for _, c := range l.pool(position) {
		l.fetchTable(c, position, false)
	}
}

// Reset forgets the last champ select, so the next one logs from scratch.
// Matchups and rune pages fetched more than cacheFor ago are dropped too,
// to be fetched fresh (a new patch, OP.GG's daily update).
func (l *Live) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.have, l.last, l.lastB = false, view{}, ""
	if !l.loaded.IsZero() && time.Since(l.loaded) > cacheFor {
		l.tables, l.runes, l.loaded = map[string][]meta.Counter{}, map[string]runeResult{}, time.Now()
	}
}

// Update handles a champ select update.
func (l *Live) Update(s lcu.Session) {
	l.mu.Lock()
	l.sess, l.sessAt, l.have = s, time.Now(), true
	l.mu.Unlock()
	l.refresh()
}

// refresh scores the current session and logs the result if it changed.
func (l *Live) refresh() {
	l.rmu.Lock()
	defer l.rmu.Unlock()
	l.mu.Lock()
	s, at, have := l.sess, l.sessAt, l.have
	l.mu.Unlock()
	if !have || l.ctx == nil {
		return
	}
	v, b := l.render(s, at)
	l.mu.Lock()
	b.Trouble = l.trouble
	l.mu.Unlock()
	fp := b.fingerprint()
	l.mu.Lock()
	prev, prevB := l.last, l.lastB
	l.last, l.lastB = v, fp
	l.mu.Unlock()
	if l.OnBoard != nil && fp != prevB {
		l.OnBoard(b)
	}
	switch {
	case v.head == "":
	case v.ranking() != prev.ranking():
		l.Log.Print(v)
	default:
		for i, it := range v.items {
			if it.runes != prev.items[i].runes && it.runes != loadingRunes {
				l.Log.Printf("  %s runes %s", it.name, it.runes)
			}
		}
	}
}

// render works out the suggestions for s, read at time at, queuing
// fetches for anything missing. It returns them for the log and, with the
// rest of the draft, for the dashboard.
func (l *Live) render(s lcu.Session, at time.Time) (view, Board) {
	l.mu.Lock()
	tl, err := l.tl, l.tlErr
	l.mu.Unlock()
	var enemies []string
	for _, m := range s.TheirTeam {
		enemies = append(enemies, l.key(m.ChampionID)) // a hover shows in the client too
	}
	odds := Roles(tl, enemies, nil) // without a tier list, every lane is as likely
	b := l.board(s, at, odds)

	me, ok := s.Me()
	if !ok {
		return view{}, b
	}
	position := clientPosition(me.AssignedPosition)
	if position == "" {
		position = l.mainPosition()
	}
	b.Position = position
	if position == "" {
		b.Note = "No lane assigned, and no games to guess one from."
		return view{head: "suggestions: no lane assigned and no games to guess one from"}, b
	}
	if err != nil {
		l.mu.Lock()
		ok := l.tlOK
		l.mu.Unlock()
		if !ok {
			b.Note = "Waiting for OP.GG's tier list (" + err.Error() + "). Suggestions show up as soon as it's in."
			return view{head: "suggestions: waiting for OP.GG's tier list: " + err.Error()}, b
		}
	}

	var taken, hovered, allies []string
	for _, m := range s.MyTeam {
		if m.CellID == me.CellID {
			continue
		}
		if id := pickOrHover(m); id != 0 {
			allies = append(allies, l.key(id))
		}
	}
	b.Comp = Comp(allies)
	mine, theirs := s.BanList()
	for _, id := range append(mine, theirs...) {
		taken = append(taken, l.key(id))
	}
	for _, m := range append(append([]lcu.Member(nil), s.MyTeam...), s.TheirTeam...) {
		switch {
		case m.ChampionID != 0 && s.Locked(m.CellID):
			taken = append(taken, l.key(m.ChampionID))
		case m.CellID == me.CellID || m.Team != me.Team:
		case m.ChampionID != 0:
			hovered = append(hovered, l.key(m.ChampionID))
		case m.ChampionPickIntent != 0:
			hovered = append(hovered, l.key(m.ChampionPickIntent))
		}
	}

	// Once I've locked in, only my champion's runes matter.
	locked := me.ChampionID != 0 && s.Locked(me.CellID)
	if !locked {
		b.Counters = l.counters(s, odds, position, taken)
	}
	if locked {
		champ := l.key(me.ChampionID)
		sug := Suggest(Input{Position: position, Games: l.Games, Base: l.Base, TierList: tl, Odds: odds,
			Matchups: l.tablesFor([]string{champ}, position), Allies: allies, Include: []string{champ}})
		var forMe *Suggestion
		for i := range sug {
			if norm(sug[i].Champion) == norm(champ) {
				forMe = &sug[i]
			}
		}
		opp := ""
		if forMe != nil {
			opp, _ = forMe.LikelyOpponent(LikelyOdds)
		} else {
			opp = likelyLaner(odds, position)
		}
		b.Locked = true
		b.Picks = []Pick{l.pick(champ, forMe, position, opp, true)}
		return view{
			head:  fmt.Sprintf("locked in %s (%s)", l.name(champ), meta.PositionName(position)),
			items: []viewItem{{name: l.name(champ), runes: l.runeLine(champ, opp, position) + l.buildLine(champ, opp, position)}},
		}, b
	}

	var pool []string
	gone := keySet(taken)
	for _, c := range l.pool(position) {
		if !gone[norm(c)] {
			pool = append(pool, c)
		}
	}
	// My hover (during my turn, or declared before it) gets a card of
	// its own even when it isn't a top suggestion, so its runes show.
	myHover := ""
	if id := pickOrHover(me); id != 0 {
		myHover = l.key(id)
		if !gone[norm(myHover)] && !containsKey(pool, myHover) {
			l.urgentTables([]string{myHover}, position)
		}
	}
	sug := Suggest(Input{
		Position: position, Games: l.Games, Base: l.Base, MinGames: l.MinGames, TierList: tl, Odds: odds,
		Matchups: l.tablesFor(pool, position), Taken: taken, Hovered: hovered, Allies: allies,
	})
	if myHover != "" {
		b.Picks = append(b.Picks, l.hoverPick(myHover, sug, position, tl, odds, allies))
	}
	if len(sug) == 0 {
		b.Note = fmt.Sprintf("None of your champions with %d+ games %s is still available.", max(l.MinGames, 1), meta.PositionName(position))
		return view{head: fmt.Sprintf("suggestions (%s): none; no champion with %d+ games there is still available", meta.PositionName(position), max(l.MinGames, 1))}, b
	}
	v := view{head: fmt.Sprintf("suggestions (%s):", meta.PositionName(position))}
	for i, sg := range sug {
		if i == Top {
			break
		}
		opp, _ := sg.LikelyOpponent(LikelyOdds)
		v.items = append(v.items, viewItem{name: l.name(sg.Champion), reason: sg.Reason(position, l.Name), runes: l.runeLine(sg.Champion, opp, position)})
		if myHover != "" && norm(sg.Champion) == norm(myHover) {
			continue // already shown as my hover
		}
		b.Picks = append(b.Picks, l.pick(sg.Champion, &sug[i], position, opp, false))
	}
	return v, b
}

// runeLine describes the rune page for champ into opp ("" if unknown),
// queuing the fetch if it isn't here yet.
func (l *Live) runeLine(champ, opp, position string) string {
	r, ok := l.runeFor(champ, opp, position, false)
	if !ok {
		return loadingRunes
	}
	if !r.ok {
		return "(none on OP.GG)"
	}
	if r.vs != "" {
		return "vs " + l.name(r.vs) + ": " + r.String()
	}
	return "(usual page): " + r.String()
}

// buildLine is "; build ..." for champ into opp once it's fetched, else "".
func (l *Live) buildLine(champ, opp, position string) string {
	l.mu.Lock()
	r, ok := l.runes[champ+"/"+opp+"/"+position]
	l.mu.Unlock()
	if !ok || !r.ok || r.build.Empty() {
		return ""
	}
	return "; build " + r.build.String()
}

// runeFor returns the rune page for champ into opp, and whether it's
// been fetched; if not, it queues the fetch.
func (l *Live) runeFor(champ, opp, position string, urgent bool) (runeResult, bool) {
	l.mu.Lock()
	r, ok := l.runes[champ+"/"+opp+"/"+position]
	l.mu.Unlock()
	if !ok {
		l.fetchRunes(champ, opp, position, urgent)
	}
	return r, ok
}

// usualRunes is champ's usual page if it's already fetched, to show while
// a matchup page loads.
func (l *Live) usualRunes(champ, position string) (runeResult, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.runes[champ+"//"+position]
	return r, ok && r.ok
}

// tablesFor returns the matchup tables in hand for champs, queuing
// fetches for the rest.
func (l *Live) tablesFor(champs []string, position string) map[string][]meta.Counter {
	return l.tables4(champs, position, false)
}

// urgentTables is tablesFor with the fetches put ahead of the rest.
func (l *Live) urgentTables(champs []string, position string) map[string][]meta.Counter {
	return l.tables4(champs, position, true)
}

func (l *Live) tables4(champs []string, position string, urgent bool) map[string][]meta.Counter {
	out := map[string][]meta.Counter{}
	for _, c := range champs {
		l.mu.Lock()
		t, ok := l.tables[c+"/"+position]
		l.mu.Unlock()
		if ok {
			out[c] = t
		} else {
			l.fetchTable(c, position, urgent)
		}
	}
	return out
}

func containsKey(keys []string, k string) bool {
	for _, x := range keys {
		if norm(x) == norm(k) {
			return true
		}
	}
	return false
}

// pickOrHover is a member's champion: the pick or hover, else the pick
// declared before their turn (0 for none).
func pickOrHover(m lcu.Member) int {
	if m.ChampionID != 0 {
		return m.ChampionID
	}
	return m.ChampionPickIntent
}

// transient reports whether err is worth retrying: anything but OP.GG
// answering that it has no data or won't serve the request, or Live
// shutting down.
func (l *Live) transient(err error) bool {
	return err != nil && !errors.Is(err, meta.ErrNoData) && !errors.Is(err, meta.ErrRefused) && l.ctx.Err() == nil
}

// failed notes a transient OP.GG failure for the board and logs it.
func (l *Live) failed(what string, err error) {
	l.Log.Printf("OP.GG %s: %v (retrying in %s)", what, err, RetryEvery)
	l.mu.Lock()
	l.trouble = "OP.GG didn't answer for " + what + "; retrying."
	l.mu.Unlock()
}

// fine clears the board's OP.GG warning after a fetch that worked.
func (l *Live) fine() {
	l.mu.Lock()
	l.trouble = ""
	l.mu.Unlock()
}

func (l *Live) fetchTable(champ, position string, urgent bool) {
	k := "table/" + champ + "/" + position
	l.enqueue(k, urgent, func() bool {
		t, err := l.Meta.MatchupTable(l.ctx, champ, position)
		if l.transient(err) {
			// Not stored: still "loading" on the board, and fetched
			// again after RetryEvery.
			l.failed(l.name(champ)+"'s "+meta.PositionName(position)+" matchups", err)
			return false
		}
		if l.ctx.Err() != nil {
			return false
		}
		l.fine()
		l.mu.Lock()
		l.tables[champ+"/"+position] = t // nil when OP.GG has none: scored without matchups
		l.mu.Unlock()
		return true
	})
}

func (l *Live) fetchRunes(champ, opp, position string, urgent bool) {
	k := "runes/" + champ + "/" + opp + "/" + position
	l.enqueue(k, urgent, func() bool {
		r := runeResult{}
		var merr error
		if opp != "" {
			m, err := l.Meta.Matchup(l.ctx, champ, opp, position)
			if err == nil && len(m.Runes) > 0 {
				r = runeResult{page: m.Runes[0], build: m.Build, vs: opp, ok: true}
			}
			if l.transient(err) {
				merr = err
			}
		}
		if !r.ok {
			a, err := l.Meta.Analysis(l.ctx, champ, position)
			if err == nil && len(a.Runes.Primary) > 0 {
				r = runeResult{page: a.Runes, build: a.Build, ok: true}
			}
			if l.transient(err) {
				l.failed(l.name(champ)+"'s rune page", err)
				return false
			}
		}
		if l.ctx.Err() != nil {
			return false
		}
		if merr != nil {
			// The matchup page failed but the usual one came: show that
			// meanwhile, and try the matchup again. (Names first: name
			// takes l.mu.)
			me, them := l.name(champ), l.name(opp)
			l.Log.Printf("OP.GG matchup %s vs %s: %v (retrying in %s)", me, them, merr, RetryEvery)
			l.mu.Lock()
			if r.ok {
				l.runes[champ+"//"+position] = r
			}
			l.trouble = "OP.GG didn't answer for " + me + "'s matchup rune page; retrying."
			l.mu.Unlock()
			return false
		}
		l.mu.Lock()
		l.trouble = ""
		l.runes[champ+"/"+opp+"/"+position] = r
		l.mu.Unlock()
		return true
	})
}

// enqueue runs f in the background once per key, then refreshes the
// suggestions with what it fetched. Urgent jobs run before the rest. When
// f reports it didn't get an answer, the key is free to be queued again
// after RetryEvery (the next update or the refresh then does).
func (l *Live) enqueue(key string, urgent bool, f func() bool) {
	l.mu.Lock()
	if l.pending == nil || l.pending[key] {
		l.mu.Unlock()
		return
	}
	l.pending[key] = true
	q := l.queue
	if urgent {
		q = l.urgent
	}
	l.mu.Unlock()
	job := func() {
		if !f() {
			time.AfterFunc(RetryEvery, func() {
				l.mu.Lock()
				delete(l.pending, key)
				l.mu.Unlock()
				l.refresh()
			})
		}
		l.refresh()
	}
	select {
	case q <- job:
	default: // queue full: drop it and allow a later retry
		l.mu.Lock()
		delete(l.pending, key)
		l.mu.Unlock()
	}
}

// pool is every champion I've played MinGames+ times in position.
func (l *Live) pool(position string) []string {
	role := meta.Role(position)
	n := map[string]int{}
	var order []string
	for _, g := range l.Games {
		if g.Remake || g.Role != role {
			continue
		}
		if n[g.Champion] == 0 {
			order = append(order, g.Champion)
		}
		n[g.Champion]++
	}
	var out []string
	for _, c := range order {
		if n[c] >= max(l.MinGames, 1) {
			out = append(out, c)
		}
	}
	return out
}

// mainPosition is the lane I've played most, for blind pick where the
// client assigns none.
func (l *Live) mainPosition() string {
	n := map[string]int{}
	best, bn := "", 0
	for _, g := range l.Games {
		if g.Remake {
			continue
		}
		n[g.Role]++
		if n[g.Role] > bn {
			best, bn = g.Role, n[g.Role]
		}
	}
	return meta.Position(best)
}

func likelyLaner(o RoleOdds, position string) string {
	best, bp := "", LikelyOdds
	for i, p := range o.Lane(position) {
		if o.Champions[i] != "" && p >= bp {
			best, bp = o.Champions[i], p
		}
	}
	return best
}

func (l *Live) key(id int) string {
	if id <= 0 {
		return ""
	}
	if l.Key != nil {
		return l.Key(id)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.champs[id].Key
}

func (l *Live) name(key string) string {
	if l.Name != nil {
		if n := l.Name(key); n != "" {
			return n
		}
	}
	l.mu.Lock()
	n := l.names[key]
	l.mu.Unlock()
	if n != "" {
		return n
	}
	return key
}

// clientPosition maps the client's assignedPosition to OP.GG's position.
func clientPosition(p string) string {
	switch p {
	case "top", "jungle":
		return p
	case "middle":
		return "mid"
	case "bottom":
		return "adc"
	case "utility":
		return "support"
	}
	return ""
}
