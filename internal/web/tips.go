package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rojoloco04/draftsmith/internal/db"
	"github.com/rojoloco04/draftsmith/internal/liveclient"
	"github.com/rojoloco04/draftsmith/internal/meta"
)

// laneTips is what the in-game page says about my lane opponent: OP.GG's
// notes on the matchup, Riot's tips for playing against the champion,
// its abilities' cooldowns, and my own record against it.
type laneTips struct {
	// Me and Opp are Riot keys; Position is OP.GG's lane.
	Me, Opp, Position string
	// FromDraft is set when the opponent is champ select's guess, not
	// the game's own lanes.
	FromDraft bool
	Loading   bool

	// OP.GG's matchup guide, empty when it has none.
	Tip, PlayStyle string
	// Advantage is "you", "them" or "even" in lane; "" if unknown.
	Advantage string
	// WinRate is my champion's into theirs, from Games games.
	WinRate float64
	Games   int

	// Riot's Data Dragon: tips against the champion, and its abilities.
	EnemyTips []string
	Abilities []ability

	// My record against it in this lane: on this champion, and on any.
	ChampGames, ChampWins int
	LaneGames, LaneWins   int

	// Spells are the opponent's summoner spells, from the game.
	Spells []string
}

// ability is one of the opponent's abilities.
type ability struct {
	Key, Name string
	Cooldown  string // "9/8.5/8/7.5/7" seconds, "" for none
}

// HasGuide reports whether OP.GG had anything on the matchup.
func (t laneTips) HasGuide() bool {
	return t.Tip != "" || t.PlayStyle != "" || t.Advantage != "" || t.Games > 0
}

// tipsTimeout caps one fetch of everything tips need.
const tipsTimeout = 25 * time.Second

// laneTipsFor returns the tips for my lane in the game v shows, starting
// their fetch the first time a matchup is seen. nil when my champion,
// my lane or my opponent isn't known.
func (s *Server) laneTipsFor(v *csView) *laneTips {
	me, opp, pos, fromDraft, spells := laneMatch(v)
	if me == "" || opp == "" || pos == "" {
		return nil
	}
	key := me + "/" + opp + "/" + pos
	s.mu.Lock()
	if s.tips == nil {
		s.tips = map[string]*laneTips{}
	}
	t, ok := s.tips[key]
	if !ok {
		t = &laneTips{Me: me, Opp: opp, Position: pos, Loading: true}
		s.tips[key] = t
		go s.fetchTips(key, me, opp, pos, v.Patch)
	}
	out := *t
	s.mu.Unlock()
	out.FromDraft, out.Spells = fromDraft, spells
	return &out
}

// laneMatch finds my champion and lane opponent: from the game's lanes
// when the scoreboard has them, else from champ select's likeliest laner.
// spells are the opponent's summoner spells when the scoreboard is read.
func laneMatch(v *csView) (me, opp, pos string, fromDraft bool, spells []string) {
	var mine *liveclient.Player
	if v.Live != nil {
		mine = v.Live.Mine()
	}
	if mine != nil && mine.Position != "" {
		for _, p := range v.Live.Players {
			if p.Team != mine.Team && p.Position == mine.Position {
				me, opp, pos = champKey(mine.Champion), champKey(p.Champion), meta.Position(mine.Position)
			}
		}
	}
	if g := v.Game; g != nil && opp == "" && g.Opp.Key != "" {
		opp, pos, fromDraft = g.Opp.Key, g.Position, true
	}
	if v.Game != nil && v.Game.Pick.Key != "" {
		me = v.Game.Pick.Key // the draft's key beats one guessed from a display name
	}
	if mine != nil && opp != "" {
		for _, p := range v.Live.Players {
			if p.Team != mine.Team && champKey(p.Champion) == opp {
				spells = p.SpellNames()
			}
		}
	}
	return me, opp, pos, fromDraft, spells
}

// sameChamp reports whether OP.GG's name for a champion (a display name,
// or a key in any case) is the champion with this Riot key.
func sameChamp(name, key string) bool {
	n := squash(name)
	return n != "" && (n == squash(key) || n == squash(champName(key)))
}

// squash lowercases a name and drops everything but letters and digits.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return -1
	}, s)
}

// fetchTips gathers a matchup's tips in the background and wakes the
// pages when they're in. Whatever fails is left out.
func (s *Server) fetchTips(key, me, opp, pos, patch string) {
	ctx, cancel := context.WithTimeout(context.Background(), tipsTimeout)
	defer cancel()
	t := laneTips{Me: me, Opp: opp, Position: pos}

	if m, ok := s.meta.(MatchupSource); ok {
		g, err := m.Matchup(ctx, me, opp, pos)
		if err == nil {
			t.Tip, t.PlayStyle = strings.TrimSpace(g.Tip), strings.ToLower(strings.TrimSpace(g.PlayStyle))
			switch adv := strings.TrimSpace(g.LaneAdvantage); {
			case adv == "":
			case strings.EqualFold(adv, "EVEN"):
				t.Advantage = "even"
			case sameChamp(adv, me):
				t.Advantage = "you"
			case sameChamp(adv, opp):
				t.Advantage = "them"
			}
			for _, c := range g.Table {
				if c.Key == opp || sameChamp(c.Name, opp) {
					t.WinRate, t.Games = c.WinRate(), c.Play
				}
			}
		} else if !errors.Is(err, meta.ErrNoData) {
			s.log.Printf("OP.GG matchup %s vs %s: %v", me, opp, err)
		}
	}

	if items.enabled() {
		if tips, abs, err := fetchChampTips(ctx, opp, patch); err == nil {
			t.EnemyTips, t.Abilities = tips, abs
		} else {
			s.log.Printf("Data Dragon tips for %s: %v", opp, err)
		}
	}

	if role := meta.Role(pos); role != "" {
		if games, err := s.db.Games(ctx, db.GameFilter{Role: role, Opponent: opp, NoRemakes: true}); err == nil {
			for _, g := range games {
				t.LaneGames++
				if g.Win {
					t.LaneWins++
				}
				if g.Champion == me {
					t.ChampGames++
					if g.Win {
						t.ChampWins++
					}
				}
			}
		}
	}

	s.csUpdate(func(*champSelect) bool {
		s.tips[key] = &t
		return true
	})
}

// MatchupSource is the OP.GG lane matchup guide, which the in-game tips
// use when the meta source has it.
type MatchupSource interface {
	Matchup(ctx context.Context, key, opponent, position string) (meta.Matchup, error)
}

// fetchChampTips reads one champion's Data Dragon entry: Riot's tips for
// playing against it and its four abilities.
func fetchChampTips(ctx context.Context, key, patch string) ([]string, []ability, error) {
	if key == "FiddleSticks" { // match-v5 and Data Dragon disagree
		key = "Fiddlesticks"
	}
	ver := ddVersion(patch)
	if patch == "" {
		v, err := latestDDVersion(ctx)
		if err != nil {
			return nil, nil, err
		}
		ver = v
	}
	u := ddragonCDN + ver + "/data/en_US/champion/" + url.PathEscape(key) + ".json"
	var body struct {
		Data map[string]struct {
			EnemyTips []string `json:"enemytips"`
			Spells    []struct {
				Name     string `json:"name"`
				Cooldown string `json:"cooldownBurn"`
			} `json:"spells"`
		} `json:"data"`
	}
	if err := getJSON(ctx, u, &body); err != nil {
		return nil, nil, err
	}
	for _, c := range body.Data {
		var abs []ability
		for i, sp := range c.Spells {
			if i == 4 {
				break
			}
			cd := sp.Cooldown
			if cd == "0" {
				cd = ""
			}
			abs = append(abs, ability{Key: "QWER"[i : i+1], Name: sp.Name, Cooldown: cd})
		}
		var tips []string
		for _, tip := range c.EnemyTips {
			if tip = strings.TrimSpace(tip); tip != "" {
				tips = append(tips, tip)
			}
		}
		return tips, abs, nil
	}
	return nil, nil, fmt.Errorf("no entry for %s", key)
}

// latestDDVersion is Data Dragon's newest version.
func latestDDVersion(ctx context.Context) (string, error) {
	var vs []string
	if err := getJSON(ctx, "https://ddragon.leagueoflegends.com/api/versions.json", &vs); err != nil {
		return "", err
	}
	if len(vs) == 0 {
		return "", errors.New("no Data Dragon versions")
	}
	return vs[0], nil
}

func getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}
