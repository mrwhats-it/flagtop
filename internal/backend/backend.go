// Package backend defines what flagtop needs from a Flagsmith server, plus an
// in-memory demo implementation used by --demo and by the tests.
package backend

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"time"

	"github.com/mrwhats-it/flagtop/internal/core"
)

// Change is one requested modification of a flag in one environment.
type Change struct {
	Flag    string  `json:"flag"`
	Env     string  `json:"env"`
	Enabled *bool   `json:"enabled,omitempty"`
	Value   *string `json:"value,omitempty"`
}

// Backend is the Flagsmith surface flagtop uses.
type Backend interface {
	Load(ctx context.Context) (*core.Snapshot, error)
	Apply(ctx context.Context, s *core.Snapshot, c Change) error
	Archive(ctx context.Context, s *core.Snapshot, flag string) error
	Experiments(ctx context.Context, s *core.Snapshot) ([]core.Experiment, error)
	Target() string // human description, e.g. "localhost:8000 · Demo Project"
}

// Project is one Flagsmith project the API key can see.
type Project struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// ProjectSwitcher is implemented by backends that can list and switch projects.
type ProjectSwitcher interface {
	Projects(ctx context.Context) ([]Project, error)
	UseProject(p Project)
	ProjectName() string
}

// Error kinds map to stable exit codes and JSON error codes.
var (
	ErrAuth        = errors.New("authentication failed")
	ErrNotFound    = errors.New("not found")
	ErrNetwork     = errors.New("cannot reach Flagsmith")
	ErrConflict    = errors.New("conflict")
	ErrUnsupported = errors.New("not supported by this Flagsmith server")
	ErrThrottled   = errors.New("Flagsmith asked to wait before trying again")
)

// Demo is an in-memory Flagsmith project with realistic data.
type Demo struct {
	mu       sync.Mutex
	snap     *core.Snapshot
	exps     []core.Experiment
	lives    map[int]*demoLive // running experiments' live counts
	Latency  time.Duration     // simulated network latency
	FailNext error             // if set, the next call fails with this error (tests)
}

// NewDemo builds a demo project with n flags (n<=0 means 30).
func NewDemo(n int) *Demo {
	if n <= 0 {
		n = 30
	}
	now := time.Now()
	r := rand.New(rand.NewSource(42))
	envs := []core.Env{{ID: 1, Key: "dev-key", Name: "Development"}, {ID: 2, Key: "stg-key", Name: "Staging"}, {ID: 3, Key: "prd-key", Name: "Production"}}
	names := []string{
		"new_checkout_flow", "dark_mode", "ai_search_beta", "pricing_page_v2", "onboarding_quiz",
		"legacy_export_csv", "rate_limit_v2", "realtime_notifications", "billing_annual_first", "recommendations_engine",
		"signup_short_form", "beta_dashboard", "maintenance_banner", "payment_paypal_button", "referral_program",
		"cache_layer_redis", "graphql_api", "sso_okta", "mobile_deeplinks", "search_autocomplete",
		"invoice_pdf_v3", "team_workspaces", "audit_trail_ui", "webhooks_retry", "feature_tour",
		"experiment_hero_headline", "kill_switch_uploads", "new_editor", "chat_support_widget", "gdpr_cookie_banner_v2",
	}
	tagsPool := [][]string{{"checkout"}, {"ui"}, {"ai", "beta"}, {"growth"}, {"onboarding"}, {"legacy"}, {"infra"}, {"ops", "kill-switch"}, {"billing"}, {"experiment"}}
	owners := []string{"asha", "mathew", "lee", "priya", "sam"}
	var flags []core.Flag
	for i := 0; i < n; i++ {
		name := names[i%len(names)]
		if i >= len(names) {
			name = fmt.Sprintf("%s_%d", name, i/len(names)+1)
		}
		created := now.Add(-time.Duration(r.Intn(400)+1) * 24 * time.Hour)
		f := core.Flag{ID: i + 1, Name: name, Type: "STANDARD", Created: created,
			Tags: tagsPool[r.Intn(len(tagsPool))], Owners: []string{owners[r.Intn(len(owners))]},
			Description: "Controls " + name, States: map[string]core.State{}}
		pattern := r.Intn(6)
		for ei, e := range envs {
			on := false
			switch pattern {
			case 0: // fully rolled out
				on = true
			case 1: // dead
				on = false
			case 2, 3: // rolling out: on in lower envs only
				on = ei < 2
			default:
				on = r.Intn(2) == 0
			}
			upd := created.Add(time.Duration(r.Intn(int(now.Sub(created).Hours())+1)) * time.Hour)
			val := ""
			if i%7 == 0 {
				val = fmt.Sprintf(`{"limit": %d}`, 100*(ei+1))
				if pattern == 0 {
					val = `{"limit": 300}`
				}
			}
			f.States[e.Key] = core.State{ID: (i+1)*10 + ei, Enabled: on, Value: val, Updated: upd, SegmentOverrides: boolInt(i%11 == 0)}
		}
		if name == "experiment_hero_headline" || name == "payment_paypal_button" {
			f.Type, f.Variants = "MULTIVARIATE", 2
		}
		flags = append(flags, f)
	}
	core.SortFlags(flags)
	d := &Demo{snap: &core.Snapshot{Project: "Demo Project", ProjectID: 1, Envs: envs, Flags: flags}}
	d.exps = []core.Experiment{
		{ID: 1, Name: "Hero headline test", Flag: "experiment_hero_headline", Env: "Production", Status: "running", Metric: "signup_completed",
			Hypothesis: "A benefit-led headline gets more signups.", Rollout: 20,
			Variants: []core.VariantResult{vr("control", 240, 12, 0.06), vr("benefit_led", 236, 17, 0.94)}},
		{ID: 2, Name: "PayPal button", Flag: "payment_paypal_button", Env: "Production", Status: "completed", Metric: "checkout_completed",
			Variants: []core.VariantResult{vr("off", 2410, 301, 0.04), vr("on", 2398, 354, 0.96)}},
	}
	return d
}

func vr(name string, exp, conv int, p float64) core.VariantResult {
	values := map[string]string{"control": "Ship faster", "benefit_led": "Ship twice as fast, with half the stress"}
	return core.VariantResult{Name: name, Exposures: exp, Conversions: conv, WinProbability: p, Value: values[name]}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (d *Demo) wait(ctx context.Context) error {
	if d.FailNext != nil {
		err := d.FailNext
		d.FailNext = nil
		return err
	}
	if d.Latency > 0 {
		select {
		case <-time.After(d.Latency):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Target implements Backend.
func (d *Demo) Target() string { return "demo data (no server)" }

// Load implements Backend. Returns a deep copy.
func (d *Demo) Load(ctx context.Context) (*core.Snapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	c := *d.snap
	c.Envs = append([]core.Env(nil), d.snap.Envs...)
	c.Flags = make([]core.Flag, len(d.snap.Flags))
	for i, f := range d.snap.Flags {
		nf := f
		nf.States = make(map[string]core.State, len(f.States))
		for k, v := range f.States {
			nf.States[k] = v
		}
		c.Flags[i] = nf
	}
	c.FetchedAt = time.Now()
	return &c, nil
}

// Apply implements Backend.
func (d *Demo) Apply(ctx context.Context, _ *core.Snapshot, c Change) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return err
	}
	e, ok := d.snap.Env(c.Env)
	if !ok {
		return fmt.Errorf("environment %q: %w", c.Env, ErrNotFound)
	}
	f, ok := d.snap.Flag(c.Flag)
	if !ok {
		return fmt.Errorf("flag %q: %w", c.Flag, ErrNotFound)
	}
	st := f.States[e.Key]
	if c.Enabled != nil {
		st.Enabled = *c.Enabled
	}
	if c.Value != nil {
		st.Value = *c.Value
	}
	st.Updated = time.Now()
	f.States[e.Key] = st
	return nil
}

// Archive implements Backend.
func (d *Demo) Archive(ctx context.Context, _ *core.Snapshot, flag string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return err
	}
	f, ok := d.snap.Flag(flag)
	if !ok {
		return fmt.Errorf("flag %q: %w", flag, ErrNotFound)
	}
	f.Archived = true
	kept := d.snap.Flags[:0]
	for _, x := range d.snap.Flags {
		if !x.Archived {
			kept = append(kept, x)
		}
	}
	d.snap.Flags = kept
	return nil
}

// Experiments implements Backend.
func (d *Demo) Experiments(ctx context.Context, _ *core.Snapshot) ([]core.Experiment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	out := append([]core.Experiment(nil), d.exps...)
	for i := range out {
		if out[i].Status == "running" && d.live(out[i].ID) != nil {
			out[i].Variants = append([]core.VariantResult(nil), out[i].Variants...)
			d.demoResults(&out[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Projects implements ProjectSwitcher.
func (d *Demo) Projects(context.Context) ([]Project, error) {
	return []Project{{ID: 1, Name: "Demo Project"}}, nil
}

// UseProject implements ProjectSwitcher (the demo has one project).
func (d *Demo) UseProject(Project) {}

// ProjectName implements ProjectSwitcher.
func (d *Demo) ProjectName() string { return "Demo Project" }
