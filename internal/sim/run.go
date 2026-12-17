package sim

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// World is one simulated setup: the fakes, the running dashboard, and the
// champions a scenario can draft with, picked from the archive so the
// suggestions make sense.
type World struct {
	Client *Client
	Game   *Game
	OPGG   *OPGG
	Base   string // the dashboard's URL
	Lane   string // my lane, the client's spelling ("middle")
	// Top is the champion Draftsmith should suggest first in an empty
	// draft (worked out the way Live does, from the archive and the tier
	// list).
	Top string
	// Pool are my champions in Lane, most played first (Riot keys);
	// Enemies laners there with an OP.GG matchup table, none of them in
	// Pool; Fillers champions for bans. By lane (client spelling), Laners
	// are champions mostly played there, for the other slots, so the
	// enemy's lanes come out the way a real draft's would.
	Pool, Enemies, Fillers []string
	Laners                 map[string][]string
	ID                     func(key string) int
	Name                   func(key string) string
	// PostGame announces my latest archived game as the one just played,
	// as the sync after a game does, and returns its id.
	PostGame func() string
	// Me is my Riot ID in the fake game.
	Me string
}

// N is a champion's display name.
func (w *World) N(key string) string { return w.Name(key) }

// NewDraft starts a draft in my lane on blue side or red.
func (w *World) NewDraft(blue bool) *Draft { return NewDraft(w.Lane, blue, w.ID) }

// Step is one thing that happens, and what the page should show after.
type Step struct {
	Name string
	Do   func(w *World)
	// Page is checked once Do is done ("" checks nothing). Within Wait
	// (default 10s) it must show every Want and no Not, matched against
	// its visible text with whitespace collapsed.
	Page      string
	Want, Not func(w *World) []string
	Wait      time.Duration
	// Check, if set, runs once the page is right.
	Check func(w *World) error
	// Width and Height size its screenshot (default 1280 by 1700).
	Width, Height int
}

// Scenario is a run through the app from a fresh start.
type Scenario struct {
	Name, About string
	// Setup runs before the app starts (OP.GG faults, say).
	Setup func(w *World)
	Steps []Step
}

// Options say where results go.
type Options struct {
	// Out is where each step's page (HTML and text) and screenshot are
	// written ("" keeps nothing).
	Out string
	// Shoot screenshots a URL into a PNG (nil: no screenshots).
	Shoot func(ctx context.Context, url, file string, width, height int) error
	// Progress, if set, hears about each step as it finishes.
	Progress func(Result)
}

// Result is how one step went.
type Result struct {
	Scenario, Step, Page string
	OK                   bool
	Problems             []string
	Text                 string // the page's visible text
	Shot, HTML           string // files written, relative to Out
	Took                 time.Duration
}

// Run plays sc's steps against w in order. A failed step doesn't stop the
// rest: later steps often still say something.
func Run(ctx context.Context, w *World, sc Scenario, o Options) []Result {
	var out []Result
	for i, st := range sc.Steps {
		start := time.Now()
		r := Result{Scenario: sc.Name, Step: st.Name, Page: st.Page, OK: true}
		if st.Do != nil {
			st.Do(w)
		}
		if st.Page != "" {
			r.Text, r.Problems = settle(ctx, w, st)
			if len(r.Problems) == 0 && st.Check != nil {
				if err := st.Check(w); err != nil {
					r.Problems = append(r.Problems, err.Error())
				}
			}
			r.OK = len(r.Problems) == 0
			if o.Out != "" {
				base := fmt.Sprintf("%s-%02d", sc.Name, i+1)
				if body, err := get(ctx, w.Base+st.Page); err == nil {
					r.HTML = base + ".html"
					os.WriteFile(filepath.Join(o.Out, r.HTML), []byte(body), 0o644)
				}
				os.WriteFile(filepath.Join(o.Out, base+".txt"), []byte(r.Text+"\n"), 0o644)
				if o.Shoot != nil {
					wd, ht := st.Width, st.Height
					if wd == 0 {
						wd = 1280
					}
					if ht == 0 {
						ht = 1700
					}
					file := base + ".png"
					if err := o.Shoot(ctx, w.Base+st.Page, filepath.Join(o.Out, file), wd, ht); err != nil {
						r.Problems = append(r.Problems, "screenshot: "+err.Error())
					} else {
						r.Shot = file
					}
				}
			}
		}
		r.Took = time.Since(start)
		if o.Progress != nil {
			o.Progress(r)
		}
		out = append(out, r)
	}
	return out
}

// settle polls the page until it shows what the step wants, or Wait runs
// out, and returns its last text and what was wrong with it.
func settle(ctx context.Context, w *World, st Step) (string, []string) {
	wait := st.Wait
	if wait <= 0 {
		wait = 10 * time.Second
	}
	var want, not []string
	if st.Want != nil {
		want = st.Want(w)
	}
	if st.Not != nil {
		not = st.Not(w)
	}
	deadline := time.Now().Add(wait)
	for {
		body, err := get(ctx, w.Base+st.Page)
		var problems []string
		text := ""
		if err != nil {
			problems = append(problems, err.Error())
		} else {
			text = PageText(body)
			for _, s := range want {
				if !strings.Contains(text, s) {
					problems = append(problems, fmt.Sprintf("missing %q", s))
				}
			}
			for _, s := range not {
				if strings.Contains(text, s) {
					problems = append(problems, fmt.Sprintf("shows %q", s))
				}
			}
		}
		if len(problems) == 0 || time.Now().After(deadline) || ctx.Err() != nil {
			return text, problems
		}
		select {
		case <-ctx.Done():
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func get(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return string(b), fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return string(b), nil
}

var (
	reMain   = regexp.MustCompile(`(?s)<main[^>]*>(.*)</main>`)
	reNav    = regexp.MustCompile(`(?s)<nav class="nav".*?</nav>`)
	reScript = regexp.MustCompile(`(?s)<(script|style|template)[^>]*>.*?</(script|style|template)>`)
	reHidden = regexp.MustCompile(`(?s)<[a-z]+[^>]*\shidden[\s>][^<]*`)
	reTag    = regexp.MustCompile(`<[^>]+>`)
	reSpace  = regexp.MustCompile(`\s+`)
)

// PageText is a page's visible text with whitespace collapsed: the
// header's tabs (as "[tabs: ...]") and the main content, without the
// footer.
func PageText(body string) string {
	tabs := ""
	if m := reNav.FindString(body); m != "" {
		tabs = "[tabs: " + strings.TrimSpace(reSpace.ReplaceAllString(html.UnescapeString(reTag.ReplaceAllString(m, " ")), " ")) + "] "
	}
	if m := reMain.FindStringSubmatch(body); m != nil {
		body = m[1]
	}
	body = reScript.ReplaceAllString(body, " ")
	body = reHidden.ReplaceAllString(body, " ")
	body = reTag.ReplaceAllString(body, " ")
	return tabs + strings.TrimSpace(reSpace.ReplaceAllString(html.UnescapeString(body), " "))
}

// Browser finds Edge or Chrome for screenshots, "" if neither is there.
func Browser() string {
	for _, p := range []string{
		os.Getenv("DRAFTSMITH_SIM_BROWSER"),
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		"/usr/bin/chromium", "/usr/bin/google-chrome",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("msedge"); err == nil {
		return p
	}
	return ""
}

// Shooter screenshots pages with a headless browser, keeping its profiles
// under profileDir (so it never touches the real one). Each shot gets a
// profile of its own: a browser still closing from the last one holds
// its profile, and a new one started on it hands off and writes nothing.
func Shooter(browser, profileDir string) func(ctx context.Context, url, file string, width, height int) error {
	var mu sync.Mutex
	n := 0
	return func(ctx context.Context, url, file string, width, height int) error {
		mu.Lock()
		n++
		profile := filepath.Join(profileDir, fmt.Sprint(n))
		mu.Unlock()
		defer func() {
			// The browser's helpers may still be letting go of it.
			go func() { time.Sleep(10 * time.Second); os.RemoveAll(profile) }()
		}()
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		abs, err := filepath.Abs(file)
		if err != nil {
			return err
		}
		os.Remove(abs)
		cmd := exec.CommandContext(ctx, browser, "--headless=new", "--disable-gpu", "--hide-scrollbars", "--no-first-run",
			"--no-default-browser-check", "--disable-extensions", "--user-data-dir="+profile,
			fmt.Sprintf("--window-size=%d,%d", width, height), "--screenshot="+abs, url)
		hideWindow(cmd)
		out, err := cmd.CombinedOutput()
		// The launcher can exit before the process that renders the page
		// writes the file: wait for it to appear and stop growing.
		size := int64(-1)
		for {
			if fi, serr := os.Stat(abs); serr == nil && fi.Size() > 0 && fi.Size() == size {
				return nil
			} else if serr == nil {
				size = fi.Size()
			}
			select {
			case <-ctx.Done():
				if err != nil {
					return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
				}
				return fmt.Errorf("no screenshot written")
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
}

// Report writes results as markdown.
func Report(w io.Writer, title string, results []Result) (failed int) {
	fmt.Fprintf(w, "# %s\n\n", title)
	for _, r := range results {
		if !r.OK {
			failed++
		}
	}
	fmt.Fprintf(w, "%d steps, %d failed.\n", len(results), failed)
	scen := ""
	for _, r := range results {
		if r.Scenario != scen {
			scen = r.Scenario
			fmt.Fprintf(w, "\n## %s\n\n", scen)
		}
		mark := "ok"
		if !r.OK {
			mark = "FAIL"
		}
		fmt.Fprintf(w, "### [%s] %s (%s)\n\n", mark, r.Step, r.Took.Round(100*time.Millisecond))
		if r.Page != "" {
			fmt.Fprintf(w, "Page `%s`", r.Page)
			if r.Shot != "" {
				fmt.Fprintf(w, ", screenshot `%s`", r.Shot)
			}
			fmt.Fprintln(w)
			fmt.Fprintln(w)
		}
		for _, p := range r.Problems {
			fmt.Fprintf(w, "- %s\n", p)
		}
		if r.Text != "" {
			t := r.Text
			if len(t) > 900 {
				t = t[:900] + " …"
			}
			fmt.Fprintf(w, "\n> %s\n\n", t)
		}
	}
	return failed
}
