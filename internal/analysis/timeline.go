package analysis

import "github.com/rojoloco04/draftsmith/internal/riot"

// ItemEvent is one item bought or sold.
type ItemEvent struct {
	ParticipantID int
	Ms            int64
	Item          int
	Sold          bool
}

// SkillEvent is one skill point spent.
type SkillEvent struct {
	ParticipantID int
	Ms            int64
	Slot          int // 1-4: Q, W, E, R
}

// TeamFrame is both teams' total gold at one timeline frame.
type TeamFrame struct {
	Minute   float64
	BlueGold int
	RedGold  int
}

// Objective is an epic monster or a building taken.
type Objective struct {
	Ms     int64
	TeamID int    // the team that took it
	Kind   string // dragon, elder, baron, herald, grubs, atakhan, tower, inhibitor
	Sub    string // the dragon's element (fire, ocean, ...), "" otherwise
}

// Timeline is what the match page shows from the timeline beyond the lane
// curve: every player's purchases and skill order, team gold, objectives.
type Timeline struct {
	Items      []ItemEvent
	Skills     []SkillEvent
	Teams      []TeamFrame
	Objectives []Objective
}

// ExtractTimeline reads purchases, skill-ups, team gold and objectives.
// An undone purchase is dropped; consumed and combined items aren't sales.
func ExtractTimeline(m *riot.Match, tl *riot.Timeline) Timeline {
	var out Timeline
	if tl == nil {
		return out
	}
	team := map[int]int{} // participant id -> team id
	for _, p := range m.Info.Participants {
		team[p.ParticipantID] = p.TeamID
	}
	for i := range tl.Info.Frames {
		f := &tl.Info.Frames[i]
		tf := TeamFrame{Minute: float64(f.Timestamp) / 60000}
		for _, pf := range f.ParticipantFrames {
			switch team[pf.ParticipantID] {
			case 100:
				tf.BlueGold += pf.TotalGold
			case 200:
				tf.RedGold += pf.TotalGold
			}
		}
		out.Teams = append(out.Teams, tf)
		for _, e := range f.Events {
			switch e.Type {
			case "ITEM_PURCHASED":
				out.Items = append(out.Items, ItemEvent{ParticipantID: e.ParticipantID, Ms: e.Timestamp, Item: e.ItemID})
			case "ITEM_SOLD":
				out.Items = append(out.Items, ItemEvent{ParticipantID: e.ParticipantID, Ms: e.Timestamp, Item: e.ItemID, Sold: true})
			case "ITEM_UNDO":
				// beforeId is the item the undo took back (a purchase
				// undone); afterId is set when a sale was undone.
				for j := len(out.Items) - 1; j >= 0; j-- {
					it := out.Items[j]
					if it.ParticipantID != e.ParticipantID {
						continue
					}
					if (e.BeforeID != 0 && !it.Sold && it.Item == e.BeforeID) || (e.AfterID != 0 && it.Sold && it.Item == e.AfterID) {
						out.Items = append(out.Items[:j], out.Items[j+1:]...)
						break
					}
				}
			case "SKILL_LEVEL_UP":
				if e.LevelUpType == "NORMAL" && e.SkillSlot >= 1 && e.SkillSlot <= 4 {
					out.Skills = append(out.Skills, SkillEvent{ParticipantID: e.ParticipantID, Ms: e.Timestamp, Slot: e.SkillSlot})
				}
			case "ELITE_MONSTER_KILL":
				o := Objective{Ms: e.Timestamp, TeamID: e.KillerTeamID}
				switch e.MonsterType {
				case "DRAGON":
					o.Kind = "dragon"
					if e.MonsterSubType == "ELDER_DRAGON" {
						o.Kind = "elder"
					} else {
						o.Sub = dragonElement(e.MonsterSubType)
					}
				case "BARON_NASHOR":
					o.Kind = "baron"
				case "RIFTHERALD":
					o.Kind = "herald"
				case "HORDE":
					o.Kind = "grubs"
				case "ATAKHAN":
					o.Kind = "atakhan"
				default:
					continue
				}
				if o.TeamID == 0 {
					o.TeamID = team[e.KillerID]
				}
				out.Objectives = append(out.Objectives, o)
			case "BUILDING_KILL":
				o := Objective{Ms: e.Timestamp, TeamID: 300 - e.TeamID} // teamId lost it
				switch e.BuildingType {
				case "TOWER_BUILDING":
					o.Kind = "tower"
				case "INHIBITOR_BUILDING":
					o.Kind = "inhibitor"
				default:
					continue
				}
				if e.TeamID != 100 && e.TeamID != 200 {
					continue
				}
				out.Objectives = append(out.Objectives, o)
			}
		}
	}
	return out
}

func dragonElement(sub string) string {
	switch sub {
	case "AIR_DRAGON":
		return "cloud"
	case "EARTH_DRAGON":
		return "mountain"
	case "FIRE_DRAGON":
		return "infernal"
	case "WATER_DRAGON":
		return "ocean"
	case "HEXTECH_DRAGON":
		return "hextech"
	case "CHEMTECH_DRAGON":
		return "chemtech"
	}
	return ""
}
