package core

import (
	"math"
	"testing"
)

// Reference values were produced by Flagsmith's own Python code
// (flag_engine.utils.hashing and experimentation.stats) inside the
// flagsmith/flagsmith container.
func TestHashPercentMatchesFlagsmith(t *testing.T) {
	cases := []struct {
		ids  []string
		want float64
	}{
		{[]string{"1", "EnvKeyExample_shopper-3"}, 55.46109221844369},
		{[]string{"187", "EnvKeyExample_shopper-3"}, 34.386877375475095},
		{[]string{"12", "abc"}, 98.02960592118424},
		{[]string{"7", "user_42"}, 47.52950590118024},
	}
	for _, c := range cases {
		if got := HashPercent(c.ids...); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("HashPercent(%v) = %v, want %v", c.ids, got, c.want)
		}
	}
}

func TestChanceToWinMatchesFlagsmith(t *testing.T) {
	lift, p, ok := ChanceToWin(ArmStats{N: 494, Conv: 35}, ArmStats{N: 533, Conv: 83})
	if !ok || math.Abs(lift-1.1979094076655052) > 1e-9 || math.Abs(p-0.9977544046165148) > 1e-6 {
		t.Fatalf("got lift=%v p=%v ok=%v", lift, p, ok)
	}
	if _, _, ok := ChanceToWin(ArmStats{N: 1}, ArmStats{N: 10, Conv: 2}); ok {
		t.Error("expected not enough data")
	}
}

func TestAssign(t *testing.T) {
	a := Allocation{Rollout: 60, SegmentKey: "1", Seed: "187", HashPrefix: "EnvKeyExample_",
		Control: Arm{Key: ControlKey, Value: "Buy now"}, Variants: []Arm{{Key: "get_it_today", Value: "Get it today", Weight: 50}}}
	// shopper-3: enrolment hash 55.5 (<= 60, enrolled), variant hash 34.4 (< 50, the variant).
	in, arm := a.Assign("shopper-3")
	if !in || arm.Key != "get_it_today" {
		t.Fatalf("shopper-3: in=%v arm=%v", in, arm.Key)
	}
	a.Rollout = 50
	if in, _ := a.Assign("shopper-3"); in {
		t.Fatal("shopper-3 should not be enrolled at 50%")
	}
	// the split converges on the configured weights
	a.Rollout = 100
	n := map[string]int{}
	for i := 0; i < 20000; i++ {
		_, arm := a.Assign("u" + string(rune('a'+i%26)) + itoa(i))
		n[arm.Key]++
	}
	if r := float64(n["get_it_today"]) / 20000; r < 0.48 || r > 0.52 {
		t.Fatalf("variant share %.3f, want ~0.5", r)
	}
}
