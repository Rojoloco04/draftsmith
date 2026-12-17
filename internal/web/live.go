package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/lcu"
	"github.com/rojoloco04/draftsmith/internal/liveclient"
	"github.com/rojoloco04/draftsmith/internal/ranks"
	"github.com/rojoloco04/draftsmith/internal/scout"
)

// itemInfo is an item's name and total cost from Data Dragon.
type itemInfo struct {
	Name string
	Gold int
}

// itemCatalog fetches Data Dragon's item table once per version, in the
// background. Until it arrives (or with fetching off, as in tests) items
// are known by id only.
type itemCatalog struct {
	mu       sync.Mutex
	on       bool
	byVer    map[string]map[int]itemInfo
	fetching map[string]bool
	// retryAt holds off another fetch of a version that just failed.
	retryAt map[string]time.Time
}

var items = &itemCatalog{byVer: map[string]map[int]itemInfo{}, fetching: map[string]bool{}, retryAt: map[string]time.Time{}}

// FetchItems turns on reading item names and costs from Data Dragon.
func FetchItems() {
	items.mu.Lock()
	items.on = true
	items.mu.Unlock()
}

// enabled reports whether Data Dragon may be called (FetchItems was).
func (c *itemCatalog) enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.on
}

// lookup returns what's known about an item for a patch ("16.23"),
// starting a fetch of that patch's table if needed.
func (c *itemCatalog) lookup(id int, patch string) (itemInfo, bool) {
	ver := ddVersion(patch)
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.byVer[ver]; ok {
		it, ok := t[id]
		return it, ok
	}
	if c.on && !c.fetching[ver] && time.Now().After(c.retryAt[ver]) {
		c.fetching[ver] = true
		go c.fetch(ver)
	}
	return itemInfo{}, false
}

// await waits up to d for a patch's table while it's being fetched, so a
// page's item names don't render as ids on its first view.
func (c *itemCatalog) await(ctx context.Context, patch string, d time.Duration) {
	ver := ddVersion(patch)
	c.lookup(0, patch) // starts the fetch
	deadline := time.Now().Add(d)
	for {
		c.mu.Lock()
		_, have := c.byVer[ver]
		busy := c.fetching[ver]
		c.mu.Unlock()
		if have || !busy || time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (c *itemCatalog) fetch(ver string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	t, err := fetchItemTable(ctx, ver)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.fetching, ver)
	if err != nil {
		// Try again on a lookup a while later, not in a loop.
		c.retryAt[ver] = time.Now().Add(5 * time.Minute)
		return
	}
	c.byVer[ver] = t
}

func fetchItemTable(ctx context.Context, ver string) (map[int]itemInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ddragonCDN+ver+"/data/en_US/item.json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("item table %s: HTTP %d", ver, resp.StatusCode)
	}
	var body struct {
		Data map[string]struct {
			Name string `json:"name"`
			Gold struct {
				Total int `json:"total"`
			} `json:"gold"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := map[int]itemInfo{}
	for k, v := range body.Data {
		if id, err := strconv.Atoi(k); err == nil {
			out[id] = itemInfo{Name: v.Name, Gold: v.Gold.Total}
		}
	}
	return out, nil
}

// itemName is an item's name for tooltips, "item <id>" until known.
func itemName(id int, patch string) string {
	if it, ok := items.lookup(id, patch); ok && it.Name != "" {
		return it.Name
	}
	return fmt.Sprintf("item %d", id)
}

// laneGold compares the item gold of the two players in one position.
type laneGold struct {
	Position string
	Mine     bool // my lane
	Ally     string
	Enemy    string
	AllyG    int
	EnemyG   int
}

// Diff is my side's lead in item gold.
func (l laneGold) Diff() float64 { return float64(l.AllyG - l.EnemyG) }

var laneOrder = []string{"TOP", "JUNGLE", "MIDDLE", "BOTTOM", "UTILITY"}

// laneGolds pairs players by position from the scoreboard. Items are
// valued at Data Dragon's total cost (the game's own price when the
// table isn't loaded).
func laneGolds(s *liveclient.Snapshot, patch string) []laneGold {
	me := s.Mine()
	if me == nil {
		return nil
	}
	value := func(p liveclient.Player) int {
		g := 0
		for _, it := range p.Items {
			n := max(it.Count, 1)
			if info, ok := items.lookup(it.ID, patch); ok && info.Gold > 0 {
				g += info.Gold * n
			} else {
				g += it.Price * n
			}
		}
		return g
	}
	var out []laneGold
	for _, pos := range laneOrder {
		var ally, enemy *liveclient.Player
		for i := range s.Players {
			p := &s.Players[i]
			if p.Position != pos {
				continue
			}
			if p.Team == me.Team {
				ally = p
			} else {
				enemy = p
			}
		}
		if ally == nil || enemy == nil {
			continue
		}
		out = append(out, laneGold{Position: pos, Mine: ally.RiotID == me.RiotID, Ally: ally.Champion, Enemy: enemy.Champion,
			AllyG: value(*ally), EnemyG: value(*enemy)})
	}
	return out
}

// benchView is my CS now against my usual on this champion at this
// minute.
type benchView struct {
	Champion string
	Minute   int
	CS       int
	UsualCS  float64
	Games    int
	OppCS    int // my lane opponent's, -1 if unknown
}

// Diff is CS above my usual.
func (b benchView) Diff() float64 { return float64(b.CS) - b.UsualCS }

// enrichLive fills the in-game extras that need the database: my CS
// against my usual at this minute.
func (s *Server) enrichLive(ctx context.Context, v *csView) {
	if v.Patch == "" && (v.Scout != nil || v.Live != nil) {
		if games, _, err := s.db.GamePage(ctx, db.GameFilter{}, 0, 1); err == nil && len(games) > 0 {
			v.Patch = games[0].Patch
		}
	}
	if v.Live != nil {
		v.Lanes = laneGolds(v.Live, v.Patch)
	}
	live := v.Live
	if live == nil || live.GameTime < 120 {
		return
	}
	me := live.Mine()
	if me == nil {
		return
	}
	champ := ""
	if v.Game != nil {
		champ = v.Game.Pick.Key
	}
	if champ == "" && v.Scout != nil {
		for _, p := range v.Scout.Players {
			if p.Me {
				champ = p.Champion
			}
		}
	}
	if champ == "" {
		champ = champKey(me.Champion) // the scoreboard has the display name
	}
	if champ == "" {
		return
	}
	minute := int(live.GameTime / 60)
	b, err := s.db.ChampAt(ctx, "", champ, minute)
	if err != nil || b.Games < 2 {
		return
	}
	v.Bench = &benchView{Champion: champ, Minute: minute, CS: me.Scores.CreepScore, UsualCS: b.CS, Games: b.Games, OppCS: -1}
	for _, p := range live.Players {
		if p.Team != me.Team && p.Position != "" && p.Position == me.Position {
			v.Bench.OppCS = p.Scores.CreepScore
		}
	}
}

// WatchScout shows the players in my game in progress.
func (s *Server) WatchScout(l scout.Lobby) {
	s.csUpdate(func(c *champSelect) bool {
		c.scout = &l
		return true
	})
}

// postGame is the last game archived right after it ended.
type postGame struct {
	ID string `json:"id"`
	// Ms is when it was announced (Unix ms): a page loaded after that
	// has it already.
	Ms int64 `json:"ms"`
}

// SetPostGame announces a game just archived after it ended: the in-game
// page shows its summary, and other pages offer it.
func (s *Server) SetPostGame(matchID string) {
	s.csUpdate(func(c *champSelect) bool {
		s.post = postGame{ID: matchID, Ms: time.Now().UnixMilli()}
		c.postWait = false
		return true
	})
}

// PostGameWaiting says whether a game that just ended is still being
// looked for on Riot's side, for the in-game page.
func (s *Server) PostGameWaiting(on bool) {
	s.csUpdate(func(c *champSelect) bool {
		if c.postWait == on {
			return false
		}
		c.postWait = on
		return true
	})
}

// DataChanged tells open pages that the index has new games or standings,
// so the stats pages reload.
func (s *Server) DataChanged() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dataMs = time.Now().UnixMilli()
}

// updates is what open pages poll for: the latest post-game summary, when
// the data last changed, and whether a draft or game is on (the champ
// select page then keeps showing it rather than opening the summary).
type updates struct {
	Post postGame `json:"post"`
	Data int64    `json:"data"`
	Busy bool     `json:"busy"`
	// Phase is "select", "game" or "" (neither), for the Live tab's dot
	// and for moving to champ select when one starts.
	Phase string `json:"phase"`
}

func (s *Server) updatesHandler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	u := updates{Post: s.post, Data: s.dataMs, Busy: s.cs.phase == lcu.PhaseChampSelect || inGame(s.cs.phase)}
	switch {
	case s.cs.phase == lcu.PhaseChampSelect:
		u.Phase = "select"
	case inGame(s.cs.phase):
		u.Phase = "game"
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(u)
}

// scoutTeam is one side of the game for the scout card.
type scoutTeam struct {
	Ally    bool
	AvgTier string
	Avg     string // "E2"; "" with nobody ranked
	AvgN    int
	Players []scoutPlayer
}

// scoutPlayer is one player for the scout card, ready to print.
type scoutPlayer struct {
	scout.Player
	RankRow *db.PlayerRank
	// MasteryText is "M7 · 312k", or "" when unread.
	MasteryText string
	Group       int // premade group on this team (1 or 2), for the colored marker
}

func newScoutTeams(l *scout.Lobby) []scoutTeam {
	var out []scoutTeam
	for _, ally := range []bool{true, false} {
		t := scoutTeam{Ally: ally}
		tier, div, n := l.Average(ally)
		if n > 0 {
			t.AvgTier, t.Avg, t.AvgN = tier, ranks.Short(tier, div), n
		}
		// Premade groups are numbered across the lobby; number them
		// within the team so the two marker colors cover both groups a
		// team of five can have.
		groups := map[int]int{}
		for _, p := range l.Players {
			if p.Ally != ally {
				continue
			}
			sp := scoutPlayer{Player: p}
			if p.Premade > 0 {
				if groups[p.Premade] == 0 {
					groups[p.Premade] = len(groups) + 1
				}
				sp.Group = groups[p.Premade]
			}
			if r := p.Rank(l.Queue); r != nil {
				sp.RankRow = &db.PlayerRank{Tier: r.Tier, Division: r.Rank, LP: r.LeaguePoints, Wins: r.Wins, Losses: r.Losses}
			}
			if m := p.Mastery; m != nil {
				sp.MasteryText = fmt.Sprintf("M%d · %s", m.ChampionLevel, compactNum(m.ChampionPoints))
			}
			t.Players = append(t.Players, sp)
		}
		out = append(out, t)
	}
	return out
}

// compactNum is 312k, 1.2M.
func compactNum(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return strconv.Itoa(n)
}
