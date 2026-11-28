package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrwhats-it/flagtop/internal/core"
)

func fakeServer(t *testing.T, projects ...string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/health/liveness/":
			w.WriteHeader(200)
		case r.URL.Path == "/api/v1/projects/":
			if r.Header.Get("Authorization") != "Api-Key good" {
				w.WriteHeader(401)
				return
			}
			var out []map[string]any
			for i, p := range projects {
				out = append(out, map[string]any{"id": i + 1, "name": p})
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setupApp(t *testing.T, input string) (*app, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("FLAGSMITH_API_KEY", "")
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	return &app{out: &out, in: strings.NewReader(input), timeout: 5 * time.Second, isTTY: func() bool { return true }}, &out
}

func TestSetupWizard(t *testing.T) {
	srv := fakeServer(t, "Shop", "Mobile")
	// url, bad key, good key, pick project 2
	a, out := setupApp(t, srv.URL+"\nwrong\ngood\n2\n")
	if a.hasCredentials() {
		t.Fatal("fresh install should have no credentials")
	}
	if err := runSetup(a); err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "rejected") || !strings.Contains(out.String(), "using Mobile") {
		t.Errorf("unexpected transcript:\n%s", out)
	}
	cfg := loadConfig()
	if cfg.APIURL != srv.URL || cfg.APIKey != "good" || cfg.Project != "Mobile" {
		t.Fatalf("config not saved: %+v", cfg)
	}
	if st, _ := os.Stat(ConfigPath()); st.Mode().Perm() != 0o600 {
		t.Errorf("config holds a key: want 0600, got %v", st.Mode().Perm())
	}
	if !a.hasCredentials() || a.project != "Mobile" {
		t.Fatal("app should continue with the new settings")
	}
}

func TestSetupUsesQuickstartEnv(t *testing.T) {
	srv := fakeServer(t, "Demo Project")
	a, out := setupApp(t, "\n") // accept the default "Y"
	env := "export FLAGSMITH_API_URL=" + srv.URL + "\nexport FLAGSMITH_API_KEY=good\nexport FLAGSMITH_PROJECT=\"Demo Project\"\n# web UI login: x\n"
	if err := os.WriteFile(".flagtop.env", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSetup(a); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg := loadConfig(); cfg.APIKey != "good" || cfg.Project != "Demo Project" {
		t.Fatalf("env file not used: %+v", cfg)
	}
}

func TestSetupUnreachable(t *testing.T) {
	a, out := setupApp(t, "http://127.0.0.1:1\n")
	err := runSetup(a)
	if err == nil || classify(err).Exit != ExitNetwork || !strings.Contains(out.String(), "docker compose up") {
		t.Fatalf("unreachable server should explain how to start it: %v\n%s", err, out)
	}
}

func TestCacheRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", filepath.Join(os.Getenv("HOME"), ".cache"))
	p := cachePath("http://x:8000/", "Shop")
	if p != cachePath("http://x:8000", "Shop") || p == cachePath("http://x:8000", "Other") {
		t.Fatal("cache key should depend on server and project only")
	}
	if readCache(p) != nil {
		t.Fatal("empty cache")
	}
	s := &core.Snapshot{Project: "Shop", Envs: []core.Env{{ID: 1, Key: "k", Name: "Prod"}}, FetchedAt: time.Now()}
	writeCache(p, s)
	if got := readCache(p); got == nil || got.Project != "Shop" {
		t.Fatal("cache round trip failed")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Error("cache should be private")
	}
}

func TestSetupFindsServerOnSavedPort(t *testing.T) {
	srv := fakeServer(t, "Shop")
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	a, out := setupApp(t, "\ngood\n") // accept the found URL, then the key
	t.Setenv("FLAGTOP_PORT", "")
	if err := os.WriteFile(".env", []byte("FLAGTOP_PORT="+port+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSetup(a); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "found a Flagsmith server on localhost:"+port) {
		t.Fatalf("setup should look on the port saved in .env:\n%s", out)
	}
	if cfg := loadConfig(); cfg.APIURL != "http://localhost:"+port {
		t.Fatalf("saved URL %q", cfg.APIURL)
	}
}
