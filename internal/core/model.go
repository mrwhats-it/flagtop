// Package core holds flagtop's domain model and pure logic (diff, stale
// detection, filtering). Nothing here does I/O, so it is cheap to test.
package core

import (
	"sort"
	"strings"
	"time"
)

// Env is a Flagsmith environment inside the selected project.
type Env struct {
	ID   int    `json:"id"`
	Key  string `json:"key"` // client-side environment API key
	Name string `json:"name"`
}

// IsProd reports whether the environment looks like production.
// Used to require explicit confirmation for changes.
func (e Env) IsProd() bool {
	n := strings.ToLower(e.Name)
	return strings.Contains(n, "prod") || n == "live" || strings.Contains(n, "production")
}

// State is a flag's state in a single environment.
type State struct {
	ID               int       `json:"id"`
	Enabled          bool      `json:"enabled"`
	Value            string    `json:"value"`
	Updated          time.Time `json:"updated,omitempty"`
	SegmentOverrides int       `json:"segment_overrides,omitempty"`
}

// Flag is a feature with its state in every environment.
type Flag struct {
	ID          int              `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Type        string           `json:"type"` // STANDARD or MULTIVARIATE
	Tags        []string         `json:"tags,omitempty"`
	Owners      []string         `json:"owners,omitempty"`
	Created     time.Time        `json:"created"`
	Archived    bool             `json:"archived,omitempty"`
	Variants    int              `json:"variants,omitempty"`
	States      map[string]State `json:"states"` // keyed by Env.Key
}

// Experiment is a Flagsmith Experimentation experiment (beta API).
type Experiment struct {
	ID       int             `json:"id"`
	Name     string          `json:"name"`
	Flag     string          `json:"flag"`
	Env      string          `json:"env"`
	Status   string          `json:"status"`
	Metric   string          `json:"metric,omitempty"`
	Variants []VariantResult `json:"variants,omitempty"`
	// Rollout is the share of identities enrolled (0..100), -1 if unknown.
	Rollout     float64        `json:"rollout_percent,omitempty"`
	Hypothesis  string         `json:"hypothesis,omitempty"`
	MetricEvent string         `json:"metric_event,omitempty"`  // event name that counts as a conversion
	ResultsAt   time.Time      `json:"results_as_of,omitempty"` // when Flagsmith last computed the results
	Raw         map[string]any `json:"-"`
}

// VariantResult is one arm of an experiment.
type VariantResult struct {
	Name           string  `json:"name"`
	Exposures      int     `json:"exposures"`
	Conversions    int     `json:"conversions"`
	WinProbability float64 `json:"win_probability"` // 0..1, -1 if unknown
	Lift           float64 `json:"lift,omitempty"`  // relative change vs control, 0.12 == +12%
	Value          string  `json:"value,omitempty"` // what this variant serves
}

// Snapshot is everything flagtop knows about one project at one moment.
type Snapshot struct {
	Project   string    `json:"project"`
	ProjectID int       `json:"project_id"`
	Envs      []Env     `json:"envs"`
	Flags     []Flag    `json:"flags"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Env returns the environment matching name, key or id (case-insensitive name).
func (s *Snapshot) Env(ref string) (Env, bool) {
	r := strings.ToLower(strings.TrimSpace(ref))
	for _, e := range s.Envs {
		if strings.ToLower(e.Name) == r || e.Key == ref || itoa(e.ID) == ref {
			return e, true
		}
	}
	// unique prefix match: "prod" -> "Production"
	var hit []Env
	for _, e := range s.Envs {
		if strings.HasPrefix(strings.ToLower(e.Name), r) {
			hit = append(hit, e)
		}
	}
	if len(hit) == 1 {
		return hit[0], true
	}
	return Env{}, false
}

// Flag returns the flag with the given name (exact, then case-insensitive).
func (s *Snapshot) Flag(name string) (*Flag, bool) {
	for i := range s.Flags {
		if s.Flags[i].Name == name {
			return &s.Flags[i], true
		}
	}
	for i := range s.Flags {
		if strings.EqualFold(s.Flags[i].Name, name) {
			return &s.Flags[i], true
		}
	}
	return nil, false
}

// LastChanged is the most recent state change across all environments,
// falling back to the creation time.
func (f Flag) LastChanged() time.Time {
	t := f.Created
	for _, st := range f.States {
		if st.Updated.After(t) {
			t = st.Updated
		}
	}
	return t
}

// SortFlags orders flags by name for stable display.
func SortFlags(fs []Flag) {
	sort.SliceStable(fs, func(i, j int) bool { return strings.ToLower(fs[i].Name) < strings.ToLower(fs[j].Name) })
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		p--
		b[p] = '-'
	}
	return string(b[p:])
}
