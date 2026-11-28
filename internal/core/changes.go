package core

import (
	"sort"
	"time"
)

// Change kinds.
const (
	ChangeEnabled = "enabled" // on/off flipped
	ChangeValue   = "value"   // value edited
	ChangeCreated = "created" // new flag
	ChangeRemoved = "removed" // archived or deleted
)

// Change is one difference between two loads of the same project. flagtop
// compares every load with the previous one, so it sees changes made
// anywhere: in flagtop, on the Flagsmith website, by an assistant or by CI.
type Change struct {
	Time time.Time `json:"time"`
	Flag string    `json:"flag"`
	Env  string    `json:"env,omitempty"`
	Kind string    `json:"kind"`
	From string    `json:"from,omitempty"`
	To   string    `json:"to,omitempty"`
}

// Undoable reports whether flagtop can put the old state back.
func (c Change) Undoable() bool { return c.Kind == ChangeEnabled || c.Kind == ChangeValue }

// Changes lists what changed from prev to next, newest first. A change gets
// the time Flagsmith recorded for the new state when it has one, else now.
func Changes(prev, next *Snapshot, now time.Time) []Change {
	if prev == nil || next == nil || prev.Project != next.Project {
		return nil
	}
	envName := map[string]string{}
	for _, e := range next.Envs {
		envName[e.Key] = e.Name
	}
	old := map[string]Flag{}
	for _, f := range prev.Flags {
		old[f.Name] = f
	}
	var out []Change
	seen := map[string]bool{}
	for _, f := range next.Flags {
		seen[f.Name] = true
		o, existed := old[f.Name]
		if !existed {
			t := f.Created
			if t.IsZero() || t.After(now) {
				t = now
			}
			out = append(out, Change{Time: t, Flag: f.Name, Kind: ChangeCreated})
			continue
		}
		for key, st := range f.States {
			was, ok := o.States[key]
			name := envName[key]
			if !ok || name == "" {
				continue
			}
			t := now
			if st.Updated.After(was.Updated) && !st.Updated.After(now) {
				t = st.Updated
			}
			if was.Enabled != st.Enabled {
				out = append(out, Change{Time: t, Flag: f.Name, Env: name, Kind: ChangeEnabled, From: onOff(was.Enabled), To: onOff(st.Enabled)})
			}
			if was.Value != st.Value {
				out = append(out, Change{Time: t, Flag: f.Name, Env: name, Kind: ChangeValue, From: was.Value, To: st.Value})
			}
		}
	}
	for _, f := range prev.Flags {
		if !seen[f.Name] {
			out = append(out, Change{Time: now, Flag: f.Name, Kind: ChangeRemoved})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
