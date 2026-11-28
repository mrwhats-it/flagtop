package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeFlagsmith serves the handful of Admin API endpoints flagtop uses.
func fakeFlagsmith(t *testing.T) (*httptest.Server, *[]string) {
	var patches []string
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Api-Key good" {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"detail":"Invalid API key"}`))
				return
			}
			h(w, r)
		}
	}
	js := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	var base string
	mux.HandleFunc("/api/v1/projects/", auth(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/projects/":
			js(w, []map[string]any{{"id": 7, "name": "Shop"}, {"id": 8, "name": "Other"}}) // bare array
		case r.URL.Path == "/api/v1/projects/7/features/":
			if r.URL.Query().Get("page") == "2" {
				js(w, map[string]any{"next": nil, "results": []map[string]any{
					{"id": 3, "name": "archived_one", "type": "STANDARD", "created_date": "2026-01-01T00:00:00Z", "is_archived": true},
				}})
				return
			}
			next := base + "/api/v1/projects/7/features/?page=2"
			js(w, map[string]any{"next": next, "results": []map[string]any{
				{"id": 1, "name": "checkout", "type": "STANDARD", "created_date": "2026-01-01T00:00:00Z", "tags": []int{5}, "description": "new checkout",
					"owners": []map[string]any{{"email": "a@x.io", "first_name": "Asha"}}},
				{"id": 2, "name": "limit", "type": "MULTIVARIATE", "created_date": "2026-02-01T00:00:00Z", "description": nil,
					"multivariate_options": []map[string]any{{"id": 1}, {"id": 2}}},
			}})
		case r.URL.Path == "/api/v1/projects/7/tags/":
			js(w, map[string]any{"results": []map[string]any{{"id": 5, "label": "growth"}}})
		case strings.HasPrefix(r.URL.Path, "/api/v1/projects/7/features/") && r.Method == "PATCH":
			b, _ := io.ReadAll(r.Body)
			patches = append(patches, r.URL.Path+" "+string(b))
			js(w, map[string]any{})
		default:
			w.WriteHeader(404)
		}
	}))
	mux.HandleFunc("/api/v1/environments/", auth(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/api/v1/environments/":
			if r.URL.Query().Get("project") != "7" {
				t.Errorf("environments queried for project %q", r.URL.Query().Get("project"))
			}
			js(w, map[string]any{"results": []map[string]any{{"id": 2, "name": "Production", "api_key": "prodkey"}, {"id": 1, "name": "Staging", "api_key": "stgkey"}}})
		case p == "/api/v1/environments/stgkey/featurestates/":
			js(w, map[string]any{"results": []map[string]any{
				{"id": 11, "feature": 1, "enabled": true, "feature_state_value": nil, "updated_at": "2026-03-01T00:00:00Z"},
				{"id": 12, "feature": 2, "enabled": true, "feature_state_value": 100, "updated_at": "2026-03-01T00:00:00Z"},
			}})
		case p == "/api/v1/environments/prodkey/featurestates/":
			seg := 9
			js(w, map[string]any{"results": []map[string]any{
				{"id": 21, "feature": 1, "enabled": false, "feature_state_value": "", "updated_at": "2026-03-02T00:00:00Z"},
				{"id": 22, "feature": 2, "enabled": true, "feature_state_value": "200", "updated_at": "2026-03-02T00:00:00Z"},
				{"id": 23, "feature": 1, "enabled": true, "feature_state_value": "seg", "feature_segment": seg, "updated_at": "2026-03-02T00:00:00Z"},
			}})
		case strings.HasSuffix(p, "/experiments/"):
			js(w, map[string]any{"results": []map[string]any{}})
		case strings.Contains(p, "/featurestates/") && r.Method == "PATCH":
			b, _ := io.ReadAll(r.Body)
			patches = append(patches, p+" "+string(b))
			js(w, map[string]any{})
		default:
			w.WriteHeader(404)
		}
	}))
	srv := httptest.NewServer(mux)
	base = srv.URL
	t.Cleanup(srv.Close)
	return srv, &patches
}

func TestLoadMapsAPI(t *testing.T) {
	srv, _ := fakeFlagsmith(t)
	c := NewFlagsmith(srv.URL, "good", "shop") // name match is case-insensitive
	s, err := c.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != "Shop" || s.ProjectID != 7 {
		t.Fatalf("project: %s %d", s.Project, s.ProjectID)
	}
	if len(s.Envs) != 2 || s.Envs[0].Name != "Staging" {
		t.Fatalf("envs should be ordered by id: %+v", s.Envs)
	}
	if len(s.Flags) != 2 {
		t.Fatalf("archived flags must be dropped and pagination followed: %d flags", len(s.Flags))
	}
	ck, _ := s.Flag("checkout")
	if ck.Tags[0] != "growth" || ck.Owners[0] != "Asha" || ck.Description != "new checkout" {
		t.Errorf("metadata: %+v", ck)
	}
	prod := ck.States["prodkey"]
	if prod.Enabled || prod.ID != 21 || prod.SegmentOverrides != 1 {
		t.Errorf("segment override must not replace the env default: %+v", prod)
	}
	lim, _ := s.Flag("limit")
	if lim.States["stgkey"].Value != "100" || lim.States["prodkey"].Value != "200" || lim.Variants != 2 {
		t.Errorf("values: %+v", lim.States)
	}
	if !strings.Contains(c.Target(), "Shop") {
		t.Error("target should name the project")
	}
}

func TestApplyAndArchive(t *testing.T) {
	srv, patches := fakeFlagsmith(t)
	c := NewFlagsmith(srv.URL+"/api/v1/", "good", "7")
	s, err := c.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	on, v := true, "300"
	if err := c.Apply(context.Background(), s, Change{Flag: "limit", Env: "prod", Enabled: &on, Value: &v}); err != nil {
		t.Fatal(err)
	}
	if err := c.Archive(context.Background(), s, "checkout"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(*patches, "\n")
	if !strings.Contains(got, `/environments/prodkey/featurestates/22/ {"enabled":true,"feature_state_value":300}`) {
		t.Errorf("apply should PATCH the env default state with a typed value:\n%s", got)
	}
	if !strings.Contains(got, `/projects/7/features/1/ {"is_archived":true}`) {
		t.Errorf("archive patch missing:\n%s", got)
	}
	if err := c.Apply(context.Background(), s, Change{Flag: "nope", Env: "prod", Enabled: &on}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown flag should be ErrNotFound, got %v", err)
	}
}

func TestErrorsAreClassified(t *testing.T) {
	srv, _ := fakeFlagsmith(t)
	if _, err := NewFlagsmith(srv.URL, "bad", "").Load(context.Background()); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
	if _, err := NewFlagsmith(srv.URL, "good", "missing").Load(context.Background()); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "Shop") {
		t.Errorf("missing project should list valid ones, got %v", err)
	}
	if _, err := NewFlagsmith("http://127.0.0.1:1", "good", "").Load(context.Background()); !errors.Is(err, ErrNetwork) {
		t.Errorf("want ErrNetwork, got %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := NewFlagsmith(slow.URL, "good", "").Load(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("want deadline exceeded, got %v", err)
	}
}

func TestTypedValue(t *testing.T) {
	for in, want := range map[string]any{"42": 42, "true": true, "false": false, "4.2": "4.2", "007": "007", "x": "x", "": ""} {
		if got := typedValue(in); fmt.Sprint(got) != fmt.Sprint(want) || fmt.Sprintf("%T", got) != fmt.Sprintf("%T", want) {
			t.Errorf("typedValue(%q)=%#v want %#v", in, got, want)
		}
	}
}

// TestLive runs against a real Flagsmith when FLAGTOP_LIVE=1.
func TestLive(t *testing.T) {
	if os.Getenv("FLAGTOP_LIVE") != "1" {
		t.Skip("set FLAGTOP_LIVE=1 with FLAGSMITH_API_URL/FLAGSMITH_API_KEY to run")
	}
	c := NewFlagsmith(os.Getenv("FLAGSMITH_API_URL"), os.Getenv("FLAGSMITH_API_KEY"), os.Getenv("FLAGSMITH_PROJECT"))
	ctx := context.Background()
	s, err := c.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Flags) == 0 || len(s.Envs) == 0 {
		t.Fatal("live project is empty")
	}
	f := s.Flags[0]
	e := s.Envs[0]
	was := f.States[e.Key].Enabled
	flip := !was
	if err := c.Apply(ctx, s, Change{Flag: f.Name, Env: e.Name, Enabled: &flip}); err != nil {
		t.Fatal(err)
	}
	s2, _ := c.Load(ctx)
	f2, _ := s2.Flag(f.Name)
	if f2.States[e.Key].Enabled != flip {
		t.Fatal("live toggle not visible after reload")
	}
	if err := c.Apply(ctx, s2, Change{Flag: f.Name, Env: e.Name, Enabled: &was}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Experiments(ctx, s2); err != nil {
		t.Errorf("experiments: %v", err)
	}
}
