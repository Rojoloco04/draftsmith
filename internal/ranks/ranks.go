// Package ranks turns ranked standings (tier, division, LP) into one number
// and back, for averages and LP differences across promotions.
package ranks

import (
	"math"
	"strings"
)

// Tiers in order, lowest first.
var Tiers = []string{"IRON", "BRONZE", "SILVER", "GOLD", "PLATINUM", "EMERALD", "DIAMOND", "MASTER", "GRANDMASTER", "CHALLENGER"}

var divisions = []string{"IV", "III", "II", "I"}

// apex is the first tier without divisions: Master and above share one
// LP ladder that starts where Diamond I ends.
const apex = 7

// Value places a standing on one scale: 100 points per division, so Iron
// IV 0 LP is 0 and Master 0 LP is 2800. Master, Grandmaster and Challenger
// are all Master plus LP (they're cutoffs on one ladder). ok is false for
// an unknown tier.
func Value(tier, division string, lp int) (v int, ok bool) {
	t := tierIndex(tier)
	if t < 0 {
		return 0, false
	}
	if t >= apex {
		return apex*400 + lp, true
	}
	d := 0
	for i, name := range divisions {
		if strings.EqualFold(division, name) {
			d = i
		}
	}
	return t*400 + d*100 + lp, true
}

// FromValue is Value backwards, to the nearest division. Values at Master
// and above come back as Master (the cutoffs for the tiers above move).
func FromValue(v int) (tier, division string, lp int) {
	if v < 0 {
		v = 0
	}
	if v >= apex*400 {
		return "MASTER", "I", v - apex*400
	}
	t := v / 400
	d := (v % 400) / 100
	return Tiers[t], divisions[d], v % 100
}

// Average is the mean of the standings given as values, rounded to the
// division. ok is false when there are none.
func Average(values []int) (tier, division string, ok bool) {
	if len(values) == 0 {
		return "", "", false
	}
	sum := 0
	for _, v := range values {
		sum += v
	}
	mean := int(math.Round(float64(sum) / float64(len(values))))
	tier, division, _ = FromValue(mean)
	return tier, division, true
}

// Short is a compact label: "E2", "D4", "M" (with LP for the apex tiers:
// "M 120"), "" for unranked.
func Short(tier, division string) string {
	t := tierIndex(tier)
	if t < 0 {
		return ""
	}
	letter := string(Tiers[t][0])
	switch Tiers[t] {
	case "GRANDMASTER":
		return "GM"
	case "MASTER", "CHALLENGER":
		return letter
	}
	for i, name := range divisions {
		if strings.EqualFold(division, name) {
			return letter + string(rune('4'-i))
		}
	}
	return letter
}

// Label is the long form: "Emerald II", "Master".
func Label(tier, division string) string {
	t := tierIndex(tier)
	if t < 0 {
		return "Unranked"
	}
	name := Tiers[t][:1] + strings.ToLower(Tiers[t][1:])
	if t >= apex || division == "" {
		return name
	}
	return name + " " + strings.ToUpper(division)
}

func tierIndex(tier string) int {
	for i, t := range Tiers {
		if strings.EqualFold(tier, t) {
			return i
		}
	}
	return -1
}
