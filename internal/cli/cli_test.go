package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrwhats-it/flagtop/internal/backend"
)

type result struct {
	out  string
	err  error
	code int
}

func runCLI(t *testing.T, be backend.Backend, tty bool, args ...string) result {
	t.Helper()
	var out bytes.Buffer
	a := &app{out: &out, in: strings.NewReader("n\n"), timeout: 5 * time.Second, be: be, isTTY: func() bool { return tty }}
	root := newRoot(a)
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	code := 0
	if err != nil {
		code = classify(err).Exit
	}
	return result{out.String(), err, code}
}

func TestReadCommandsEmitValidJSON(t *testing.T) {
	be := backend.NewDemo(0)
	for _, args := range [][]string{
		{"flags"}, {"flags", "--env", "prod"}, {"flags", "-q", "tag:ui"}, {"get", "dark_mode"}, {"envs"},
		{"diff", "staging", "production"}, {"stale"}, {"experiments"}, {"schema"}, {"config"},
	} {
		r := runCLI(t, be, false, append(args, "--json")...)
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
		lines := strings.Split(strings.TrimSpace(r.out), "\n")
		if len(lines) != 1 {
			t.Errorf("%v: JSON should be one line, got %d", args, len(lines))
		}
		if !json.Valid([]byte(lines[0])) {
			t.Errorf("%v: invalid JSON: %.200s", args, r.out)
		}
	}
}

func TestHumanOutputHasNoANSI(t *testing.T) {
	be := backend.NewDemo(0)
	for _, args := range [][]string{{"flags"}, {"diff", "dev", "prod"}, {"stale"}, {"experiments"}, {"envs"}} {
		r := runCLI(t, be, false, args...)
		if r.err != nil || strings.Contains(r.out, "\x1b[") {
			t.Errorf("%v: err=%v ansi=%v", args, r.err, strings.Contains(r.out, "\x1b["))
		}
	}
}

func TestFieldsProjection(t *testing.T) {
	r := runCLI(t, backend.NewDemo(0), false, "flags", "--json", "--fields", "flag")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(r.out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if len(row) != 1 || row["flag"] == nil {
			t.Fatalf("expected only flag field, got %v", row)
		}
	}
	r = runCLI(t, backend.NewDemo(0), false, "diff", "dev", "prod", "--json", "--fields", "flag")
	var d map[string]any
	_ = json.Unmarshal([]byte(r.out), &d)
	if d["differ"] == nil || d["rows"] == nil {
		t.Fatalf("diff summary must survive --fields: %v", d)
	}
}

func TestWriteSafety(t *testing.T) {
	be := backend.NewDemo(0)
	get := func() bool {
		s, _ := be.Load(context.Background())
		f, _ := s.Flag("dark_mode")
		e, _ := s.Env("Production")
		return f.States[e.Key].Enabled
	}
	before := get()
	to := "--on"
	if before {
		to = "--off"
	}

	// dry run: plan, exit 0, no change
	r := runCLI(t, be, false, "toggle", "dark_mode", "--env", "prod", to, "--dry-run", "--json")
	if r.err != nil || get() != before || !strings.Contains(r.out, `"confirm_with"`) {
		t.Fatalf("dry-run: err=%v out=%s", r.err, r.out)
	}
	// non-interactive without --yes: exit 5 with the plan, no change
	r = runCLI(t, be, false, "toggle", "dark_mode", "--env", "prod", to, "--json")
	if r.code != ExitNeedConfirm || get() != before {
		t.Fatalf("expected exit 5 and no change, got %d", r.code)
	}
	ce := classify(r.err)
	if ce.Data == nil || !strings.Contains(ce.Hint, "--yes") {
		t.Fatal("confirmation error must carry the plan and the confirm command")
	}
	// interactive, user answers n: no change
	r = runCLI(t, be, true, "toggle", "dark_mode", "--env", "prod", to)
	if r.err != nil || get() != before || !strings.Contains(r.out, "cancelled") {
		t.Fatalf("interactive cancel: %v %s", r.err, r.out)
	}
	// --yes applies
	r = runCLI(t, be, false, "toggle", "dark_mode", "--env", "prod", to, "--yes", "--json")
	if r.err != nil || get() == before || !strings.Contains(r.out, `"applied":true`) {
		t.Fatalf("--yes: %v %s", r.err, r.out)
	}
	// repeating is a no-op, not an error
	r = runCLI(t, be, false, "toggle", "dark_mode", "--env", "prod", to, "--yes", "--json")
	if r.err != nil || !strings.Contains(r.out, `"noop":true`) {
		t.Fatalf("idempotent toggle: %v %s", r.err, r.out)
	}
}

func TestSetPromoteArchive(t *testing.T) {
	be := backend.NewDemo(0)
	if r := runCLI(t, be, false, "set", "rate_limit_v2", "--env", "staging", "--value", "500", "--yes"); r.err != nil {
		t.Fatal(r.err)
	}
	r := runCLI(t, be, false, "get", "rate_limit_v2", "--json")
	if !strings.Contains(r.out, `"value":"500"`) {
		t.Fatalf("set did not apply: %s", r.out)
	}
	if r := runCLI(t, be, false, "promote", "rate_limit_v2", "--from", "staging", "--to", "production", "--yes"); r.err != nil {
		t.Fatal(r.err)
	}
	r = runCLI(t, be, false, "diff", "staging", "production", "--json")
	if strings.Contains(r.out, `"flag":"rate_limit_v2"`) {
		t.Fatal("promoted flag should no longer differ")
	}
	if r := runCLI(t, be, false, "archive", "rate_limit_v2", "--yes"); r.err != nil {
		t.Fatal(r.err)
	}
	if r := runCLI(t, be, false, "get", "rate_limit_v2"); r.code != ExitNotFound {
		t.Fatalf("archived flag should be gone, got exit %d", r.code)
	}
}

func TestErrorsAreHelpful(t *testing.T) {
	be := backend.NewDemo(0)
	r := runCLI(t, be, false, "get", "dark_mod")
	if r.code != ExitNotFound || !strings.Contains(classify(r.err).Hint, "dark_mode") {
		t.Fatalf("typo should suggest dark_mode: %v", classify(r.err))
	}
	r = runCLI(t, be, false, "toggle", "dark_mode", "--env", "moon")
	if r.code != ExitNotFound || !strings.Contains(classify(r.err).Hint, "Production") {
		t.Fatal("bad env should list valid envs")
	}
	r = runCLI(t, be, false, "toggle", "dark_mode")
	if r.code != ExitUsage {
		t.Fatalf("missing --env should be a usage error, got %d", r.code)
	}
	be.FailNext = backend.ErrNetwork
	r = runCLI(t, be, false, "flags")
	if r.code != ExitNetwork {
		t.Fatalf("network failure exit code = %d", r.code)
	}
	be.FailNext = backend.ErrAuth
	r = runCLI(t, be, false, "flags")
	if r.code != ExitAuth {
		t.Fatalf("auth failure exit code = %d", r.code)
	}
}

func TestNoTTYRootPrintsFlags(t *testing.T) {
	r := runCLI(t, backend.NewDemo(0), false)
	if r.err != nil || !strings.HasPrefix(r.out, "FLAG") {
		t.Fatalf("piped flagtop should print the flag table, got %.100s", r.out)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{"Production": "Production", "My Env": "'My Env'", "it's": `'it'\''s'`, "": "''"} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q)=%s want %s", in, got, want)
		}
	}
}

func TestSkillInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	be := backend.NewDemo(0)
	r := runCLI(t, be, false, "skill", "install", "--json")
	if r.err != nil || strings.Count(r.out, `"status":"installed"`) != 2 {
		t.Fatalf("install for both agents: %v %s", r.err, r.out)
	}
	claude := home + "/.claude/skills/flagtop/SKILL.md"
	codex := home + "/.agents/skills/flagtop/SKILL.md"
	for _, p := range []string{claude, codex} {
		b, err := os.ReadFile(p)
		if err != nil || !strings.HasPrefix(string(b), "---\nname: flagtop") {
			t.Fatalf("skill not written to %s: %v", p, err)
		}
	}
	if r := runCLI(t, be, false, "skill", "install"); strings.Count(r.out, "already up to date") != 2 {
		t.Fatalf("second install should be a no-op: %s", r.out)
	}
	_ = os.WriteFile(codex, []byte("my edits"), 0o644)
	if r := runCLI(t, be, false, "skill", "install"); r.err == nil {
		t.Fatal("must not overwrite user edits without --force")
	}
	if b, _ := os.ReadFile(codex); string(b) != "my edits" {
		t.Fatal("a refused install must not change anything")
	}
	if r := runCLI(t, be, false, "skill", "status", "--agent", "codex"); !strings.Contains(r.out, "outdated") || strings.Contains(r.out, "claude") {
		t.Fatalf("status --agent codex: %s", r.out)
	}
	if r := runCLI(t, be, false, "skill", "install", "--agent", "codex", "--force"); r.err != nil || !strings.Contains(r.out, "updated") {
		t.Fatalf("--force: %v %s", r.err, r.out)
	}
	if r := runCLI(t, be, false, "skill", "install", "--agent", "cursor"); r.code != ExitUsage {
		t.Fatal("unknown agent should be a usage error")
	}
	if r := runCLI(t, be, false, "skill", "print"); !strings.Contains(r.out, "confirm_with") {
		t.Fatal("print should output the skill")
	}
}
