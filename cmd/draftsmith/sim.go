package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rojoloco04/draftsmith/internal/analysis"
	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/draft"
	"github.com/rojoloco04/draftsmith/internal/fixture"
	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/meta"
	"github.com/rojoloco04/draftsmith/internal/riot"
	"github.com/rojoloco04/draftsmith/internal/sim"
	"github.com/rojoloco04/draftsmith/internal/store"
	"github.com/rojoloco04/draftsmith/internal/watch"
	"github.com/rojoloco04/draftsmith/internal/web"
)

// cmdSim runs the dashboard against a fake League client, game and
// OP.GG, and plays scenarios through it: queue, champ select, the game,
// its summary, and OP.GG misbehaving. Each step's page is checked,
// saved and (with Edge or Chrome installed) screenshotted, and a report
// says how it went. It works on a copy of the archive's index; nothing
// in the data directory is changed, and nothing goes to Riot or OP.GG
// (OP.GG's answers are replayed from the index's cache).
func cmdSim(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sim", flag.ExitOnError)
	data := fs.String("data", env("DRAFTSMITH_DATA", "data"), "archive directory to copy (its index and OP.GG cache)")
	synthetic := fs.Bool("synthetic", false, "use a small synthetic archive and the recorded test OP.GG data instead of yours")
	names := fs.String("scenario", "all", "scenarios to run, comma separated (all for every one)")
	out := fs.String("out", "", "where to write the report, pages and screenshots (default: a new folder in the temp dir)")
	shots := fs.Bool("shots", true, "screenshot each step (needs Edge or Chrome)")
	lane := fs.String("lane", "", "my lane in the drafts: top, jungle, middle, bottom or utility (default: the one I play most)")
	theme := fs.String("theme", "dark", "dashboard theme for the screenshots: dark or light")
	delay := fs.Duration("opgg-delay", 250*time.Millisecond, "how long each fake OP.GG answer takes")
	list := fs.Bool("list", false, "list the scenarios and exit")
	fs.Parse(args)

	if *list {
		for _, s := range sim.Scenarios() {
			fmt.Printf("%-28s %s\n", s.Name, s.About)
		}
		return nil
	}
	scens, err := sim.Find(*names)
	if err != nil {
		return err
	}
	if *out == "" {
		*out = filepath.Join(os.TempDir(), "draftsmith-sim-"+time.Now().Format("20060102-150405"))
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	logf, err := os.Create(filepath.Join(*out, "app.log"))
	if err != nil {
		return err
	}
	defer logf.Close()

	src := simSource{data: *data, synthetic: *synthetic}
	pristine := filepath.Join(*out, "data")
	bodies, err := src.prepare(ctx, pristine)
	if err != nil {
		return fmt.Errorf("preparing the simulated archive: %w", err)
	}
	opt := sim.Options{Out: *out, Progress: func(r sim.Result) {
		mark := "ok  "
		if !r.OK {
			mark = "FAIL"
		}
		fmt.Printf("  %s %-52s %5.1fs\n", mark, r.Step, r.Took.Seconds())
		for _, p := range r.Problems {
			fmt.Printf("       %s\n", p)
		}
	}}
	if *shots {
		if b := sim.Browser(); b != "" {
			opt.Shoot = sim.Shooter(b, filepath.Join(*out, "browser-profile"))
		} else {
			fmt.Println("no Edge or Chrome found: no screenshots")
		}
	}
	var all []sim.Result
	for _, sc := range scens {
		fmt.Printf("%s: %s\n", sc.Name, sc.About)
		res, err := runScenario(ctx, sc, simSetup{
			pristine: pristine, dir: filepath.Join(*out, "run-"+sc.Name), bodies: bodies, lane: *lane, theme: *theme,
			delay: *delay, synthetic: *synthetic, logger: log.New(logf, sc.Name+" ", log.LstdFlags|log.Lmicroseconds),
		}, opt)
		if err != nil {
			return fmt.Errorf("%s: %w", sc.Name, err)
		}
		all = append(all, res...)
	}
	rep, err := os.Create(filepath.Join(*out, "report.md"))
	if err != nil {
		return err
	}
	failed := sim.Report(rep, "Draftsmith simulation", all)
	rep.Close()
	fmt.Printf("\n%d steps, %d failed. Report: %s\n", len(all), failed, filepath.Join(*out, "report.md"))
	if failed > 0 {
		return fmt.Errorf("%d steps failed", failed)
	}
	return nil
}

// simSource is the archive a simulation starts from.
type simSource struct {
	data      string // the real data directory, copied
	synthetic bool   // or a synthetic archive
	// testdata is internal/opgg/testdata, for synthetic OP.GG answers.
	testdata string
}

// prepare builds the archive in dir (its index without OP.GG's cache,
// so every OP.GG answer goes through the fake) and returns the OP.GG
// answers to replay.
func (src simSource) prepare(ctx context.Context, dir string) (map[string]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if src.synthetic {
		td := src.testdata
		if td == "" {
			td = filepath.Join(sourceDir(), "internal", "opgg", "testdata")
		}
		bodies, err := sim.Testdata(td)
		if err != nil {
			return nil, err
		}
		s, err := store.Open(dir)
		if err != nil {
			return nil, err
		}
		if err := fixture.Archive(s, syntheticGames(), false); err != nil {
			return nil, err
		}
		return bodies, nil
	}
	index := filepath.Join(src.data, db.FileName)
	if _, err := os.Stat(index); err != nil {
		return nil, fmt.Errorf("no index at %s (run Draftsmith once, or use --synthetic)", index)
	}
	bodies, err := sim.LoadCache(index)
	if err != nil {
		return nil, err
	}
	// A consistent copy even while Draftsmith runs on the original.
	if err := vacuumInto(ctx, index, filepath.Join(dir, db.FileName)); err != nil {
		return nil, err
	}
	for _, f := range []string{"state.json"} {
		if b, err := os.ReadFile(filepath.Join(src.data, f)); err == nil {
			os.WriteFile(filepath.Join(dir, f), b, 0o644)
		}
	}
	if err := copyTree(filepath.Join(src.data, "ranks"), filepath.Join(dir, "ranks")); err != nil {
		return nil, err
	}
	return bodies, nil
}

// syntheticGames is a small mid laner's archive that the recorded test
// OP.GG data covers: Galio and Vladimir in my pool.
func syntheticGames() []fixture.Spec {
	var out []fixture.Spec
	start := time.Now().Add(-30 * 24 * time.Hour).UnixMilli()
	add := func(champ, opp string, wins, losses int) {
		for i := 0; i < wins+losses; i++ {
			out = append(out, fixture.Spec{ID: fmt.Sprintf("NA1_%d", 9000+len(out)), StartMs: start + int64(len(out))*3_600_000,
				Champion: champ, Opponent: opp, Position: "MIDDLE", Win: i < wins, Kills: 6, Deaths: 3, Assists: 7})
		}
	}
	add("Galio", "Katarina", 6, 2)
	add("Vladimir", "Ahri", 3, 1)
	add("Ahri", "Zed", 2, 1)
	return out
}

// vacuumInto copies a SQLite database consistently.
func vacuumInto(ctx context.Context, from, to string) error {
	abs, err := filepath.Abs(from)
	if err != nil {
		return err
	}
	d, err := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?mode=ro")
	if err != nil {
		return err
	}
	defer d.Close()
	os.Remove(to)
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, to); err != nil {
		return err
	}
	w, err := sql.Open("sqlite", to)
	if err != nil {
		return err
	}
	defer w.Close()
	_, err = w.ExecContext(ctx, `DELETE FROM meta_cache`)
	return err
}

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, e os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if e.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		o, err := os.Create(dst)
		if err != nil {
			return err
		}
		defer o.Close()
		_, err = io.Copy(o, in)
		return err
	})
}

// simSetup is one scenario's fresh app.
type simSetup struct {
	pristine, dir string
	bodies        map[string]string
	lane, theme   string
	delay         time.Duration
	synthetic     bool
	logger        *log.Logger
	// fast shortens the app's retry waits, for tests.
	fast bool
}

// runScenario starts the app on a fresh copy of the archive with new
// fakes, plays sc, and stops the app.
func runScenario(ctx context.Context, sc sim.Scenario, su simSetup, opt sim.Options) ([]sim.Result, error) {
	os.RemoveAll(su.dir)
	if err := copyTree(su.pristine, su.dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	op := sim.NewOPGG(su.bodies)
	op.Delay = su.delay
	if su.synthetic {
		op.Invert, op.AnyAnalysis = true, true
	}
	client, game := sim.NewClient(), sim.NewGame()
	defer game.Close()
	w := &sim.World{Client: client, Game: game, OPGG: op, Me: "Me#SIM"}

	// The world's champions, read before any fault is set.
	s, err := store.Open(su.dir)
	if err != nil {
		return nil, err
	}
	st, err := s.LoadState()
	if err != nil {
		return nil, err
	}
	d, err := db.OpenDir(ctx, su.dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if _, err := d.Index(ctx, s, st.PUUIDs()); err != nil {
		return nil, fmt.Errorf("indexing: %w", err)
	}
	if err := simWorld(ctx, w, d, op, su.lane); err != nil {
		return nil, err
	}
	if sc.Setup != nil {
		sc.Setup(w)
	}

	// The app, as serve builds it, without sync and with the fakes.
	logger := su.logger
	srv, err := web.New(d, webAccounts(st), logger)
	if err != nil {
		return nil, err
	}
	srv.SetStatus(func(s *web.Status) { s.LastSync = st.LastSync(); s.SyncDisabled = "simulation" })
	srv.SetTheme(su.theme)
	srv.SetVersion(buildVersion())
	m := meta.NewWith(d, func() meta.Caller { return op }, time.Now)
	srv.SetMeta(m)
	ctl := newSyncControl()
	ctl.off = true
	ctl.markReady()
	lobbies := newLobbyFetcher(ctl, s, d, logger)
	games := newLiveGames(ctl, s, d, m, srv, logger)
	if !su.synthetic {
		web.FetchItems()
	}
	srv.WatchStarted("")
	srv.SetRuneImporter(client.ImportRunes, true)
	w.PostGame = func() string {
		g, _, err := d.GamePage(ctx, db.GameFilter{}, 0, 1)
		if err != nil || len(g) == 0 {
			return ""
		}
		srv.SetPostGame(g[0].MatchID)
		return g[0].MatchID
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	hs := &http.Server{Handler: srv.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go hs.Serve(ln)
	defer hs.Close()
	w.Base = "http://" + ln.Addr().String()

	o := watchOpts{minGames: 2, suggest: true, onBoard: srv.WatchBoard, poll: 300 * time.Millisecond}
	go followClient(ctx, follow{
		ctl: ctl, d: d, m: m, srv: srv, lobbies: lobbies, games: games, opts: o, logger: logger,
		discover: client.Discover, connect: func(lcu.Credentials) watch.Client { return client },
		game: game.Client(), champPoll: 300 * time.Millisecond, gamePoll: 300 * time.Millisecond,
	})
	return sim.Run(ctx, w, sc, opt), nil
}

// simWorld picks the champions scenarios draft with: my pool in my lane
// from the archive, enemy laners OP.GG has matchup tables for, and others
// to fill the teams and bans.
func simWorld(ctx context.Context, w *sim.World, d *db.DB, op *sim.OPGG, lane string) error {
	champs, err := meta.NewWith(memMeta{}, func() meta.Caller { return op }, time.Now).Champions(ctx)
	if err != nil {
		return fmt.Errorf("champion table: %w", err)
	}
	byKey := map[string]meta.Champion{}
	for _, c := range champs.List {
		byKey[c.Key] = c
	}
	w.ID = func(k string) int { return byKey[k].ID }
	w.Name = func(k string) string {
		if c, ok := byKey[k]; ok {
			return c.Name
		}
		return k
	}
	games, err := d.Games(ctx, db.GameFilter{Queue: riot.QueueSoloDuo, NoRemakes: true})
	if err != nil {
		return err
	}
	role := map[string]string{"top": "TOP", "jungle": "JUNGLE", "middle": "MIDDLE", "bottom": "BOTTOM", "utility": "UTILITY"}
	if lane == "" {
		lane = mostPlayedLane(games)
	}
	if role[lane] == "" {
		return fmt.Errorf("unknown lane %q", lane)
	}
	w.Lane = lane
	n := map[string]int{}
	for _, g := range games {
		if g.Role == role[lane] && byKey[g.Champion].ID != 0 {
			n[g.Champion]++
		}
	}
	for k, c := range n {
		if c >= 2 {
			w.Pool = append(w.Pool, k)
		}
	}
	sort.Slice(w.Pool, func(i, j int) bool {
		if n[w.Pool[i]] != n[w.Pool[j]] {
			return n[w.Pool[i]] > n[w.Pool[j]]
		}
		return w.Pool[i] < w.Pool[j]
	})
	if len(w.Pool) < 2 {
		return fmt.Errorf("need two champions with 2+ games in %s, have %v", lane, w.Pool)
	}
	inPool := map[string]bool{}
	for _, k := range w.Pool {
		inPool[k] = true
	}
	position := meta.Position(role[lane])
	// Enemy laners: champions OP.GG has a matchup table for in my lane
	// (from my own drafts), or, with synthetic data, the opponents my
	// pool's tables name.
	var enemies []string
	for _, k := range op.Keys("matchup/") {
		parts := strings.Split(k, "/")
		if len(parts) == 4 && parts[3] == position && parts[1] == parts[2] {
			for _, c := range champs.List {
				if strings.EqualFold(normKey(c.Key), parts[1]) && !inPool[c.Key] {
					enemies = append(enemies, c.Key)
				}
			}
		}
	}
	sort.Strings(enemies)
	if len(enemies) == 0 {
		for _, k := range op.Keys("matchup/") {
			parts := strings.Split(k, "/")
			if len(parts) == 4 && parts[3] == position && parts[1] != parts[2] {
				for _, c := range champs.List {
					if strings.EqualFold(normKey(c.Key), parts[2]) && !inPool[c.Key] {
						enemies = append(enemies, c.Key)
					}
				}
			}
		}
	}
	if len(enemies) == 0 {
		return fmt.Errorf("no OP.GG matchup table for any %s laner outside my pool; play a draft with Draftsmith running first", lane)
	}
	w.Enemies = enemies
	used := map[string]bool{}
	for _, k := range append(append([]string{}, w.Pool...), enemies...) {
		used[k] = true
	}
	// The first suggestion in an empty draft, worked out as Live does.
	wins := 0
	for _, g := range games {
		if g.Win {
			wins++
		}
	}
	tlFirst, err := meta.NewWith(memMeta{}, func() meta.Caller { return op }, time.Now).TierList(ctx)
	if err != nil {
		return fmt.Errorf("tier list: %w", err)
	}
	if sug := draft.Suggest(draft.Input{Position: position, Games: games, Base: float64(wins) / float64(max(len(games), 1)), MinGames: 2,
		TierList: tlFirst, Odds: draft.Roles(tlFirst, []string{"", "", "", "", ""}, nil)}); len(sug) > 0 {
		w.Top = sug[0].Champion
	}
	if w.Top == "" {
		return fmt.Errorf("no suggestion for an empty draft in %s", lane)
	}
	// Champions by the lane they're played in most, most played first.
	tl, err := meta.NewWith(memMeta{}, func() meta.Caller { return op }, time.Now).TierList(ctx)
	if err != nil {
		return fmt.Errorf("tier list: %w", err)
	}
	main := map[string]meta.TierEntry{}
	for _, e := range tl.Entries {
		if e.Key != "" && e.Play > main[e.Key].Play {
			main[e.Key] = e
		}
	}
	w.Laners = map[string][]string{}
	for _, l := range sim.Lanes {
		pos := meta.Position(role[l])
		var ks []string
		for k, e := range main {
			if e.Position == pos && !used[k] && byKey[k].ID != 0 {
				ks = append(ks, k)
			}
		}
		sort.Slice(ks, func(i, j int) bool { return main[ks[i]].Play > main[ks[j]].Play })
		if len(ks) < 2 {
			return fmt.Errorf("the tier list has too few %s champions", l)
		}
		w.Laners[l] = ks[:2]
		used[ks[0]], used[ks[1]] = true, true
	}
	// Fillers in a fixed order, so runs repeat.
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !used[k] {
			w.Fillers = append(w.Fillers, k)
		}
	}
	if len(w.Fillers) < 8 {
		return fmt.Errorf("too few champions to fill a draft")
	}
	return nil
}

func normKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func mostPlayedLane(games []analysis.Game) string {
	n := map[string]int{}
	for _, g := range games {
		n[g.Role]++
	}
	best := "MIDDLE"
	for r, c := range n {
		if c > n[best] {
			best = r
		}
	}
	return map[string]string{"TOP": "top", "JUNGLE": "jungle", "MIDDLE": "middle", "BOTTOM": "bottom", "UTILITY": "utility"}[best]
}

// memMeta is an in-memory OP.GG cache.
type memMeta map[string]db.MetaEntry

func (m memMeta) MetaEntry(_ context.Context, key string) (db.MetaEntry, error) {
	if e, ok := m[key]; ok {
		return e, nil
	}
	return db.MetaEntry{}, db.ErrNotFound
}

func (m memMeta) PutMetaEntry(_ context.Context, e db.MetaEntry) error {
	m[e.Key] = e
	return nil
}

// sourceDir is the checkout this binary was built from (for the test
// OP.GG data), else the working directory.
func sourceDir() string {
	if dir, ok := checkoutDir(); ok {
		return dir
	}
	wd, _ := os.Getwd()
	return wd
}

// checkoutDir finds Draftsmith's source tree: next to the exe, or the
// working directory or one above it (tests run in cmd/draftsmith).
func checkoutDir() (string, bool) {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		for i := 0; i < 3; i++ {
			dirs = append(dirs, wd)
			wd = filepath.Dir(wd)
		}
	}
	for _, d := range dirs {
		if isCheckout(d) {
			return d, true
		}
	}
	return "", false
}
