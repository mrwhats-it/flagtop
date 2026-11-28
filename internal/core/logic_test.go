package core

import (
	"testing"
	"time"
)

var now = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func snap() *Snapshot {
	envs := []Env{{1, "dev", "Development"}, {2, "stg", "Staging"}, {3, "prd", "Production"}}
	old := now.AddDate(0, -6, 0)
	mk := func(name string, created time.Time, d, s, p bool, vals ...string) Flag {
		v := []string{"", "", ""}
		copy(v, vals)
		return Flag{Name: name, Type: "STANDARD", Created: created, States: map[string]State{
			"dev": {Enabled: d, Value: v[0], Updated: created},
			"stg": {Enabled: s, Value: v[1], Updated: created},
			"prd": {Enabled: p, Value: v[2], Updated: created},
		}}
	}
	return &Snapshot{Envs: envs, Flags: []Flag{
		mk("all_on_old", old, true, true, true),
		mk("all_off_old", old, false, false, false),
		mk("rolling_out", old, true, true, false),
		mk("value_drift", old, true, true, true, "a", "a", "b"),
		mk("brand_new", now.AddDate(0, 0, -2), true, true, true),
	}}
}

func TestDiff(t *testing.T) {
	s := snap()
	stg, _ := s.Env("staging")
	prd, _ := s.Env("prod") // prefix match
	rows := Diff(s, stg, prd)
	got := map[string]DiffKind{}
	for _, r := range rows {
		got[r.Flag] = r.Kind
	}
	if len(rows) != 2 || got["rolling_out"] != DiffEnabled || got["value_drift"] != DiffValue {
		t.Fatalf("unexpected diff: %+v", got)
	}
}

func TestDiffMissingState(t *testing.T) {
	s := snap()
	delete(s.Flags[0].States, "prd")
	a, _ := s.Env("dev")
	b, _ := s.Env("Production")
	rows := Diff(s, a, b)
	found := false
	for _, r := range rows {
		if r.Flag == "all_on_old" && r.Kind == DiffMissing && r.B == nil && r.A != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing state not reported: %+v", rows)
	}
}

func TestStale(t *testing.T) {
	s := snap()
	rows := Stale(s, StaleOptions{Now: now})
	by := map[string]StaleRow{}
	for _, r := range rows {
		by[r.Flag] = r
	}
	if _, ok := by["brand_new"]; ok {
		t.Error("new flag must not be stale")
	}
	if r, ok := by["all_on_old"]; !ok || r.Reasons[0] != ReasonFullyOn {
		t.Errorf("all_on_old: %+v", r)
	}
	if r, ok := by["all_off_old"]; !ok || r.Reasons[0] != ReasonFullyOff {
		t.Errorf("all_off_old: %+v", r)
	}
	if r, ok := by["value_drift"]; ok && contains(r.Reasons, ReasonFullyOn) {
		t.Error("value drift is not fully rolled out")
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].Score > rows[i-1].Score {
			t.Fatal("not sorted by score")
		}
	}
}

func TestStaleCodeRefs(t *testing.T) {
	s := snap()
	rows := Stale(s, StaleOptions{Now: now, CodeRefs: map[string]int{"rolling_out": 0, "all_on_old": 3}})
	for _, r := range rows {
		if r.Flag == "rolling_out" && !contains(r.Reasons, ReasonNoCodeRefs) {
			t.Error("rolling_out should be flagged no_code_refs")
		}
		if r.Flag == "all_on_old" && contains(r.Reasons, ReasonNoCodeRefs) {
			t.Error("all_on_old has refs")
		}
	}
}

func TestMatch(t *testing.T) {
	s := snap()
	s.Flags[2].Tags = []string{"checkout"}
	cases := []struct {
		q    string
		flag int
		want bool
	}{
		{"", 0, true},
		{"ROLL", 2, true},
		{"tag:check", 2, true},
		{"tag:check", 0, false},
		{"off:prod", 2, true},
		{"on:prod", 2, false},
		{"on:nope", 2, false},
		{"roll off:production", 2, true},
	}
	for _, c := range cases {
		if got := Match(s.Flags[c.flag], s, c.q); got != c.want {
			t.Errorf("Match(%q,%s)=%v want %v", c.q, s.Flags[c.flag].Name, got, c.want)
		}
	}
}

func TestEnvLookup(t *testing.T) {
	s := snap()
	s.Envs = append(s.Envs, Env{4, "pr2", "Preview"})
	if _, ok := s.Env("pr"); ok {
		t.Error("ambiguous prefix must not match")
	}
	if e, ok := s.Env("3"); !ok || e.Name != "Production" {
		t.Error("lookup by id")
	}
	if !(Env{Name: "Production"}).IsProd() || (Env{Name: "Staging"}).IsProd() {
		t.Error("IsProd")
	}
}

func TestAge(t *testing.T) {
	cases := map[time.Duration]string{30 * time.Second: "now", 5 * time.Minute: "5m", 3 * time.Hour: "3h", 72 * time.Hour: "3d", 800 * 24 * time.Hour: "2y"}
	for d, want := range cases {
		if got := Age(now, now.Add(-d)); got != want {
			t.Errorf("Age(%v)=%s want %s", d, got, want)
		}
	}
	if Age(now, time.Time{}) != "-" {
		t.Error("zero time")
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
