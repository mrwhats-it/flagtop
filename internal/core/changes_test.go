package core

import (
	"testing"
	"time"
)

func TestChanges(t *testing.T) {
	prev := snap()
	next := snap()
	// flip one, edit one value, add one, remove one
	f := next.Flags[2] // rolling_out: prod off
	st := f.States["prd"]
	st.Enabled, st.Updated = true, now.Add(-time.Minute)
	f.States["prd"] = st
	v := next.Flags[3].States["stg"]
	v.Value = "z"
	next.Flags[3].States["stg"] = v
	next.Flags = append(next.Flags[:4], Flag{Name: "brand_new_2", Created: now.Add(-time.Hour), States: map[string]State{}})
	cs := Changes(prev, next, now)
	got := map[string]Change{}
	for _, c := range cs {
		got[c.Flag+"/"+c.Kind] = c
	}
	if c := got["rolling_out/enabled"]; c.Env != "Production" || c.From != "off" || c.To != "on" || !c.Time.Equal(now.Add(-time.Minute)) {
		t.Errorf("flip: %+v", c)
	}
	if c := got["value_drift/value"]; c.Env != "Staging" || c.From != "a" || c.To != "z" {
		t.Errorf("value: %+v", c)
	}
	if _, ok := got["brand_new_2/created"]; !ok {
		t.Error("created flag missing")
	}
	if _, ok := got["brand_new/removed"]; !ok {
		t.Error("removed flag missing")
	}
	if len(cs) != 4 {
		t.Errorf("want 4 changes, got %d: %+v", len(cs), cs)
	}
	for i := 1; i < len(cs); i++ {
		if cs[i].Time.After(cs[i-1].Time) {
			t.Fatal("newest first")
		}
	}
	other := snap()
	other.Project = "other"
	if Changes(prev, other, now) != nil || Changes(nil, next, now) != nil {
		t.Error("no changes across projects or without a previous load")
	}
}
