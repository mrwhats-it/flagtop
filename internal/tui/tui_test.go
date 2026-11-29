package tui

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
	"github.com/mrwhats-it/flagtop/internal/scan"
)

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// sizes covers the hard minimum, the 60-column tmux split, 80×24, the wide
// breakpoint and very large terminals, plus sizes just under each limit.
var sizes = [][2]int{
	{20, 5}, {43, 9}, {44, 10}, {50, 12}, {60, 24}, {71, 24}, {72, 24}, {80, 24},
	{100, 30}, {109, 30}, {110, 30}, {120, 40}, {160, 50}, {220, 60}, {300, 80},
}

// run executes a Cmd and feeds resulting messages back, skipping slow ones
// (ticks, cursor blink) so tests stay fast and deterministic.
func run(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for _, msg := range collect(cmd, 0) {
		nm, next := m.Update(msg)
		m = nm.(Model)
		m = run(t, m, next)
	}
	return m
}

func collect(cmd tea.Cmd, depth int) []tea.Msg {
	if cmd == nil || depth > 8 {
		return nil
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		if b, ok := msg.(tea.BatchMsg); ok {
			var out []tea.Msg
			for _, c := range b {
				out = append(out, collect(c, depth+1)...)
			}
			return out
		}
		switch msg.(type) {
		case nil, tea.QuitMsg:
			return nil
		}
		return []tea.Msg{msg}
	case <-time.After(15 * time.Millisecond):
		return nil // a tick or blink: drop it
	}
}

func send(t *testing.T, m Model, msgs ...tea.Msg) Model {
	t.Helper()
	for _, msg := range msgs {
		nm, cmd := m.Update(msg)
		m = run(t, nm.(Model), cmd)
	}
	return m
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

func keys(t *testing.T, m Model, ks ...string) Model {
	t.Helper()
	for _, k := range ks {
		m = send(t, m, key(k))
	}
	return m
}

func newModel(t *testing.T, be backend.Backend, w, h int) Model {
	t.Helper()
	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow }, CallTimeout: 2 * time.Second})
	m = run(t, m, m.Init())
	return send(t, m, tea.WindowSizeMsg{Width: w, Height: h})
}

// checkFrame is the core robustness invariant: the frame fills the terminal
// exactly and never draws past its edge, at any size, in any state.
func checkFrame(t *testing.T, m Model, label string) string {
	t.Helper()
	out := m.render()
	lines := strings.Split(out, "\n")
	if len(lines) != m.h {
		t.Errorf("%s @%dx%d: frame has %d lines, want %d", label, m.w, m.h, len(lines), m.h)
	}
	for i, l := range lines {
		if w := lipgloss.Width(l); w > m.w {
			t.Errorf("%s @%dx%d: line %d is %d cells wide (> %d): %q", label, m.w, m.h, i, w, m.w, l)
			break
		}
	}
	return out
}

func TestFrameFitsEverySizeEveryTab(t *testing.T) {
	for _, sz := range sizes {
		be := backend.NewDemo(0)
		m := newModel(t, be, sz[0], sz[1])
		for tb := 0; tb < int(numTabs); tb++ {
			m = keys(t, m, fmt.Sprint(tb+1))
			checkFrame(t, m, tabNames[tb])
			m = keys(t, m, "G")
			checkFrame(t, m, tabNames[tb]+" bottom")
			if !m.wide() {
				m = keys(t, m, "enter")
				checkFrame(t, m, tabNames[tb]+" detail")
				m = keys(t, m, "esc")
			}
		}
		m = keys(t, m, "1", "?")
		checkFrame(t, m, "help")
		m = keys(t, m, "esc", "space")
		checkFrame(t, m, "confirm modal")
		m = keys(t, m, "n", "e")
		checkFrame(t, m, "edit modal")
		m = keys(t, m, "esc", "/", "d", "a", "r", "k")
		checkFrame(t, m, "filtering")
	}
}

func TestTooSmallIsHonest(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 30, 8)
	out := checkFrame(t, m, "tiny")
	if !strings.Contains(out, "too small") {
		t.Fatal("expected a 'terminal too small' message")
	}
	m = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	if strings.Contains(m.render(), "too small") {
		t.Fatal("should recover after resize")
	}
}

func TestResizeStorm(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 80, 24)
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 400; i++ {
		w, h := 1+r.Intn(320), 1+r.Intn(90)
		m = send(t, m, tea.WindowSizeMsg{Width: w, Height: h})
		if w >= minW && h >= minH {
			checkFrame(t, m, "resize")
		}
	}
}

// hostile builds data designed to break layouts.
func hostile(n int) *backend.Demo {
	d := backend.NewDemo(n)
	return d
}

type fixedBackend struct {
	snap    *core.Snapshot
	err     error
	exps    []core.Experiment
	applied []backend.Change
}

func (f *fixedBackend) Load(context.Context) (*core.Snapshot, error) {
	if f.err != nil {
		return nil, f.err
	}
	c := *f.snap
	return &c, nil
}
func (f *fixedBackend) Apply(_ context.Context, _ *core.Snapshot, c backend.Change) error {
	f.applied = append(f.applied, c)
	return nil
}
func (f *fixedBackend) Archive(context.Context, *core.Snapshot, string) error { return nil }
func (f *fixedBackend) Experiments(context.Context, *core.Snapshot) ([]core.Experiment, error) {
	return f.exps, nil
}
func (f *fixedBackend) Target() string { return "test" }

func edgeSnapshot() *core.Snapshot {
	envs := []core.Env{{ID: 1, Key: "a", Name: "Development"}, {ID: 2, Key: "b", Name: "一个非常长的环境名称 Production"}}
	old := fixedNow.AddDate(-1, 0, 0)
	names := []string{
		strings.Repeat("very_long_flag_name_", 12),
		"🚀_launch_rocket_🚀🚀",
		"新功能_切换",
		"émotion_combining",
		"tabs\tand\nnewlines\rin_name",
		"x",
	}
	var fs []core.Flag
	for i, n := range names {
		fs = append(fs, core.Flag{ID: i + 1, Name: n, Type: "STANDARD", Created: old,
			Description: strings.Repeat("A description with\nnewlines and 😀 emoji. ", 10),
			Tags:        []string{strings.Repeat("tag", 20), "🏷️"},
			States: map[string]core.State{
				"a": {ID: i*2 + 1, Enabled: i%2 == 0, Value: strings.Repeat(`{"k":"v\n"}`, 30), Updated: old},
				"b": {ID: i*2 + 2, Enabled: true, Value: "新", Updated: old, SegmentOverrides: 3},
			}})
	}
	return &core.Snapshot{Project: strings.Repeat("Project🚀", 20), Envs: envs, Flags: fs}
}

func TestHostileData(t *testing.T) {
	be := &fixedBackend{snap: edgeSnapshot(), exps: []core.Experiment{{ID: 1, Name: strings.Repeat("实验", 40), Flag: "x", Env: "Development", Status: "running",
		Variants: []core.VariantResult{{Name: "🅰️", Exposures: 10, Conversions: 1, WinProbability: 0.5}, {Name: strings.Repeat("b", 80), WinProbability: -1}}}}}
	for _, sz := range sizes {
		m := newModel(t, be, sz[0], sz[1])
		for tb := 1; tb <= 4; tb++ {
			m = keys(t, m, fmt.Sprint(tb))
			for i := 0; i < 7; i++ {
				checkFrame(t, m, fmt.Sprintf("hostile tab%d row%d", tb, i))
				m = keys(t, m, "j")
			}
			if !m.wide() {
				m = keys(t, m, "enter")
				checkFrame(t, m, "hostile detail")
				m = keys(t, m, "esc")
			}
		}
		m = keys(t, m, "1", "space")
		checkFrame(t, m, "hostile confirm")
		m = keys(t, m, "n")
	}
}

func TestEmptyAndTinyProjects(t *testing.T) {
	cases := map[string]*core.Snapshot{
		"no envs no flags": {Project: "Empty"},
		"one env":          {Project: "One", Envs: []core.Env{{ID: 1, Key: "a", Name: "Production"}}, Flags: []core.Flag{{ID: 1, Name: "f", States: map[string]core.State{"a": {ID: 1}}}}},
		"flags no states":  {Project: "NoStates", Envs: []core.Env{{ID: 1, Key: "a", Name: "Dev"}, {ID: 2, Key: "b", Name: "Prod"}}, Flags: []core.Flag{{ID: 1, Name: "f", States: map[string]core.State{}}}},
	}
	for name, s := range cases {
		be := &fixedBackend{snap: s}
		for _, sz := range [][2]int{{44, 10}, {80, 24}, {140, 40}} {
			m := newModel(t, be, sz[0], sz[1])
			for _, k := range []string{"space", "e", "esc", "2", "a", "b", "s", "p", "3", "x", "4", "1", "j", "k", "h", "l", "G", "g", "enter", "esc"} {
				m = keys(t, m, k)
				if m.modal == modalConfirm {
					m = keys(t, m, "n")
				}
				checkFrame(t, m, name+" key "+k)
			}
		}
	}
}

func TestLargeProjectIsFast(t *testing.T) {
	m := newModel(t, backend.NewDemo(5000), 200, 60)
	start := time.Now()
	for i := 0; i < 100; i++ {
		m = keys(t, m, "j")
		_ = m.render()
	}
	per := time.Since(start) / 100
	if per > 30*time.Millisecond && !raceEnabled { // -race slows everything 5-10x
		t.Errorf("keypress+render with 5000 flags took %v, want < 30ms", per)
	}
	t.Logf("5000 flags: %v per keypress+render", per)
	start = time.Now()
	m = keys(t, m, "/", "c", "h", "e", "c", "k")
	t.Logf("5000 flags: filter typing %v per key", time.Since(start)/6)
	checkFrame(t, m, "large filter")
}

func TestToggleFlowAndCancel(t *testing.T) {
	be := backend.NewDemo(0)
	m := newModel(t, be, 120, 40)
	f := m.flagRows[0]
	prod := m.snap.Envs[2]
	m = keys(t, m, "l", "l") // move to Production column
	was := f.States[prod.Key].Enabled

	m = keys(t, m, "space")
	if m.modal != modalConfirm || !m.pend.prod {
		t.Fatal("space should open a production confirm dialog")
	}
	if !strings.Contains(m.render(), "production for real users") {
		t.Error("production warning not shown")
	}
	m = keys(t, m, "n")
	s, _ := be.Load(context.Background())
	if got, _ := s.Flag(f.Name); got.States[prod.Key].Enabled != was {
		t.Fatal("cancel must not change anything")
	}

	m = keys(t, m, "space", "y")
	s, _ = be.Load(context.Background())
	if got, _ := s.Flag(f.Name); got.States[prod.Key].Enabled == was {
		t.Fatal("confirm should toggle the flag")
	}
	if !strings.Contains(m.toast, "✓") {
		t.Errorf("expected success toast, got %q", m.toast)
	}
	if m.selName[tabFlags] != f.Name {
		t.Error("selection should stay on the toggled flag after reload")
	}
}

func TestEditValueFlow(t *testing.T) {
	be := backend.NewDemo(0)
	m := newModel(t, be, 120, 40)
	name := m.flagRows[3].Name
	m = keys(t, m, "j", "j", "j", "e")
	if m.modal != modalEdit {
		t.Fatal("e should open the editor")
	}
	m.edit.SetValue("")
	for _, r := range "42" {
		m = send(t, m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m = keys(t, m, "enter")
	if m.modal != modalConfirm || !strings.Contains(strings.Join(m.pend.lines, " "), `"42"`) {
		t.Fatalf("expected preview with new value, got %+v", m.pend)
	}
	m = keys(t, m, "y")
	s, _ := be.Load(context.Background())
	f, _ := s.Flag(name)
	if f.States[s.Envs[0].Key].Value != "42" {
		t.Fatal("value not applied")
	}
}

func TestFilterCapturesKeys(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 100, 30)
	m = keys(t, m, "/", "q", "u", "i", "z")
	if m.quitting {
		t.Fatal("typing q in the filter must not quit")
	}
	if m.filter.Value() != "quiz" || len(m.flagRows) != 1 {
		t.Fatalf("filter %q gave %d rows", m.filter.Value(), len(m.flagRows))
	}
	m = keys(t, m, "enter", "esc")
	if m.filter.Value() != "" || len(m.flagRows) != len(m.snap.Flags) {
		t.Fatal("esc should clear the filter")
	}
	m = keys(t, m, "/", "z", "z", "z", "z", "enter")
	if !strings.Contains(m.render(), "No flags match") {
		t.Error("empty filter result should explain itself")
	}
}

func TestDiffPromote(t *testing.T) {
	be := backend.NewDemo(0)
	m := newModel(t, be, 140, 40)
	m = keys(t, m, "2")
	if m.snap.Envs[m.envA].Name != "Development" || m.snap.Envs[m.envB].Name != "Staging" {
		t.Fatal("default diff should be Development → Staging")
	}
	m = keys(t, m, "b") // Staging -> Production
	m = keys(t, m, "a") // Development -> Staging
	if m.snap.Envs[m.envA].Name != "Staging" || m.snap.Envs[m.envB].Name != "Production" {
		t.Fatalf("got %s → %s", m.snap.Envs[m.envA].Name, m.snap.Envs[m.envB].Name)
	}
	before := len(m.diffRows)
	if before == 0 {
		t.Skip("demo data has no diff")
	}
	m = keys(t, m, "p", "y")
	if len(m.diffRows) != before-1 {
		t.Fatalf("promote should remove one diff row: %d → %d", before, len(m.diffRows))
	}
}

func TestStaleArchive(t *testing.T) {
	be := backend.NewDemo(0)
	m := newModel(t, be, 140, 40)
	m = keys(t, m, "3")
	n := len(m.staleRows)
	if n == 0 {
		t.Skip("no stale rows in demo")
	}
	total := len(m.snap.Flags)
	m = keys(t, m, "x", "y")
	if len(m.snap.Flags) != total-1 {
		t.Fatalf("archive should remove one flag: %d → %d", total, len(m.snap.Flags))
	}
}

func TestErrorStates(t *testing.T) {
	be := backend.NewDemo(0)
	be.FailNext = fmt.Errorf("%w: dial tcp: connection refused", backend.ErrNetwork)
	m := newModel(t, be, 100, 30)
	out := checkFrame(t, m, "load error")
	if !strings.Contains(out, "Could not load flags") || !strings.Contains(out, "retry") {
		t.Fatal("first-load failure must explain and offer retry")
	}
	m = keys(t, m, "r")
	if m.snap == nil || m.err != nil {
		t.Fatal("r should recover")
	}
	// failure after data: keep showing data, mark offline
	be.FailNext = backend.ErrNetwork
	m = keys(t, m, "r")
	out = checkFrame(t, m, "offline")
	if m.snap == nil || !strings.Contains(out, "offline") {
		t.Fatal("refresh failure must keep the old data and say offline")
	}
	// write failure shows a red toast, nothing crashes
	be.FailNext = errors.New("HTTP 500")
	m = keys(t, m, "space", "y")
	if !m.toastBad || !strings.Contains(m.toast, "failed") {
		t.Fatalf("expected failure toast, got %q", m.toast)
	}
}

func TestSelectionStableAcrossReload(t *testing.T) {
	be := backend.NewDemo(0)
	m := newModel(t, be, 120, 40)
	m = keys(t, m, "j", "j", "j", "j", "j")
	name := m.selName[tabFlags]
	// archive a flag above the cursor, then reload
	_ = be.Archive(context.Background(), nil, m.flagRows[0].Name)
	m = keys(t, m, "r")
	if m.rowName(tabFlags, m.cursor[tabFlags]) != name {
		t.Fatalf("cursor moved off %q after reload", name)
	}
}

func TestExperimentsView(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 140, 40)
	m = keys(t, m, "4")
	out := checkFrame(t, m, "experiments")
	if !strings.Contains(out, "PayPal button") || !strings.Contains(out, "96% to win") {
		t.Error("experiments table missing data")
	}
	m = keys(t, m, "j")
	if !strings.Contains(m.render(), "is the winner") {
		t.Error("detail should call the winner")
	}
	m = keys(t, m, "k")
	if !strings.Contains(m.render(), "No clear winner") {
		t.Error("94% must not be called a winner")
	}
}

func TestCodeRefsInDetail(t *testing.T) {
	be := backend.NewDemo(0)
	s, _ := be.Load(context.Background())
	sc := &scan.Result{Counts: map[string]int{s.Flags[0].Name: 1}, Refs: []scan.Ref{{Flag: s.Flags[0].Name, File: "app/checkout.ts", Line: 12}}}
	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow }, Scan: sc, ScanRoot: "./app"})
	m = run(t, m, m.Init())
	m = send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40})
	if !strings.Contains(m.render(), "app/checkout.ts:12") {
		t.Error("code reference not shown")
	}
}

// TestKeyFuzz mashes random keys at random sizes. It must never panic and
// the frame must always fit.
func TestKeyFuzz(t *testing.T) {
	ks := []string{"j", "k", "h", "l", "g", "G", "1", "2", "3", "4", "5", "u", "tab", "space", "e", "x", "p", "a", "b", "s",
		"/", "esc", "enter", "y", "n", "?", "r", "q", "z", "down", "up", "[", "]", "t", "0", "@"}
	iters := 6000
	if testing.Short() {
		iters = 800
	}
	r := rand.New(rand.NewSource(7))
	be := backend.NewDemo(60)
	m := newModel(t, be, 100, 30)
	for i := 0; i < iters; i++ {
		if r.Intn(40) == 0 {
			m = send(t, m, tea.WindowSizeMsg{Width: minW + r.Intn(200), Height: minH + r.Intn(60)})
		}
		k := ks[r.Intn(len(ks))]
		if k == "q" && !m.filtering && m.modal == modalNone && !m.help && !m.detail {
			continue // quitting ends the session; skip
		}
		if m.menu && (k == "q" || ((k == "enter" || k == "space") && m.menuSel == menuQuit)) {
			continue // the menu's QUIT ends the session; skip
		}
		if k == "y" && r.Intn(3) != 0 {
			k = "n" // keep most writes cancelled so data stays interesting
		}
		m = keys(t, m, k)
		if m.quitting {
			t.Fatalf("unexpected quit at step %d", i)
		}
		if i%25 == 0 {
			checkFrame(t, m, fmt.Sprintf("fuzz step %d key %q", i, k))
		}
	}
}

func TestQuitKeys(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 80, 24)
	_, cmd := m.Update(key("ctrl+c"))
	if cmd == nil {
		t.Fatal("ctrl+c must quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c must return tea.Quit")
	}
	m2 := keys(t, m, "?")
	nm, _ := m2.Update(key("q"))
	if nm.(Model).quitting || nm.(Model).help {
		t.Fatal("q in help closes help, does not quit")
	}
}

func TestEscMenu(t *testing.T) {
	for _, sz := range sizes {
		m := newModel(t, backend.NewDemo(0), sz[0], sz[1])
		m = keys(t, m, "esc")
		if !m.menu || m.menuSel != menuQuit {
			t.Fatalf("esc with nothing open should show the menu on QUIT")
		}
		checkFrame(t, m, "menu")
		m = keys(t, m, "up")
		checkFrame(t, m, "menu help")
	}
	m := newModel(t, backend.NewDemo(0), 120, 40)
	m = keys(t, m, "esc")
	out := m.render()
	if !strings.Contains(out, "████") || !strings.Contains(out, "┌─┐") {
		t.Error("big logo and menu letters expected at 120x40")
	}
	if !strings.Contains(out, "NAME") {
		t.Error("the dashboard should stay visible around the menu")
	}
	m = keys(t, m, "esc")
	if m.menu || m.quitting {
		t.Fatal("esc in the menu goes back")
	}
	m = keys(t, m, "esc", "up", "enter")
	if !m.help || m.menu {
		t.Fatal("HELP opens help")
	}
	m = keys(t, m, "esc", "esc", "k", "k", "enter")
	if m.menu || m.quitting {
		t.Fatal("RESUME closes the menu")
	}
	m = keys(t, m, "/", "x", "enter", "esc")
	if m.menu {
		t.Fatal("first esc clears the filter, not the menu")
	}
	_, cmd := keys(t, m, "esc").Update(key("enter"))
	if cmd == nil {
		t.Fatal("enter on QUIT must quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("enter on QUIT must return tea.Quit")
	}
}

type multiProject struct {
	*backend.Demo
	used backend.Project
}

func (m *multiProject) Projects(context.Context) ([]backend.Project, error) {
	return []backend.Project{{ID: 1, Name: "Demo Project"}, {ID: 2, Name: "Mobile App"}, {ID: 3, Name: strings.Repeat("Long name ", 12)}}, nil
}
func (m *multiProject) UseProject(p backend.Project) { m.used = p }
func (m *multiProject) ProjectName() string          { return m.used.Name }

func TestProjectPicker(t *testing.T) {
	be := &multiProject{Demo: backend.NewDemo(0)}
	saved := ""
	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow },
		OnProject: func(p backend.Project) string { saved = p.Name; return "remembered for next start" }})
	m = run(t, m, m.Init())
	m = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m = keys(t, m, "P")
	if m.modal != modalPicker || len(m.projects) != 3 || m.pickSel != 0 {
		t.Fatalf("P should open the picker on the current project: %+v", m.projects)
	}
	for _, sz := range sizes {
		mm := send(t, m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkFrame(t, mm, "picker")
	}
	m = keys(t, m, "j", "enter")
	if be.used.Name != "Mobile App" || saved != "Mobile App" || !strings.Contains(m.toast, "remembered") {
		t.Fatalf("enter should switch and remember: used=%v saved=%q toast=%q", be.used, saved, m.toast)
	}
	m = keys(t, m, "P", "esc")
	if m.modal != modalNone {
		t.Fatal("esc closes the picker")
	}
}

func TestCachedStart(t *testing.T) {
	be := backend.NewDemo(0)
	cached, _ := be.Load(context.Background())
	cached.FetchedAt = fixedNow.Add(-5 * time.Minute)
	loaded := 0
	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow }, Initial: cached,
		OnLoad: func(*core.Snapshot) { loaded++ }})
	m = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	out := m.render()
	if !strings.Contains(out, "showing saved data from 5m ago") || len(m.flagRows) == 0 {
		t.Fatal("cached data should show instantly, marked as saved")
	}
	m = run(t, m, m.Init())
	if m.cached || loaded != 1 || strings.Contains(m.render(), "saved data") {
		t.Fatal("fresh data replaces the cache and is saved")
	}
}

func TestShiftLetterKeys(t *testing.T) {
	for _, k := range []tea.KeyPressMsg{{Code: 'P', Text: "P"}, {Code: 'p', Mod: tea.ModShift}} {
		if got := keyName(k); got != "P" {
			t.Errorf("keyName(%v) = %q, want P", k, got)
		}
	}
	m := newModel(t, backend.NewDemo(0), 100, 30)
	m = send(t, m, tea.KeyPressMsg{Code: 'g', Mod: tea.ModShift}) // "shift+g" = G: bottom
	if m.cursor[tabFlags] != len(m.flagRows)-1 {
		t.Fatal("shift+g should work like G")
	}
	m = send(t, m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModShift})
	if m.modal != modalPicker {
		t.Fatal("shift+p should open the project picker")
	}
}

func TestPickAtStart(t *testing.T) {
	be := &multiProject{Demo: backend.NewDemo(0)}
	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow }, PickAtStart: true})
	m = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	if m.modal != modalPicker {
		t.Fatal("--pick should open the project list before anything else")
	}
	m = run(t, m, m.Init())
	if len(m.projects) != 3 || !strings.Contains(m.render(), "Switch project") {
		t.Fatal("projects should load into the open list")
	}
	m = keys(t, m, "j", "enter")
	if be.used.Name != "Mobile App" {
		t.Fatalf("enter opens the chosen project, got %+v", be.used)
	}
	// without a switcher (no project support) the flag is ignored
	m2 := New(Options{Backend: &fixedBackend{snap: edgeSnapshot()}, PickAtStart: true})
	if m2.modal != modalNone {
		t.Fatal("no picker when the backend can't list projects")
	}
}

func TestChangesTabAndUndo(t *testing.T) {
	be := backend.NewDemo(0)
	var saved []core.Change
	clock := fixedNow
	m := New(Options{Backend: be, Now: func() time.Time { return clock },
		HistoryFor: func(string) []core.Change {
			return []core.Change{{Time: fixedNow.Add(-time.Hour), Flag: "old_one", Env: "Staging", Kind: core.ChangeEnabled, From: "off", To: "on"}}
		},
		OnChanges: func(_ string, ch []core.Change) { saved = append(saved, ch...) }})
	m = run(t, m, m.Init())
	m = send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40})
	if len(m.history) != 1 {
		t.Fatalf("saved history should load on the first data: %d", len(m.history))
	}
	// a change made somewhere else (here: straight in the backend)
	on := true
	name := m.flagRows[0].Name
	was := m.flagRows[0].States["prd-key"].Enabled
	to := !was
	_ = be.Apply(context.Background(), nil, backend.Change{Flag: name, Env: "Production", Enabled: &to})
	_ = on
	m = keys(t, m, "r")
	if len(m.history) != 2 || m.history[0].Flag != name || len(saved) != 1 {
		t.Fatalf("refresh should record the change: %+v saved=%d", m.history, len(saved))
	}
	if !m.flashing(name, "prd-key") {
		t.Fatal("the changed cell should light up")
	}
	m = keys(t, m, "5")
	out := ansi.Strip(checkFrame(t, m, "changes tab"))
	if !strings.Contains(out, name) || !strings.Contains(out, "5 Changes 2") {
		t.Fatal("changes tab should list the change and count it")
	}
	m = keys(t, m, "u")
	if m.modal != modalConfirm || !m.pend.prod {
		t.Fatal("u should preview the undo with a production warning")
	}
	m = keys(t, m, "y")
	s, _ := be.Load(context.Background())
	f, _ := s.Flag(name)
	if f.States["prd-key"].Enabled != was {
		t.Fatal("undo should restore the old state")
	}
	if m.history[0].From != onOff(to) {
		t.Fatal("the undo itself is recorded as a new change")
	}
	m = keys(t, m, "j", "u") // the original change, already reverted by the undo
	if m.modal == modalConfirm || !strings.Contains(m.toast, "nothing to undo") {
		t.Fatalf("undoing an undone change should say so, toast=%q", m.toast)
	}
	clock = clock.Add(3 * time.Second)
	m = send(t, m, flashClearMsg{})
	if m.flashing(name, "prd-key") {
		t.Fatal("flash should end")
	}
}

func TestSplashWhileLoading(t *testing.T) {
	be := backend.NewDemo(0)
	m := New(Options{Backend: be, Now: func() time.Time { return fixedNow }})
	m = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	out := m.render()
	if !strings.Contains(out, "████") || !strings.Contains(out, "connecting to") {
		t.Fatal("first load should show the logo")
	}
	small := send(t, m, tea.WindowSizeMsg{Width: 44, Height: 10})
	checkFrame(t, small, "splash small")
}
