package agent

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseAll(t *testing.T, p parser, lines []string) ([]Event, *state) {
	t.Helper()
	st := &state{}
	var evs []Event
	for _, l := range lines {
		evs = append(evs, p([]byte(l), st)...)
	}
	return evs, st
}

func text(evs []Event, kind string) string {
	var b strings.Builder
	for _, e := range evs {
		if e.Kind == kind {
			b.WriteString(e.Text + "|")
		}
	}
	return b.String()
}

// A real Claude Code stream (recorded on the build machine).
func TestParseClaudeRecorded(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "claude_stream.jsonl"))
	if err != nil {
		t.Skip("no recording")
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	evs, st := parseAll(t, parseClaude, lines)
	if !strings.Contains(text(evs, "tool"), "flagtop diff staging production") {
		t.Errorf("tool calls: %q", text(evs, "tool"))
	}
	got := strings.ReplaceAll(text(evs, "text"), "|", "")
	if !strings.Contains(got, "13 of 30 flags differ") {
		t.Errorf("answer text: %q", got)
	}
	if st.session == "" || st.cost <= 0 || st.isErr {
		t.Errorf("state: %+v", st)
	}
}

// Codex: NOT TESTED against a real Codex. These lines follow the documented
// `codex exec --json` event shapes.
func TestParseCodex(t *testing.T) {
	evs, st := parseAll(t, parseCodex, []string{
		`{"type":"thread.started","thread_id":"th_123"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.started","item":{"id":"i1","type":"command_execution","command":"flagtop stale --json","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"flagtop stale --json","exit_code":0}}`,
		`{"type":"item.completed","item":{"id":"i2","type":"reasoning","text":"thinking"}}`,
		`{"type":"item.completed","item":{"id":"i3","type":"agent_message","text":"feature_tour is safe to remove."}}`,
		`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}`,
		`not json`,
	})
	if st.session != "th_123" {
		t.Errorf("thread id: %q", st.session)
	}
	if got := text(evs, "tool"); got != "flagtop stale --json|" {
		t.Errorf("command should appear once: %q", got)
	}
	if got := text(evs, "text"); !strings.Contains(got, "feature_tour is safe to remove.") || strings.Contains(got, "thinking") {
		t.Errorf("only agent messages are answer text: %q", got)
	}
	_, st = parseAll(t, parseCodex, []string{`{"type":"turn.failed","error":{"message":"not logged in"}}`})
	if !st.isErr || st.final != "not logged in" {
		t.Errorf("failure: %+v", st)
	}
}

func TestCodexArgs(t *testing.T) {
	first := strings.Join(codexArgs("q?", "ctx", "", false), " ")
	if !strings.HasPrefix(first, "exec --json") || !strings.Contains(first, "danger-full-access") || !strings.HasSuffix(first, "ctx\n\nQuestion: q?") {
		t.Errorf("first ask: %s", first)
	}
	if ro := strings.Join(codexArgs("q?", "", "", true), " "); !strings.Contains(ro, "--sandbox read-only") {
		t.Errorf("read-only: %s", ro)
	}
	next := codexArgs("again", "", "th_123", false)
	if next[0] != "exec" || next[1] != "resume" || next[2] != "th_123" || next[len(next)-1] != "again" {
		t.Errorf("follow-up must be `codex exec resume <id> … prompt`: %v", next)
	}
}

// run() with a fake assistant binary: streams, errors and cancellation.
func TestRunWithFakeBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = fail ]; then echo 'boom: not logged in' >&2; exit 3; fi\n" +
		"if [ \"$1\" = slow ]; then sleep 5; fi\n" +
		"echo '{\"type\":\"thread.started\",\"thread_id\":\"t9\"}'\n" +
		"echo '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"hello\"}}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	collect := func(ch <-chan Event) []Event {
		var out []Event
		for e := range ch {
			out = append(out, e)
		}
		return out
	}
	evs := collect(run(context.Background(), bin, []string{"ok"}, parseCodex))
	if len(evs) != 2 || evs[0].Text != "hello\n" || evs[1].Kind != "done" || evs[1].Session != "t9" {
		t.Fatalf("ok run: %+v", evs)
	}
	evs = collect(run(context.Background(), bin, []string{"fail"}, parseCodex))
	if len(evs) != 1 || evs[0].Kind != "error" || !strings.Contains(evs[0].Text, "not logged in") {
		t.Fatalf("failing binary should surface stderr: %+v", evs)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := run(ctx, bin, []string{"slow"}, parseCodex)
	cancel()
	evs = collect(ch)
	if len(evs) != 1 || evs[0].Text != "stopped" {
		t.Fatalf("cancel should stop the run: %+v", evs)
	}
}

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"codex"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FLAGTOP_AGENT", "")
	if r := Detect(""); r == nil || r.Name() != "codex" {
		t.Fatalf("should fall back to codex when claude is missing: %v", r)
	}
	if Detect("claude") != nil || Detect("off") != nil {
		t.Fatal("explicit choice must not fall back")
	}
}
