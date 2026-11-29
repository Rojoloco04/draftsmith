package ranks

import "testing"

func TestValueRoundTrip(t *testing.T) {
	cases := []struct {
		tier, div string
		lp, want  int
	}{
		{"IRON", "IV", 0, 0},
		{"EMERALD", "IV", 87, 2087},
		{"PLATINUM", "III", 1, 1701},
		{"DIAMOND", "I", 99, 2799},
		{"MASTER", "I", 0, 2800},
		{"CHALLENGER", "I", 1200, 4000},
	}
	for _, c := range cases {
		v, ok := Value(c.tier, c.div, c.lp)
		if !ok || v != c.want {
			t.Errorf("Value(%s %s %d) = %d, %v; want %d", c.tier, c.div, c.lp, v, ok, c.want)
		}
	}
	if _, ok := Value("", "", 0); ok {
		t.Error("unranked has no value")
	}
	if tier, div, lp := FromValue(2087); tier != "EMERALD" || div != "IV" || lp != 87 {
		t.Errorf("FromValue(2087) = %s %s %d", tier, div, lp)
	}
	// A promotion: Emerald IV 95 -> Emerald III 12 is +17.
	a, _ := Value("EMERALD", "IV", 95)
	b, _ := Value("EMERALD", "III", 12)
	if b-a != 17 {
		t.Errorf("promotion diff %d, want 17", b-a)
	}
}

func TestAverageAndLabels(t *testing.T) {
	e4, _ := Value("EMERALD", "IV", 50)
	p1, _ := Value("PLATINUM", "I", 50)
	tier, div, ok := Average([]int{e4, p1})
	if !ok || tier != "EMERALD" || div != "IV" {
		t.Errorf("average = %s %s %v", tier, div, ok)
	}
	if _, _, ok := Average(nil); ok {
		t.Error("no ranks, no average")
	}
	for _, c := range [][3]string{{"EMERALD", "II", "E2"}, {"GRANDMASTER", "I", "GM"}, {"MASTER", "I", "M"}, {"", "", ""}} {
		if got := Short(c[0], c[1]); got != c[2] {
			t.Errorf("Short(%s %s) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if got := Label("EMERALD", "II"); got != "Emerald II" {
		t.Errorf("Label = %q", got)
	}
	if got := Label("MASTER", "I"); got != "Master" {
		t.Errorf("Label = %q", got)
	}
}
