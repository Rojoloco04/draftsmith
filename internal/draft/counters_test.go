package draft

import (
	"testing"

	"github.com/rojoloco04/draftsmith/internal/meta"
)

func TestCounterPicks(t *testing.T) {
	// The enemy's table: Win counts the enemy's wins.
	table := []meta.Counter{
		{Name: "Annie", Key: "Annie", Play: 7000, Win: 3360},   // Annie wins 52%
		{Name: "Mel", Key: "Mel", Play: 5000, Win: 2350},       // 53%
		{Name: "Naafiri", Key: "Naafiri", Play: 300, Win: 132}, // 56%, but only 300 games
		{Name: "Kayle", Key: "Kayle", Play: 150, Win: 30},      // too few games
		{Name: "Fizz", Key: "Fizz", Play: 6000, Win: 2820},     // 53%, banned
		{Name: "Lux", Key: "Lux", Play: 9000, Win: 4700},       // loses: not a counter
		{Name: "Zed", Key: "", Play: 9000, Win: 3000},          // unknown key
	}
	got := counterPicks(table, keySet([]string{"Fizz"}), 5)
	want := []string{"Mel", "Naafiri", "Annie"}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %v", got, want)
	}
	for i, k := range want {
		if got[i].Key != k {
			t.Errorf("#%d = %s, want %s (%+v)", i+1, got[i].Key, k, got)
		}
	}
	if got[1].Games != 300 || got[1].WinRate != 0.56 {
		t.Errorf("Naafiri shows OP.GG's own numbers: %+v", got[1])
	}
	if n := len(counterPicks(table, nil, 2)); n != 2 {
		t.Errorf("capped at 2: %d", n)
	}
}
