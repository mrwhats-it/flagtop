package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrwhats-it/flagtop/internal/core"
)

// Flagsmith talks to the Flagsmith Admin API (cloud or self-hosted).
type Flagsmith struct {
	BaseURL string // e.g. http://localhost:8000/api/v1
	APIKey  string // organisation (master) API key
	Project string // project id or name; empty = first project
	HTTP    *http.Client

	mu        sync.Mutex
	projectID int
	projName  string
}

// NewFlagsmith builds a client. baseURL may omit /api/v1.
func NewFlagsmith(baseURL, apiKey, project string) *Flagsmith {
	b := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(b, "/api/v1") {
		b += "/api/v1"
	}
	return &Flagsmith{BaseURL: b, APIKey: apiKey, Project: project, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// Target implements Backend.
func (c *Flagsmith) Target() string {
	u, err := url.Parse(c.BaseURL)
	host := c.BaseURL
	if err == nil {
		host = u.Host
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.projName != "" {
		return host + " · " + c.projName
	}
	return host
}

// APIError is a non-2xx answer from Flagsmith.
type APIError struct {
	Status int
	Body   string
	kind   error
}

func (e *APIError) Error() string {
	b := strings.TrimSpace(e.Body)
	if len(b) > 200 {
		b = b[:200] + "…"
	}
	return fmt.Sprintf("flagsmith: HTTP %d: %s", e.Status, b)
}
func (e *APIError) Unwrap() error { return e.kind }

func (c *Flagsmith) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := path
	if !strings.HasPrefix(path, "http") {
		u = c.BaseURL + path
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Api-Key "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) || strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "no such host") {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w (%s): %v", ErrNetwork, c.BaseURL, err)
		}
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		e := &APIError{Status: resp.StatusCode, Body: string(data)}
		switch resp.StatusCode {
		case 401, 403:
			e.kind = ErrAuth
		case 404:
			e.kind = ErrNotFound
		case 409:
			e.kind = ErrConflict
		}
		return e
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("flagsmith: unexpected response from %s: %w", path, err)
		}
	}
	return nil
}

type page[T any] struct {
	Next    *string `json:"next"`
	Results []T     `json:"results"`
}

// list follows pagination. Endpoints that return a bare array also work.
func list[T any](ctx context.Context, c *Flagsmith, path string) ([]T, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	next := path + sep + "page_size=500"
	var all []T
	for i := 0; next != "" && i < 200; i++ {
		var raw json.RawMessage
		if err := c.do(ctx, "GET", next, nil, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 && raw[0] == '[' {
			var xs []T
			if err := json.Unmarshal(raw, &xs); err != nil {
				return nil, err
			}
			return append(all, xs...), nil
		}
		var p page[T]
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		all = append(all, p.Results...)
		next = ""
		if p.Next != nil {
			next = *p.Next
		}
	}
	return all, nil
}

type apiProject struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}
type apiEnv struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	APIKey string `json:"api_key"`
}
type apiTag struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}
type apiOwner struct {
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
}
type apiFeature struct {
	ID          int        `json:"id"`
	Name        string     `json:"name"`
	Type        string     `json:"type"`
	Description *string    `json:"description"`
	Created     time.Time  `json:"created_date"`
	Tags        []int      `json:"tags"`
	Owners      []apiOwner `json:"owners"`
	IsArchived  bool       `json:"is_archived"`
	MVOptions   []struct {
		ID int `json:"id"`
	} `json:"multivariate_options"`
	NumSegmentOverrides int `json:"num_segment_overrides"`
}
type apiState struct {
	ID             int             `json:"id"`
	Feature        int             `json:"feature"`
	Enabled        bool            `json:"enabled"`
	Value          json.RawMessage `json:"feature_state_value"`
	Updated        time.Time       `json:"updated_at"`
	FeatureSegment *int            `json:"feature_segment"`
	Identity       *int            `json:"identity"`
}

func valueString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw) // numbers and booleans keep their JSON form
}

func (c *Flagsmith) resolveProject(ctx context.Context) (int, string, error) {
	c.mu.Lock()
	if c.projectID != 0 {
		id, n := c.projectID, c.projName
		c.mu.Unlock()
		return id, n, nil
	}
	c.mu.Unlock()
	ps, err := list[apiProject](ctx, c, "/projects/")
	if err != nil {
		return 0, "", err
	}
	if len(ps) == 0 {
		return 0, "", fmt.Errorf("no projects visible to this API key: %w", ErrNotFound)
	}
	pick := -1
	if c.Project == "" {
		pick = 0
	} else {
		for i, p := range ps {
			if strconv.Itoa(p.ID) == c.Project || strings.EqualFold(p.Name, c.Project) {
				pick = i
				break
			}
		}
	}
	if pick < 0 {
		var names []string
		for _, p := range ps {
			names = append(names, p.Name)
		}
		return 0, "", fmt.Errorf("project %q not found (have: %s): %w", c.Project, strings.Join(names, ", "), ErrNotFound)
	}
	c.mu.Lock()
	c.projectID, c.projName = ps[pick].ID, ps[pick].Name
	c.mu.Unlock()
	return ps[pick].ID, ps[pick].Name, nil
}

// Load implements Backend: project, environments, features and per-env states.
// Environment states are fetched concurrently.
func (c *Flagsmith) Load(ctx context.Context) (*core.Snapshot, error) {
	pid, pname, err := c.resolveProject(ctx)
	if err != nil {
		return nil, err
	}
	var (
		envs       []apiEnv
		feats      []apiFeature
		tags       []apiTag
		e1, e2, e3 error
		wg         sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		envs, e1 = list[apiEnv](ctx, c, fmt.Sprintf("/environments/?project=%d", pid))
	}()
	go func() {
		defer wg.Done()
		feats, e2 = list[apiFeature](ctx, c, fmt.Sprintf("/projects/%d/features/", pid))
	}()
	go func() { defer wg.Done(); tags, e3 = list[apiTag](ctx, c, fmt.Sprintf("/projects/%d/tags/", pid)) }()
	wg.Wait()
	if err := errors.Join(e1, e2); err != nil {
		return nil, err
	}
	_ = e3 // tags are optional
	tagName := map[int]string{}
	for _, t := range tags {
		tagName[t.ID] = t.Label
	}

	// order environments before fetching states: states[i] belongs to envs[i]
	sort.Slice(envs, func(i, j int) bool { return envs[i].ID < envs[j].ID })
	states := make([][]apiState, len(envs))
	errs := make([]error, len(envs))
	for i, e := range envs {
		wg.Add(1)
		go func(i int, key string) {
			defer wg.Done()
			states[i], errs[i] = list[apiState](ctx, c, "/environments/"+url.PathEscape(key)+"/featurestates/")
		}(i, e.APIKey)
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	s := &core.Snapshot{Project: pname, ProjectID: pid, FetchedAt: time.Now()}
	for _, e := range envs {
		s.Envs = append(s.Envs, core.Env{ID: e.ID, Key: e.APIKey, Name: e.Name})
	}
	byID := map[int]*core.Flag{}
	for _, f := range feats {
		if f.IsArchived {
			continue
		}
		cf := core.Flag{ID: f.ID, Name: f.Name, Type: f.Type, Created: f.Created, Variants: len(f.MVOptions), States: map[string]core.State{}}
		if f.Description != nil {
			cf.Description = *f.Description
		}
		for _, t := range f.Tags {
			if n, ok := tagName[t]; ok {
				cf.Tags = append(cf.Tags, n)
			}
		}
		for _, o := range f.Owners {
			n := o.FirstName
			if n == "" {
				n = o.Email
			}
			cf.Owners = append(cf.Owners, n)
		}
		s.Flags = append(s.Flags, cf)
	}
	for i := range s.Flags {
		byID[s.Flags[i].ID] = &s.Flags[i]
	}
	// count segment overrides per (feature, env)
	for i, e := range envs {
		over := map[int]int{}
		for _, st := range states[i] {
			if st.FeatureSegment != nil {
				over[st.Feature]++
			}
		}
		for _, st := range states[i] {
			if st.FeatureSegment != nil || st.Identity != nil {
				continue
			}
			f, ok := byID[st.Feature]
			if !ok {
				continue
			}
			f.States[e.APIKey] = core.State{ID: st.ID, Enabled: st.Enabled, Value: valueString(st.Value), Updated: st.Updated, SegmentOverrides: over[st.Feature]}
		}
	}
	core.SortFlags(s.Flags)
	return s, nil
}

// Apply implements Backend by PATCHing the environment default feature state.
func (c *Flagsmith) Apply(ctx context.Context, s *core.Snapshot, ch Change) error {
	e, ok := s.Env(ch.Env)
	if !ok {
		return fmt.Errorf("environment %q: %w", ch.Env, ErrNotFound)
	}
	f, ok := s.Flag(ch.Flag)
	if !ok {
		return fmt.Errorf("flag %q: %w", ch.Flag, ErrNotFound)
	}
	st, ok := f.States[e.Key]
	if !ok || st.ID == 0 {
		return fmt.Errorf("flag %q has no state in %s: %w", f.Name, e.Name, ErrNotFound)
	}
	body := map[string]any{}
	if ch.Enabled != nil {
		body["enabled"] = *ch.Enabled
	}
	if ch.Value != nil {
		body["feature_state_value"] = typedValue(*ch.Value)
	}
	if len(body) == 0 {
		return nil
	}
	return c.do(ctx, "PATCH", fmt.Sprintf("/environments/%s/featurestates/%d/", url.PathEscape(e.Key), st.ID), body, nil)
}

// typedValue keeps integers and booleans typed, everything else is a string.
func typedValue(v string) any {
	if i, err := strconv.Atoi(v); err == nil && strconv.Itoa(i) == v {
		return i
	}
	if v == "true" || v == "false" {
		return v == "true"
	}
	return v
}

// Archive implements Backend.
func (c *Flagsmith) Archive(ctx context.Context, s *core.Snapshot, flag string) error {
	f, ok := s.Flag(flag)
	if !ok {
		return fmt.Errorf("flag %q: %w", flag, ErrNotFound)
	}
	return c.do(ctx, "PATCH", fmt.Sprintf("/projects/%d/features/%d/", s.ProjectID, f.ID), map[string]any{"is_archived": true}, nil)
}

type apiExperiment struct {
	ID      int             `json:"id"`
	Name    string          `json:"name"`
	Status  string          `json:"status"`
	Feature json.RawMessage `json:"feature"`
	Metrics []struct {
		MetricName string `json:"metric_name"`
	} `json:"metrics"`
}
type apiResults struct {
	Variants []struct {
		Variant     string `json:"variant"`
		Evaluations int    `json:"evaluations"`
		Conversions int    `json:"conversions"`
	} `json:"variants"`
	Statistics struct {
		ChanceToWin map[string]float64 `json:"chance_to_win"`
	} `json:"statistics"`
}

// Experiments implements Backend. Results are best effort: an experiment
// with no data yet is listed without variants.
func (c *Flagsmith) Experiments(ctx context.Context, s *core.Snapshot) ([]core.Experiment, error) {
	var out []core.Experiment
	for _, e := range s.Envs {
		xs, err := list[apiExperiment](ctx, c, "/environments/"+url.PathEscape(e.Key)+"/experiments/")
		if err != nil {
			var ae *APIError
			if errors.As(err, &ae) && ae.Status == 404 {
				return nil, fmt.Errorf("experiments API: %w", ErrUnsupported)
			}
			return nil, err
		}
		for _, x := range xs {
			ex := core.Experiment{ID: x.ID, Name: x.Name, Env: e.Name, Status: x.Status}
			var fobj struct {
				Name string `json:"name"`
				ID   int    `json:"id"`
			}
			var fid int
			if json.Unmarshal(x.Feature, &fobj) == nil && fobj.Name != "" {
				ex.Flag = fobj.Name
			} else if json.Unmarshal(x.Feature, &fid) == nil {
				for _, f := range s.Flags {
					if f.ID == fid {
						ex.Flag = f.Name
					}
				}
			}
			if len(x.Metrics) > 0 {
				ex.Metric = x.Metrics[0].MetricName
			}
			if x.Status == "running" || x.Status == "completed" || x.Status == "paused" {
				var r apiResults
				if err := c.do(ctx, "GET", fmt.Sprintf("/environments/%s/experiments/%d/results/", url.PathEscape(e.Key), x.ID), nil, &r); err == nil {
					for _, v := range r.Variants {
						p, ok := r.Statistics.ChanceToWin[v.Variant]
						if !ok {
							p = -1
						}
						ex.Variants = append(ex.Variants, core.VariantResult{Name: v.Variant, Exposures: v.Evaluations, Conversions: v.Conversions, WinProbability: p})
					}
				}
			}
			out = append(out, ex)
		}
	}
	return out, nil
}

// Raw exposes the underlying request helper for the seed command.
func (c *Flagsmith) Raw(ctx context.Context, method, path string, body, out any) error {
	return c.do(ctx, method, path, body, out)
}

// Projects implements ProjectSwitcher: every project the API key can see.
func (c *Flagsmith) Projects(ctx context.Context) ([]Project, error) {
	ps, err := list[apiProject](ctx, c, "/projects/")
	if err != nil {
		return nil, err
	}
	out := make([]Project, len(ps))
	for i, p := range ps {
		out[i] = Project{ID: p.ID, Name: p.Name}
	}
	return out, nil
}

// UseProject implements ProjectSwitcher; the next Load reads that project.
func (c *Flagsmith) UseProject(p Project) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.projectID, c.projName, c.Project = p.ID, p.Name, strconv.Itoa(p.ID)
}

// ProjectName implements ProjectSwitcher.
func (c *Flagsmith) ProjectName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.projName
}
