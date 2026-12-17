package sim

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rojoloco04/draftsmith/internal/opgg"

	_ "modernc.org/sqlite" // the "sqlite" driver, for LoadCache
)

// OPGG is a fake OP.GG MCP server. It answers from recorded responses
// (keyed the way meta caches them) with a delay, and can be made to fail
// for a while, every so often, or to answer slowly. Questions it has no
// answer for get OP.GG's own refusal, "Invalid position or champion
// specified", as the real server gives for a champion it has no stats
// for in a lane. Safe for concurrent use.
type OPGG struct {
	mu     sync.Mutex
	bodies map[string]string
	// Delay is how long each call takes.
	Delay time.Duration
	// Invert answers a champion's missing matchup table by turning the
	// recorded tables of other champions around (their rows against it),
	// so a synthetic archive can still show counters.
	Invert bool
	// AnyAnalysis answers a champion's missing analysis with any
	// recorded one (synthetic data has only a couple).
	AnyAnalysis bool

	downUntil time.Time
	failEvery int
	calls     int
	failed    int
}

// NewOPGG returns a fake answering from bodies (meta cache key -> body).
func NewOPGG(bodies map[string]string) *OPGG {
	return &OPGG{bodies: bodies}
}

// Down fails every call for d from now, as if OP.GG were unreachable.
func (o *OPGG) Down(d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.downUntil = time.Now().Add(d)
}

// Flaky fails every nth call (0 stops it).
func (o *OPGG) Flaky(n int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.failEvery = n
}

// Calls is how many calls were made, and how many of them failed.
func (o *OPGG) Calls() (n, failed int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.calls, o.failed
}

// Has reports whether a body is recorded under key.
func (o *OPGG) Has(key string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.bodies[key]
	return ok
}

// Keys are the recorded keys starting with prefix.
func (o *OPGG) Keys(prefix string) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []string
	for k := range o.bodies {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out
}

// CallTool answers one tool call.
func (o *OPGG) CallTool(ctx context.Context, name string, args map[string]any) (opgg.CallResult, error) {
	o.mu.Lock()
	o.calls++
	fail := time.Now().Before(o.downUntil) || (o.failEvery > 0 && o.calls%o.failEvery == 0)
	if fail {
		o.failed++
	}
	delay := o.Delay
	o.mu.Unlock()
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return opgg.CallResult{}, ctx.Err()
	}
	if fail {
		return opgg.CallResult{}, errors.New("opgg tools/call: HTTP 503: simulated outage")
	}
	if body, ok := o.answer(name, args); ok {
		return opgg.CallResult{Text: body}, nil
	}
	return opgg.CallResult{Text: "Invalid position or champion specified", IsError: true}, nil
}

func (o *OPGG) answer(tool string, args map[string]any) (string, bool) {
	arg := func(k string) string { s, _ := args[k].(string); return s }
	o.mu.Lock()
	defer o.mu.Unlock()
	switch tool {
	case "lol_list_champions":
		b, ok := o.bodies["champions"]
		return b, ok
	case "lol_list_lane_meta_champions":
		b, ok := o.bodies["tierlist"]
		return b, ok
	case "lol_get_champion_analysis":
		if k := o.firstKey("analysis/"+arg("champion")+"/"+arg("position")+"/", ""); k != "" {
			return o.bodies[k], true
		}
		if k := o.firstKey("analysis/", ""); o.AnyAnalysis && k != "" {
			return o.bodies[k], true
		}
	case "lol_get_lane_matchup_guide":
		me, opp, pos := arg("my_champion"), arg("opponent_champion"), arg("position")
		if b, ok := o.bodies["matchup/"+me+"/"+opp+"/"+pos]; ok {
			return b, true
		}
		// The table is the same in every guide for a champion; the
		// runes and tips are another matchup's.
		// Another opponent's guide first (it has runes; a mirror has
		// none), then the mirror.
		for k := range o.bodies {
			if strings.HasPrefix(k, "matchup/"+me+"/") && strings.HasSuffix(k, "/"+pos) && k != "matchup/"+me+"/"+me+"/"+pos {
				if best := o.firstKey("matchup/"+me+"/", "/"+pos); best == "matchup/"+me+"/"+me+"/"+pos {
					return o.bodies[k], true
				}
				break
			}
		}
		if k := o.firstKey("matchup/"+me+"/", "/"+pos); k != "" {
			return o.bodies[k], true
		}
		if o.Invert {
			return o.inverted(me, pos)
		}
	}
	return "", false
}

// firstKey is the first recorded key (in sort order, so answers are
// repeatable) with prefix and suffix, "" if none.
func (o *OPGG) firstKey(prefix, suffix string) string {
	best := ""
	for k := range o.bodies {
		if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, suffix) && (best == "" || k < best) {
			best = k
		}
	}
	return best
}

// inverted builds champ's matchup table in pos from the other recorded
// tables' rows against it.
func (o *OPGG) inverted(champ, pos string) (string, bool) {
	type row struct {
		Name string `json:"champion_name"`
		Play int    `json:"play"`
		Win  int    `json:"win"`
	}
	var rows []row
	seen := map[string]bool{}
	for k, body := range o.bodies {
		parts := strings.Split(k, "/")
		if len(parts) != 4 || parts[0] != "matchup" || parts[3] != pos || seen[parts[1]] || parts[1] == champ {
			continue
		}
		var resp struct {
			MyChampion string `json:"my_champion"`
			Data       struct {
				Counters []row `json:"counters"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(body), &resp) != nil || resp.MyChampion == "" {
			continue
		}
		for _, r := range resp.Data.Counters {
			if normKey(r.Name) == champ {
				seen[parts[1]] = true
				rows = append(rows, row{Name: resp.MyChampion, Play: r.Play, Win: r.Play - r.Win})
			}
		}
	}
	if len(rows) == 0 {
		return "", false
	}
	b, _ := json.Marshal(map[string]any{"position": pos, "data": map[string]any{"counters": rows}})
	return string(b), true
}

// normKey is meta's spelling of a champion in requests ("Cho'Gath" ->
// "CHOGATH").
func normKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// LoadCache reads every recorded OP.GG response from a Draftsmith index
// (its meta_cache table), opened read-only.
func LoadCache(dbPath string) (map[string]string, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	d, err := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	rows, err := d.Query(`SELECT key, body FROM meta_cache`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, b string
		if err := rows.Scan(&k, &b); err != nil {
			return nil, err
		}
		out[k] = b
	}
	return out, rows.Err()
}

// Testdata is the OP.GG responses recorded in internal/opgg/testdata
// (dir), keyed as meta caches them: the tier list, champion list, Ahri's
// and Galio's mid analysis, and Galio's mid matchups.
func Testdata(dir string) (map[string]string, error) {
	files := map[string]string{
		"champions":                  "champions.txt",
		"tierlist":                   "tierlist_all.txt",
		"analysis/AHRI/mid/x":        "analysis_ahri_mid.txt",
		"analysis/GALIO/mid/x":       "analysis_galio_mid_build.txt",
		"matchup/GALIO/KATARINA/mid": "matchup_galio_katarina_mid.json",
		"matchup/GALIO/GALIO/mid":    "matchup_galio_mirror_mid.json",
	}
	out := map[string]string{}
	for k, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return nil, fmt.Errorf("sim testdata: %w", err)
		}
		out[k] = string(b)
	}
	return out, nil
}
