package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/agent"
	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/scan"
)

// editAgent stands in for Claude: when asked, it edits a file, then answers.
type editAgent struct {
	fakeAgent
	edit func()
}

func (e *editAgent) Ask(ctx context.Context, q, c, s string) <-chan agent.Event {
	e.edit()
	return e.fakeAgent.Ask(ctx, q, c, s)
}

func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestRemoveFlagFromCode(t *testing.T) {
	be := backend.NewDemo(0)
	snap, err := be.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	probe := New(Options{Backend: be, Now: func() time.Time { return fixedNow }, Initial: snap})
	flag := probe.staleRows[0].Flag
	keep := probe.keepPath(probe.staleRows[0])

	code := "if (flags.hasFeature(\"" + flag + "\")) {\n  newThing()\n} else {\n  oldThing()\n}\n"
	dir := gitRepo(t, map[string]string{"app.js": code})
	var names []string
	for _, f := range snap.Flags {
		names = append(names, f.Name)
	}
	res, err := scan.Scan(dir, names)
	if err != nil || res.Counts[flag] != 1 {
		t.Fatalf("scan: %v %v", err, res)
	}

	ea := &editAgent{fakeAgent: fakeAgent{events: []agent.Event{
		{Kind: "tool", Text: "Edit app.js"},
		{Kind: "text", Text: "Removed the flag check from app.js."},
		{Kind: "done", Session: "s1", Elapsed: time.Second},
	}}}
	ea.edit = func() { _ = os.WriteFile(filepath.Join(dir, "app.js"), []byte("newThing()\n"), 0o644) }

	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow }, Agent: ea, Scan: res, ScanRoot: dir})
	m = run(t, m, m.Init())
	m = send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40})
	m = keys(t, m, "3")
	idx := -1
	for i, r := range m.staleRows {
		if r.Flag == flag {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("%s not on the Stale screen", flag)
	}
	m.cursor[tabStale], m.selName[tabStale] = idx, flag

	// R prepares the instruction and shows it; nothing is sent yet
	m = keys(t, m, "R")
	if m.chat.suggest == "" || len(ea.asked) != 0 {
		t.Fatalf("R must only prepare the instruction: suggest=%q asked=%v", m.chat.suggest, ea.asked)
	}
	for _, want := range []string{flag, dir, "app.js:1"} {
		if !strings.Contains(m.chat.suggest, want) {
			t.Errorf("instruction should mention %q: %s", want, m.chat.suggest)
		}
	}
	if keep == "on" && !strings.Contains(m.chat.suggest, "keep the code that runs when the flag is on") {
		t.Errorf("fully rolled out flag must keep the on path: %s", m.chat.suggest)
	}
	frame := checkFrame(t, m, "suggest")
	plain := ansi.Strip(frame)
	if !strings.Contains(plain, "suggested · remove") || !strings.Contains(plain, "enter run") {
		t.Fatalf("suggested block not shown:\n%s", plain)
	}

	// esc cancels without sending
	m = keys(t, m, "esc")
	if m.chat.suggest != "" || len(ea.asked) != 0 {
		t.Fatal("esc must cancel the suggestion")
	}

	// e moves it into the (wrapping) ask box
	m = keys(t, m, "R", "e")
	if m.chat.suggest != "" || !strings.Contains(m.chat.input.Value(), flag) {
		t.Fatalf("e should move the text into the ask box: %q", m.chat.input.Value())
	}
	if h := strings.Count(m.chat.input.View(), "\n") + 1; h < 2 {
		t.Errorf("long text should wrap over several rows, got %d", h)
	}
	checkFrame(t, m, "editing")

	// enter sends the edited instruction
	m = keys(t, m, "enter")
	if len(ea.asked) != 1 || !strings.Contains(ea.asked[0], flag) {
		t.Fatalf("enter should send the instruction: %v", ea.asked)
	}
	// the diff step runs git; call it directly (the test runner drops slow commands)
	dm := m.gitDiff(flag)().(diffMsg)
	m = send(t, m, dm)
	plain = ansi.Strip(checkFrame(t, m, "diff"))
	if !strings.Contains(plain, "-  oldThing()") && !strings.Contains(plain, "+newThing()") {
		t.Fatalf("diff not shown:\n%s", plain)
	}
	if m.chat.archiveAsk != flag || !strings.Contains(plain, "Archive "+flag) {
		t.Fatalf("archive question missing:\n%s", plain)
	}
	if m.opt.Scan.Counts[flag] != 0 {
		t.Errorf("code should be rescanned after the edit: %d refs", m.opt.Scan.Counts[flag])
	}

	// y archives through Flagsmith (demo backend here)
	m = keys(t, m, "y")
	if _, ok := m.snap.Flag(flag); ok {
		t.Fatalf("%s should be archived", flag)
	}
}

func TestRemoveNeedsCodeFolder(t *testing.T) {
	fa := &fakeAgent{}
	m := chatModel(t, fa, 140, 40)
	m = keys(t, m, "3", "R")
	if m.chat.suggest != "" || !strings.Contains(m.toast, "--code") {
		t.Fatalf("without --code, R should explain: toast=%q", m.toast)
	}
}

func TestArchiveQuestionNo(t *testing.T) {
	fa := &fakeAgent{}
	m := chatModel(t, fa, 140, 40)
	m.chat.focus, m.chat.archiveAsk = true, "x_flag"
	m = keys(t, m, "n")
	if m.chat.archiveAsk != "" {
		t.Fatal("n should close the question")
	}
}
