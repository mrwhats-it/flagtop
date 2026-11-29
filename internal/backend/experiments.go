package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrwhats-it/flagtop/internal/core"
)

// Experimenter is implemented by backends that can run Flagsmith
// Experimentation: read how an experiment splits identities, change its
// rollout, send events, and create new experiments.
type Experimenter interface {
	// Allocation reads the experiment's current split from the environment
	// document, the data a server-side SDK uses for local evaluation.
	Allocation(ctx context.Context, s *core.Snapshot, x core.Experiment) (core.Allocation, error)
	// CheckAssignments asks Flagsmith which variant each identifier gets and
	// counts how many agree with a.Assign.
	CheckAssignments(ctx context.Context, s *core.Snapshot, x core.Experiment, a core.Allocation, ids []string) (matched int, err error)
	SetRollout(ctx context.Context, s *core.Snapshot, x core.Experiment, percent float64) error
	SendEvents(ctx context.Context, s *core.Snapshot, x core.Experiment, evs []core.Event) error
	// RefreshResults asks Flagsmith to recompute results. Flagsmith allows
	// this once every 5 minutes; earlier calls return ErrThrottled.
	RefreshResults(ctx context.Context, s *core.Snapshot, x core.Experiment) error
	CreateExperiment(ctx context.Context, s *core.Snapshot, spec ExperimentSpec) (core.Experiment, error)
}

// ExperimentSpec describes a new two-arm experiment on a multivariate flag.
type ExperimentSpec struct {
	Env        string  `json:"env"`
	Flag       string  `json:"flag"`
	Name       string  `json:"name"`
	Hypothesis string  `json:"hypothesis"`
	Control    string  `json:"control"`     // value served to control
	Variant    string  `json:"variant"`     // value served to the variant
	VariantKey string  `json:"variant_key"` // short name of the variant in results
	Metric     string  `json:"metric"`      // event name that counts as a conversion
	Rollout    float64 `json:"rollout_percent"`
}

// RolloutSteps are the rollout percentages the dashboard steps through.
var RolloutSteps = []float64{5, 10, 25, 50, 75, 100}

// NextRollout returns the next step up (dir>0) or down (dir<0) from cur.
func NextRollout(cur float64, dir int) float64 {
	if dir > 0 {
		for _, s := range RolloutSteps {
			if s > cur+0.001 {
				return s
			}
		}
		return 100
	}
	for i := len(RolloutSteps) - 1; i >= 0; i-- {
		if RolloutSteps[i] < cur-0.001 {
			return RolloutSteps[i]
		}
	}
	return RolloutSteps[0]
}

// ---------- Flagsmith ----------

type apiExperiment struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Hypothesis string `json:"hypothesis"`
	Feature    json.RawMessage
	Metrics    []struct {
		Metric     int    `json:"metric"`
		MetricName string `json:"metric_name"`
	} `json:"metrics"`
	Rollout *struct {
		RolloutPercentage float64 `json:"rollout_percentage"`
	} `json:"experiment_rollout"`
}

type apiExpFeature struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Initial   any    `json:"initial_value"`
	MVOptions []struct {
		ID    int     `json:"id"`
		Value *string `json:"string_value"`
		Key   *string `json:"key"`
	} `json:"multivariate_options"`
}

type apiResultsResp struct {
	Results *struct {
		AsOf    *time.Time `json:"as_of"`
		Payload *struct {
			Metrics []struct {
				Variants map[string]struct {
					N   int     `json:"n"`
					Sum float64 `json:"sum"`
				} `json:"variants"`
				Inference map[string]*struct {
					Lift        float64 `json:"lift"`
					ChanceToWin float64 `json:"chance_to_win"`
				} `json:"inference"`
			} `json:"metrics"`
		} `json:"payload"`
	} `json:"results"`
}

func expPath(envKey string, id int, rest string) string {
	return fmt.Sprintf("/environments/%s/experiments/%d/%s", url.PathEscape(envKey), id, rest)
}

// Experiments implements Backend. Results are the ones Flagsmith computed
// last (see RefreshResults); an experiment with no results has no variants.
func (c *Flagsmith) Experiments(ctx context.Context, s *core.Snapshot) ([]core.Experiment, error) {
	// Each request costs about 0.5 s on a self-hosted server (API key
	// hashing), so environments and experiments load in parallel.
	per := make([][]core.Experiment, len(s.Envs))
	errs := make([]error, len(s.Envs))
	var wg sync.WaitGroup
	for i, e := range s.Envs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			per[i], errs[i] = c.envExperiments(ctx, s, e)
		}()
	}
	wg.Wait()
	var out []core.Experiment
	for i := range s.Envs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		out = append(out, per[i]...)
	}
	return out, nil
}

func (c *Flagsmith) envExperiments(ctx context.Context, s *core.Snapshot, e core.Env) ([]core.Experiment, error) {
	{
		xs, err := list[apiExperiment](ctx, c, "/environments/"+url.PathEscape(e.Key)+"/experiments/")
		if err != nil {
			var ae *APIError
			if errors.As(err, &ae) && (ae.Status == 404 || ae.Status == 403) {
				return nil, fmt.Errorf("experiments API: %w", ErrUnsupported)
			}
			return nil, err
		}
		events := map[int]string{}
		if len(xs) > 0 {
			type metric struct {
				ID         int            `json:"id"`
				Definition map[string]any `json:"definition"`
			}
			if ms, err := list[metric](ctx, c, "/environments/"+url.PathEscape(e.Key)+"/experiment-metrics/"); err == nil {
				for _, m := range ms {
					if ev, ok := m.Definition["event"].(string); ok {
						events[m.ID] = ev
					}
				}
			}
		}
		out := make([]core.Experiment, len(xs))
		var wg sync.WaitGroup
		for i, x := range xs {
			ex := core.Experiment{ID: x.ID, Name: x.Name, Env: e.Name, Status: x.Status, Hypothesis: x.Hypothesis, Rollout: -1}
			values := map[string]string{}
			var f apiExpFeature
			var fid int
			if json.Unmarshal(x.Feature, &f) == nil && f.Name != "" {
				ex.Flag = f.Name
				values[core.ControlKey] = fmt.Sprint(f.Initial)
				for _, o := range f.MVOptions {
					if o.Key != nil && o.Value != nil {
						values[*o.Key] = *o.Value
					}
				}
			} else if json.Unmarshal(x.Feature, &fid) == nil {
				for _, fl := range s.Flags {
					if fl.ID == fid {
						ex.Flag = fl.Name
					}
				}
			}
			if len(x.Metrics) > 0 {
				ex.Metric, ex.MetricEvent = x.Metrics[0].MetricName, events[x.Metrics[0].Metric]
			}
			out[i] = ex
			if x.Status == "running" {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var d apiExperiment
					if err := c.do(ctx, "GET", expPath(e.Key, x.ID, ""), nil, &d); err == nil && d.Rollout != nil {
						out[i].Rollout = d.Rollout.RolloutPercentage
					}
				}()
			}
			if x.Status == "running" || x.Status == "completed" || x.Status == "paused" {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var r apiResultsResp
					if err := c.do(ctx, "GET", expPath(e.Key, x.ID, "results/"), nil, &r); err == nil {
						out[i].Variants, out[i].ResultsAt = resultsVariants(r, values)
					}
				}()
			}
		}
		wg.Wait()
		return out, nil
	}
}

// resultsVariants turns Flagsmith's results payload into variant rows:
// control first, then the variants by name. The "" group (identities that
// saw more than one variant) is left out, as Flagsmith's UI does.
func resultsVariants(r apiResultsResp, values map[string]string) ([]core.VariantResult, time.Time) {
	if r.Results == nil || r.Results.Payload == nil || len(r.Results.Payload.Metrics) == 0 {
		return nil, time.Time{}
	}
	var asOf time.Time
	if r.Results.AsOf != nil {
		asOf = *r.Results.AsOf
	}
	m := r.Results.Payload.Metrics[0]
	var names []string
	for k := range m.Variants {
		if k != "" && k != core.ControlKey {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	if _, ok := m.Variants[core.ControlKey]; ok {
		names = append([]string{core.ControlKey}, names...)
	}
	var out []core.VariantResult
	treat, treatP := 0, -1.0
	for _, k := range names {
		v := m.Variants[k]
		row := core.VariantResult{Name: k, Exposures: v.N, Conversions: int(v.Sum), WinProbability: -1, Value: values[k]}
		if inf := m.Inference[k]; inf != nil && k != core.ControlKey {
			row.WinProbability, row.Lift = inf.ChanceToWin, inf.Lift
			treat++
			treatP = inf.ChanceToWin
		}
		out = append(out, row)
	}
	// With one variant, control's chance to be best is the complement.
	if treat == 1 && len(out) > 0 && out[0].Name == core.ControlKey {
		out[0].WinProbability = 1 - treatP
	}
	return out, asOf
}

// ---------- environment document (local evaluation) ----------

type docCondition struct {
	Operator string `json:"operator"`
	Value    string `json:"value"`
	Property string `json:"property_"`
}
type docRule struct {
	Rules      []docRule      `json:"rules"`
	Conditions []docCondition `json:"conditions"`
}
type docFS struct {
	Feature struct {
		Name string `json:"name"`
	} `json:"feature"`
	Enabled  bool            `json:"enabled"`
	DjangoID *int            `json:"django_id"`
	UUID     string          `json:"featurestate_uuid"`
	Value    json.RawMessage `json:"feature_state_value"`
	MV       []struct {
		ID     *int `json:"id"`
		Option struct {
			Value any     `json:"value"`
			Key   *string `json:"key"`
		} `json:"multivariate_feature_option"`
		Percent float64 `json:"percentage_allocation"`
	} `json:"multivariate_feature_state_values"`
	Metadata struct {
		Experiment *struct {
			ID           int  `json:"id"`
			InExperiment bool `json:"in_experiment"`
		} `json:"experiment"`
	} `json:"metadata"`
}
type envDoc struct {
	APIKey    string `json:"api_key"`
	Composite bool   `json:"use_identity_composite_key_for_hashing"`
	Project   struct {
		Segments []struct {
			ID            int       `json:"id"`
			Rules         []docRule `json:"rules"`
			FeatureStates []docFS   `json:"feature_states"`
		} `json:"segments"`
	} `json:"project"`
}

func flattenConditions(rs []docRule) []docCondition {
	var out []docCondition
	for _, r := range rs {
		out = append(out, r.Conditions...)
		out = append(out, flattenConditions(r.Rules)...)
	}
	return out
}

// serverKey returns a server-side environment key, creating one named
// "flagtop" if the environment has none. Local evaluation needs it.
func (c *Flagsmith) serverKey(ctx context.Context, envKey string) (string, error) {
	c.mu.Lock()
	k := c.serverKeys[envKey]
	c.mu.Unlock()
	if k != "" {
		return k, nil
	}
	type apiKey struct {
		Key    string `json:"key"`
		Active bool   `json:"active"`
	}
	keys, err := list[apiKey](ctx, c, "/environments/"+url.PathEscape(envKey)+"/api-keys/")
	if err != nil {
		return "", err
	}
	for _, x := range keys {
		if x.Active && x.Key != "" {
			k = x.Key
			break
		}
	}
	if k == "" {
		var created apiKey
		if err := c.do(ctx, "POST", "/environments/"+url.PathEscape(envKey)+"/api-keys/", map[string]any{"name": "flagtop"}, &created); err != nil {
			return "", err
		}
		k = created.Key
	}
	c.mu.Lock()
	if c.serverKeys == nil {
		c.serverKeys = map[string]string{}
	}
	c.serverKeys[envKey] = k
	c.mu.Unlock()
	return k, nil
}

// Allocation implements Experimenter.
func (c *Flagsmith) Allocation(ctx context.Context, s *core.Snapshot, x core.Experiment) (core.Allocation, error) {
	e, ok := s.Env(x.Env)
	if !ok {
		return core.Allocation{}, fmt.Errorf("environment %q: %w", x.Env, ErrNotFound)
	}
	sk, err := c.serverKey(ctx, e.Key)
	if err != nil {
		return core.Allocation{}, err
	}
	var doc envDoc
	if err := c.doEnv(ctx, "GET", "/environment-document/", sk, nil, &doc); err != nil {
		return core.Allocation{}, err
	}
	if !doc.Composite {
		return core.Allocation{}, fmt.Errorf("%w: environment %s hashes identities by database id, which local evaluation cannot reproduce", ErrUnsupported, e.Name)
	}
	for _, seg := range doc.Project.Segments {
		for _, fs := range seg.FeatureStates {
			mx := fs.Metadata.Experiment
			if mx == nil || mx.ID != x.ID || !mx.InExperiment {
				continue
			}
			a := core.Allocation{ExperimentID: x.ID, Flag: fs.Feature.Name, Env: e.Name, SegmentKey: fmt.Sprint(seg.ID),
				HashPrefix: doc.APIKey + "_", Control: core.Arm{Key: core.ControlKey, Value: valueString(fs.Value)}}
			if fs.DjangoID != nil {
				a.Seed = fmt.Sprint(*fs.DjangoID)
			} else {
				a.Seed = fs.UUID
			}
			if !fs.Enabled {
				a.Rollout = 0
			}
			split := 0
			for _, cond := range flattenConditions(seg.Rules) {
				if cond.Operator != "PERCENTAGE_SPLIT" {
					return core.Allocation{}, fmt.Errorf("%w: experiment %q targets an audience; simulated shoppers have no traits", ErrUnsupported, x.Name)
				}
				fmt.Sscan(cond.Value, &a.Rollout)
				split++
			}
			if split != 1 {
				return core.Allocation{}, fmt.Errorf("%w: unexpected rollout rule for experiment %q", ErrUnsupported, x.Name)
			}
			mv := fs.MV
			sort.SliceStable(mv, func(i, j int) bool {
				if mv[i].ID == nil || mv[j].ID == nil {
					return false
				}
				return *mv[i].ID < *mv[j].ID
			})
			total := 0.0
			for _, v := range mv {
				if v.Option.Key == nil {
					return core.Allocation{}, fmt.Errorf("%w: a variant of %s has no key; give each variant a key in Flagsmith", ErrUnsupported, a.Flag)
				}
				a.Variants = append(a.Variants, core.Arm{Key: *v.Option.Key, Value: fmt.Sprint(v.Option.Value), Weight: v.Percent})
				total += v.Percent
			}
			a.Control.Weight = 100 - total
			return a, nil
		}
	}
	return core.Allocation{}, fmt.Errorf("experiment %q is not serving traffic in %s (is it running?): %w", x.Name, e.Name, ErrNotFound)
}

// CheckAssignments implements Experimenter. It uses Flagsmith's remote
// evaluation (the identities endpoint), one request per identifier.
func (c *Flagsmith) CheckAssignments(ctx context.Context, s *core.Snapshot, x core.Experiment, a core.Allocation, ids []string) (int, error) {
	e, ok := s.Env(x.Env)
	if !ok {
		return 0, fmt.Errorf("environment %q: %w", x.Env, ErrNotFound)
	}
	matched := 0
	for _, id := range ids {
		var r struct {
			Flags []struct {
				Feature struct {
					Name string `json:"name"`
				} `json:"feature"`
				Variant  *string `json:"variant"`
				Metadata struct {
					Experiment *struct {
						InExperiment bool `json:"in_experiment"`
					} `json:"experiment"`
				} `json:"metadata"`
			} `json:"flags"`
		}
		if err := c.doEnv(ctx, "GET", "/identities/?identifier="+url.QueryEscape(id), e.Key, nil, &r); err != nil {
			return matched, err
		}
		in, arm := a.Assign(id)
		for _, f := range r.Flags {
			if f.Feature.Name != a.Flag {
				continue
			}
			srvIn := f.Metadata.Experiment != nil && f.Metadata.Experiment.InExperiment
			srvArm := core.ControlKey
			if f.Variant != nil {
				srvArm = *f.Variant
			}
			if srvIn == in && (!in || srvArm == arm.Key) {
				matched++
			}
		}
	}
	return matched, nil
}

// SetRollout implements Experimenter: it changes only the enrolled share,
// keeping the values and variant weights.
func (c *Flagsmith) SetRollout(ctx context.Context, s *core.Snapshot, x core.Experiment, percent float64) error {
	e, ok := s.Env(x.Env)
	if !ok {
		return fmt.Errorf("environment %q: %w", x.Env, ErrNotFound)
	}
	var d map[string]any
	if err := c.do(ctx, "GET", expPath(e.Key, x.ID, ""), nil, &d); err != nil {
		return err
	}
	ro, ok := d["experiment_rollout"].(map[string]any)
	if !ok {
		return fmt.Errorf("%w: experiment %q has no rollout", ErrUnsupported, x.Name)
	}
	ro["rollout_percentage"] = percent
	delete(ro, "audience") // omitted = unchanged
	return c.do(ctx, "PATCH", expPath(e.Key, x.ID, "rollout/"), ro, nil)
}

// SendEvents implements Experimenter, in batches below Flagsmith's 2 MB limit.
func (c *Flagsmith) SendEvents(ctx context.Context, s *core.Snapshot, x core.Experiment, evs []core.Event) error {
	e, ok := s.Env(x.Env)
	if !ok {
		return fmt.Errorf("environment %q: %w", x.Env, ErrNotFound)
	}
	for len(evs) > 0 {
		n := min(len(evs), 2000)
		var r struct {
			Accepted int `json:"accepted"`
		}
		err := c.doEnv(ctx, "POST", "/events/", e.Key, map[string]any{"events": evs[:n]}, &r)
		if err != nil {
			var ae *APIError
			if errors.As(err, &ae) && ae.Status == 404 {
				return fmt.Errorf("%w: %s does not store experiment events in Flagsmith; `flagtop experiment new` sets that up", ErrUnsupported, e.Name)
			}
			return err
		}
		evs = evs[n:]
	}
	return nil
}

// RefreshResults implements Experimenter.
func (c *Flagsmith) RefreshResults(ctx context.Context, s *core.Snapshot, x core.Experiment) error {
	e, ok := s.Env(x.Env)
	if !ok {
		return fmt.Errorf("environment %q: %w", x.Env, ErrNotFound)
	}
	return c.do(ctx, "POST", expPath(e.Key, x.ID, "results/refresh/"), nil, nil)
}

// CreateExperiment implements Experimenter. It sets up everything an
// experiment needs on a self-hosted server: event storage in Flagsmith's own
// database, the multivariate flag, the metric, then creates and starts it.
func (c *Flagsmith) CreateExperiment(ctx context.Context, s *core.Snapshot, sp ExperimentSpec) (core.Experiment, error) {
	e, ok := s.Env(sp.Env)
	if !ok {
		return core.Experiment{}, fmt.Errorf("environment %q: %w", sp.Env, ErrNotFound)
	}
	ek := url.PathEscape(e.Key)
	// 1. event storage
	type wh struct {
		Config map[string]any `json:"config"`
	}
	whs, err := list[wh](ctx, c, "/environments/"+ek+"/warehouse-connections/")
	if err != nil {
		return core.Experiment{}, fmt.Errorf("warehouse connections: %w", err)
	}
	if len(whs) == 0 {
		if err := c.do(ctx, "POST", "/environments/"+ek+"/warehouse-connections/",
			map[string]any{"warehouse_type": "postgres", "config": map[string]any{"source": "flagsmith_database"}}, nil); err != nil {
			return core.Experiment{}, fmt.Errorf("store events in Flagsmith's database: %w", err)
		}
	}
	// 2. the multivariate flag and its keyed variant
	optID, err := c.ensureVariant(ctx, s, sp)
	if err != nil {
		return core.Experiment{}, err
	}
	// 3. the metric
	type metric struct {
		ID         int            `json:"id"`
		Definition map[string]any `json:"definition"`
	}
	ms, err := list[metric](ctx, c, "/environments/"+ek+"/experiment-metrics/")
	if err != nil {
		return core.Experiment{}, fmt.Errorf("metrics: %w", err)
	}
	metricID := 0
	for _, m := range ms {
		if m.Definition["event"] == sp.Metric {
			metricID = m.ID
		}
	}
	if metricID == 0 {
		var m metric
		if err := c.do(ctx, "POST", "/environments/"+ek+"/experiment-metrics/", map[string]any{
			"name": sp.Metric, "aggregation": "occurrence", "direction": "up",
			"definition": map[string]any{"version": 1, "event": sp.Metric}}, &m); err != nil {
			return core.Experiment{}, fmt.Errorf("create metric: %w", err)
		}
		metricID = m.ID
	}
	// 4. the experiment
	f, _ := s.Flag(sp.Flag)
	var created struct {
		ID int `json:"id"`
	}
	body := map[string]any{"feature": f.ID, "name": sp.Name, "hypothesis": sp.Hypothesis,
		"metrics": []map[string]any{{"metric": metricID, "expected_direction": "increase"}},
		"experiment_rollout": map[string]any{"enabled": true, "rollout_percentage": sp.Rollout,
			"feature_state_value":               map[string]any{"type": "string", "value": sp.Control},
			"multivariate_feature_state_values": []map[string]any{{"multivariate_feature_option": optID, "percentage_allocation": 50}}}}
	if err := c.do(ctx, "POST", "/environments/"+ek+"/experiments/", body, &created); err != nil {
		return core.Experiment{}, fmt.Errorf("create experiment: %w", err)
	}
	if err := c.do(ctx, "POST", expPath(e.Key, created.ID, "start/"), nil, nil); err != nil {
		return core.Experiment{}, fmt.Errorf("start experiment: %w", err)
	}
	return core.Experiment{ID: created.ID, Name: sp.Name, Flag: sp.Flag, Env: e.Name, Status: "running", Metric: sp.Metric,
		MetricEvent: sp.Metric, Hypothesis: sp.Hypothesis, Rollout: sp.Rollout}, nil
}

// ensureVariant makes sure sp.Flag is a multivariate flag with a variant
// keyed sp.VariantKey, creating the flag or the variant when missing, and
// returns the variant's option id. The snapshot is updated with a new flag.
func (c *Flagsmith) ensureVariant(ctx context.Context, s *core.Snapshot, sp ExperimentSpec) (int, error) {
	type opt struct {
		ID    int     `json:"id"`
		Value *string `json:"string_value"`
		Key   *string `json:"key"`
	}
	newOpt := map[string]any{"type": "unicode", "string_value": sp.Variant, "key": sp.VariantKey, "default_percentage_allocation": 0}
	f, ok := s.Flag(sp.Flag)
	if !ok {
		var created struct {
			ID   int    `json:"id"`
			Type string `json:"type"`
			Opts []opt  `json:"multivariate_options"`
		}
		if err := c.do(ctx, "POST", fmt.Sprintf("/projects/%d/features/", s.ProjectID), map[string]any{
			"name": sp.Flag, "type": "MULTIVARIATE", "initial_value": sp.Control, "default_enabled": true,
			"description":          "Experiment: " + sp.Name,
			"multivariate_options": []map[string]any{newOpt}}, &created); err != nil {
			return 0, fmt.Errorf("create flag %s: %w", sp.Flag, err)
		}
		s.Flags = append(s.Flags, core.Flag{ID: created.ID, Name: sp.Flag, Type: "MULTIVARIATE", Variants: 1, States: map[string]core.State{}})
		for _, o := range created.Opts {
			if o.Key != nil && *o.Key == sp.VariantKey {
				return o.ID, nil
			}
			if o.Value != nil && *o.Value == sp.Variant {
				return o.ID, c.setVariantKey(ctx, s.ProjectID, created.ID, o.ID, sp)
			}
		}
		return 0, fmt.Errorf("flag %s was created without its variant", sp.Flag)
	}
	if !strings.EqualFold(f.Type, "MULTIVARIATE") && f.Variants == 0 {
		return 0, fmt.Errorf("flag %s is a standard flag; experiments need a multivariate flag (pick a new flag name)", sp.Flag)
	}
	path := fmt.Sprintf("/projects/%d/features/%d/mv-options/", s.ProjectID, f.ID)
	opts, err := list[opt](ctx, c, path)
	if err != nil {
		return 0, err
	}
	for _, o := range opts {
		if o.Key != nil && *o.Key == sp.VariantKey {
			return o.ID, nil
		}
	}
	for _, o := range opts {
		if o.Key == nil && o.Value != nil && *o.Value == sp.Variant {
			return o.ID, c.setVariantKey(ctx, s.ProjectID, f.ID, o.ID, sp)
		}
	}
	newOpt["feature"] = f.ID
	var o opt
	if err := c.do(ctx, "POST", path, newOpt, &o); err != nil {
		return 0, fmt.Errorf("add variant to %s: %w", sp.Flag, err)
	}
	return o.ID, nil
}

// setVariantKey names an existing variant. Flagsmith's PATCH of an option
// fails without the full body, so this sends all of it.
func (c *Flagsmith) setVariantKey(ctx context.Context, project, feature, option int, sp ExperimentSpec) error {
	return c.do(ctx, "PUT", fmt.Sprintf("/projects/%d/features/%d/mv-options/%d/", project, feature, option), map[string]any{
		"feature": feature, "type": "unicode", "string_value": sp.Variant, "key": sp.VariantKey, "default_percentage_allocation": 0}, nil)
}

// ---------- Demo ----------

type demoLive struct {
	alloc core.Allocation
	stats map[string]*core.ArmStats
	seen  map[string]bool
}

func (d *Demo) live(id int) *demoLive {
	if d.lives == nil {
		d.lives = map[int]*demoLive{}
	}
	if l := d.lives[id]; l != nil {
		return l
	}
	for _, x := range d.exps {
		if x.ID != id || x.Status != "running" {
			continue
		}
		a := core.Allocation{ExperimentID: id, Flag: x.Flag, Env: x.Env, Rollout: 20, SegmentKey: fmt.Sprint(900 + id),
			Seed: fmt.Sprint(800 + id), HashPrefix: "prd-key_", Control: core.Arm{Key: core.ControlKey, Value: "control", Weight: 50}}
		l := &demoLive{stats: map[string]*core.ArmStats{}, seen: map[string]bool{}}
		for _, v := range x.Variants {
			l.stats[v.Name] = &core.ArmStats{N: v.Exposures, Conv: v.Conversions}
			if v.Name == core.ControlKey {
				a.Control.Value = v.Value
			} else {
				a.Variants = append(a.Variants, core.Arm{Key: v.Name, Value: v.Value, Weight: 50})
			}
		}
		if x.Rollout > 0 {
			a.Rollout = x.Rollout
		}
		l.alloc = a
		d.lives[id] = l
		return l
	}
	return nil
}

func (d *Demo) demoRunning(x core.Experiment) (*demoLive, error) {
	l := d.live(x.ID)
	if l == nil {
		return nil, fmt.Errorf("experiment %q is not running: %w", x.Name, ErrNotFound)
	}
	return l, nil
}

// Allocation implements Experimenter.
func (d *Demo) Allocation(ctx context.Context, _ *core.Snapshot, x core.Experiment) (core.Allocation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return core.Allocation{}, err
	}
	l, err := d.demoRunning(x)
	if err != nil {
		return core.Allocation{}, err
	}
	return l.alloc, nil
}

// CheckAssignments implements Experimenter (the demo evaluates locally too).
func (d *Demo) CheckAssignments(_ context.Context, _ *core.Snapshot, _ core.Experiment, _ core.Allocation, ids []string) (int, error) {
	return len(ids), nil
}

// SetRollout implements Experimenter.
func (d *Demo) SetRollout(ctx context.Context, _ *core.Snapshot, x core.Experiment, percent float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return err
	}
	l, err := d.demoRunning(x)
	if err != nil {
		return err
	}
	l.alloc.Rollout = percent
	for i := range d.exps {
		if d.exps[i].ID == x.ID {
			d.exps[i].Rollout = percent
		}
	}
	return nil
}

// SendEvents implements Experimenter: the demo counts the events itself.
func (d *Demo) SendEvents(_ context.Context, _ *core.Snapshot, x core.Experiment, evs []core.Event) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	l, err := d.demoRunning(x)
	if err != nil {
		return err
	}
	arm := map[string]string{}
	for _, e := range evs {
		if e.Event == core.ExposureEvent {
			k := fmt.Sprint(e.Value)
			arm[e.Identifier] = k
			if l.stats[k] == nil {
				l.stats[k] = &core.ArmStats{}
			}
			l.stats[k].N++
		}
	}
	for _, e := range evs {
		if e.Event != core.ExposureEvent && !l.seen[e.Identifier] {
			if k, ok := arm[e.Identifier]; ok {
				l.stats[k].Conv++
				l.seen[e.Identifier] = true
			}
		}
	}
	return nil
}

// RefreshResults implements Experimenter: demo results are always current.
func (d *Demo) RefreshResults(context.Context, *core.Snapshot, core.Experiment) error { return nil }

// CreateExperiment implements Experimenter.
func (d *Demo) CreateExperiment(ctx context.Context, s *core.Snapshot, sp ExperimentSpec) (core.Experiment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.wait(ctx); err != nil {
		return core.Experiment{}, err
	}
	if _, ok := d.snap.Env(sp.Env); !ok {
		return core.Experiment{}, fmt.Errorf("environment %q: %w", sp.Env, ErrNotFound)
	}
	id := len(d.exps) + 1
	for _, x := range d.exps {
		id = max(id, x.ID+1)
	}
	x := core.Experiment{ID: id, Name: sp.Name, Flag: sp.Flag, Env: sp.Env, Status: "running", Metric: sp.Metric, Hypothesis: sp.Hypothesis, Rollout: sp.Rollout,
		Variants: []core.VariantResult{{Name: core.ControlKey, Value: sp.Control, WinProbability: -1}, {Name: sp.VariantKey, Value: sp.Variant, WinProbability: -1}}}
	d.exps = append(d.exps, x)
	return x, nil
}

// demoResults rebuilds a running demo experiment's variants from its counts.
func (d *Demo) demoResults(x *core.Experiment) {
	l := d.lives[x.ID]
	if l == nil {
		return
	}
	x.Rollout = l.alloc.Rollout
	x.ResultsAt = time.Now()
	var ctl core.ArmStats
	if c := l.stats[core.ControlKey]; c != nil {
		ctl = *c
	}
	for i := range x.Variants {
		v := &x.Variants[i]
		if st := l.stats[v.Name]; st != nil {
			v.Exposures, v.Conversions = st.N, st.Conv
		}
	}
	treat, p := 0, -1.0
	for i := range x.Variants {
		v := &x.Variants[i]
		if v.Name == core.ControlKey {
			continue
		}
		v.WinProbability = -1
		if lift, ch, ok := core.ChanceToWin(ctl, core.ArmStats{N: v.Exposures, Conv: v.Conversions}); ok {
			v.Lift, v.WinProbability = lift, ch
			treat++
			p = ch
		}
	}
	for i := range x.Variants {
		if x.Variants[i].Name == core.ControlKey {
			x.Variants[i].WinProbability = -1
			if treat == 1 {
				x.Variants[i].WinProbability = 1 - p
			}
		}
	}
}
