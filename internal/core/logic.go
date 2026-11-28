package core

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// DiffKind says how a flag differs between two environments.
type DiffKind string

const (
	DiffEnabled DiffKind = "enabled" // on in one, off in the other
	DiffValue   DiffKind = "value"   // same on/off, different value
	DiffBoth    DiffKind = "both"
	DiffMissing DiffKind = "missing" // no state in one environment
)

// DiffRow is one flag that differs between environment A and B.
type DiffRow struct {
	Flag string   `json:"flag"`
	Kind DiffKind `json:"kind"`
	A    *State   `json:"a"`
	B    *State   `json:"b"`
}

// Diff lists flags whose state differs between environments a and b.
func Diff(s *Snapshot, a, b Env) []DiffRow {
	var out []DiffRow
	for _, f := range s.Flags {
		sa, okA := f.States[a.Key]
		sb, okB := f.States[b.Key]
		var kind DiffKind
		switch {
		case !okA || !okB:
			if !okA && !okB {
				continue
			}
			kind = DiffMissing
		case sa.Enabled != sb.Enabled && sa.Value != sb.Value:
			kind = DiffBoth
		case sa.Enabled != sb.Enabled:
			kind = DiffEnabled
		case sa.Value != sb.Value:
			kind = DiffValue
		default:
			continue
		}
		row := DiffRow{Flag: f.Name, Kind: kind}
		if okA {
			c := sa
			row.A = &c
		}
		if okB {
			c := sb
			row.B = &c
		}
		out = append(out, row)
	}
	return out
}

// StaleReason codes are stable so agents can match on them.
const (
	ReasonFullyOn    = "fully_rolled_out"  // on everywhere with identical value
	ReasonFullyOff   = "off_everywhere"    // off in every environment
	ReasonUnchanged  = "unchanged"         // no change for a long time
	ReasonNoCodeRefs = "no_code_refs"      // not referenced in scanned code
)

// StaleRow is a flag that is a candidate for removal.
type StaleRow struct {
	Flag       string   `json:"flag"`
	Score      int      `json:"score"` // 0-100, higher = safer to remove
	AgeDays    int      `json:"age_days"`
	IdleDays   int      `json:"idle_days"`
	Reasons    []string `json:"reasons"`
	Suggestion string   `json:"suggestion"`
}

// StaleOptions tunes stale detection.
type StaleOptions struct {
	MinAgeDays int             // ignore flags younger than this (default 14)
	IdleDays   int             // "unchanged" threshold (default 30)
	CodeRefs   map[string]int  // flag name -> reference count; nil = not scanned
	Now        time.Time
}

// Stale finds flags that are probably safe to clean up, highest score first.
func Stale(s *Snapshot, o StaleOptions) []StaleRow {
	if o.MinAgeDays == 0 {
		o.MinAgeDays = 14
	}
	if o.IdleDays == 0 {
		o.IdleDays = 30
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	var out []StaleRow
	for _, f := range s.Flags {
		if f.Archived || IsPermanent(f) {
			continue
		}
		age := days(o.Now.Sub(f.Created))
		if age < o.MinAgeDays {
			continue
		}
		idle := days(o.Now.Sub(f.LastChanged()))
		var reasons []string
		score := 0
		allOn, allOff, sameVal := true, true, true
		first := true
		var v0 string
		overrides := 0
		for _, e := range s.Envs {
			st, ok := f.States[e.Key]
			if !ok {
				allOn = false
				continue
			}
			overrides += st.SegmentOverrides
			if st.Enabled {
				allOff = false
			} else {
				allOn = false
			}
			if first {
				v0, first = st.Value, false
			} else if st.Value != v0 {
				sameVal = false
			}
		}
		if len(s.Envs) == 0 {
			allOn, allOff = false, false
		}
		suggestion := ""
		if allOn && sameVal && f.Type != "MULTIVARIATE" && overrides == 0 {
			reasons = append(reasons, ReasonFullyOn)
			score += 45
			suggestion = "remove flag, keep the 'on' code path"
		}
		if allOff {
			reasons = append(reasons, ReasonFullyOff)
			score += 40
			suggestion = "remove flag and the dead 'on' code path"
		}
		if idle >= o.IdleDays {
			reasons = append(reasons, ReasonUnchanged)
			score += int(math.Min(30, float64(idle)/float64(o.IdleDays)*15))
		}
		if o.CodeRefs != nil && o.CodeRefs[f.Name] == 0 {
			reasons = append(reasons, ReasonNoCodeRefs)
			score += 25
			if suggestion == "" {
				suggestion = "not used in code: archive in Flagsmith"
			}
		}
		if len(reasons) == 0 || (len(reasons) == 1 && reasons[0] == ReasonUnchanged && idle < o.IdleDays*3) {
			continue
		}
		if suggestion == "" {
			suggestion = "review: untouched for " + fmt.Sprint(idle) + " days"
		}
		if score > 100 {
			score = 100
		}
		out = append(out, StaleRow{Flag: f.Name, Score: score, AgeDays: age, IdleDays: idle, Reasons: reasons, Suggestion: suggestion})
	}
	// highest score first, then name
	sort.Slice(out, func(i, j int) bool { return less(out[i], out[j]) })
	return out
}

// IsPermanent reports flags that are meant to live forever (kill switches,
// ops toggles). Tag a flag "permanent" or "kill-switch" to exclude it from
// stale suggestions.
func IsPermanent(f Flag) bool {
	for _, t := range f.Tags {
		switch strings.ToLower(strings.ReplaceAll(t, "_", "-")) {
		case "permanent", "kill-switch", "killswitch", "long-lived", "ops-toggle":
			return true
		}
	}
	return false
}

func less(a, b StaleRow) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.Flag < b.Flag
}

func days(d time.Duration) int {
	if d < 0 {
		return 0
	}
	return int(d.Hours() / 24)
}

// Match reports whether a flag matches a filter query. Terms are ANDed;
// "tag:x" matches a tag, "on:env"/"off:env" match state, others match
// name/description substrings (case-insensitive).
func Match(f Flag, s *Snapshot, query string) bool {
	for _, term := range strings.Fields(strings.ToLower(query)) {
		switch {
		case strings.HasPrefix(term, "tag:"):
			t := term[4:]
			ok := false
			for _, tg := range f.Tags {
				if strings.Contains(strings.ToLower(tg), t) {
					ok = true
				}
			}
			if !ok {
				return false
			}
		case strings.HasPrefix(term, "on:") || strings.HasPrefix(term, "off:"):
			want := strings.HasPrefix(term, "on:")
			ref := term[strings.Index(term, ":")+1:]
			e, ok := s.Env(ref)
			if !ok {
				return false
			}
			st, ok := f.States[e.Key]
			if !ok || st.Enabled != want {
				return false
			}
		default:
			if !strings.Contains(strings.ToLower(f.Name), term) && !strings.Contains(strings.ToLower(f.Description), term) {
				return false
			}
		}
	}
	return true
}

// Age formats a duration compactly: 5m, 3h, 12d, 2y.
func Age(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	default:
		return fmt.Sprintf("%dy", int(d.Hours()/24/365))
	}
}
