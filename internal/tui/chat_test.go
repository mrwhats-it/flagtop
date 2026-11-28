package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/agent"
	"github.com/mrwhats-it/flagtop/internal/backend"
)

// fakeAgent replays a scripted answer instead of running Claude Code.
type fakeAgent struct {
	model    string
	events   []agent.Event
	asked    []string
	contexts []string
	sessions []string
	hang     bool
}

func (f *fakeAgent) Name() string      { return "claude" }
func (f *fakeAgent) SetModel(n string) { f.model = n }
func (f *fakeAgent) Model() string     { return f.model }
func (f *fakeAgent) Ask(ctx context.Context, q, c, s string) <-chan agent.Event {
	f.asked, f.contexts, f.sessions = append(f.asked, q), append(f.contexts, c), append(f.sessions, s)
	ch := make(chan agent.Event, len(f.events)+1)
	go func() {
		defer close(ch)
		if f.hang {
			<-ctx.Done()
			ch <- agent.Event{Kind: "error", Text: "stopped"}
			return
		}
		for _, e := range f.events {
			ch <- e
		}
	}()
	return ch
}

func longAnswer() []agent.Event {
	evs := []agent.Event{{Kind: "tool", Text: "flagtop stale --json --fields flag,score,reasons"}}
	for _, w := range strings.Fields(strings.Repeat("feature_tour is off in every environment and nobody changed it for 83 days, so the code behind it never runs. ", 6)) {
		evs = append(evs, agent.Event{Kind: "text", Text: w + " "})
	}
	return append(evs, agent.Event{Kind: "done", Session: "sess-1", Cost: 0.21, Elapsed: 8 * time.Second})
}

func chatModel(t *testing.T, fa *fakeAgent, w, h int) Model {
	t.Helper()
	m := New(Options{Backend: backend.NewDemo(0), Now: func() time.Time { return fixedNow }, Agent: fa})
	m = run(t, m, m.Init())
	return send(t, m, tea.WindowSizeMsg{Width: w, Height: h})
}

// typeText types without running the cursor-blink timers each key returns.
func typeText(t *testing.T, m Model, s string) Model {
	for _, r := range s {
		nm, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = nm.(Model)
	}
	return m
}

func TestAskFlow(t *testing.T) {
	fa := &fakeAgent{events: longAnswer()}
	m := chatModel(t, fa, 140, 40)
	m = keys(t, m, "3", "c")
	if !m.chat.focus {
		t.Fatal("c should focus the ask box")
	}
	m = typeText(t, m, "is it safe to remove this flag?")
	if m.quitting || m.tab != tabStale {
		t.Fatal("typing in the ask box must not trigger shortcuts (q, 1-4, …)")
	}
	m = keys(t, m, "enter")
	if len(fa.asked) != 1 || fa.asked[0] != "is it safe to remove this flag?" {
		t.Fatalf("question not piped as typed: %v", fa.asked)
	}
	if !strings.Contains(fa.contexts[0], "Selected flag: "+m.staleRows[0].Flag) || !strings.Contains(fa.contexts[0], "Screen: Stale") {
		t.Errorf("context should say what is on screen: %s", fa.contexts[0])
	}
	out := ansi.Strip(checkFrame(t, m, "after answer"))
	for _, want := range []string{"ask claude", "› is it safe to remove this flag?", "$ flagtop stale", "claude · 8.0s · $0.21"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel missing %q", want)
		}
	}
	if !strings.Contains(out, "Why it looks stale") {
		t.Error("the existing detail must stay above the panel")
	}
	// follow-up continues the same conversation
	m = typeText(t, m, "and dark_mode?")
	m = keys(t, m, "enter")
	if fa.sessions[1] != "sess-1" {
		t.Fatalf("follow-up should resume the session, got %q", fa.sessions[1])
	}
	m = keys(t, m, "esc")
	if m.chat.focus {
		t.Fatal("esc should leave the ask box")
	}
	m = keys(t, m, "1")
	if m.tab != tabFlags {
		t.Fatal("shortcuts work again after leaving the box")
	}
}

func TestAskPanelFadesOverflow(t *testing.T) {
	fa := &fakeAgent{events: longAnswer()}
	m := chatModel(t, fa, 140, 30)
	m = keys(t, m, "c")
	m = typeText(t, m, "explain")
	m = keys(t, m, "enter")
	pane := m.chatView(50, 10)
	if !strings.Contains(pane, "38;2;38;41;45") { // darkest fade color on dark backgrounds
		t.Errorf("overflowing transcript should fade at the top:\n%q", pane)
	}
	short := chatModel(t, &fakeAgent{events: []agent.Event{{Kind: "text", Text: "ok"}, {Kind: "done"}}}, 140, 40)
	short = keys(t, short, "c")
	short = typeText(t, short, "hi")
	short = keys(t, short, "enter")
	if strings.Contains(short.chatView(50, 20), "38;2;38;41;45") {
		t.Error("no fade when everything fits")
	}
}

func TestAskStopAndErrors(t *testing.T) {
	fa := &fakeAgent{hang: true}
	m := chatModel(t, fa, 140, 40)
	m = keys(t, m, "c")
	m = typeText(t, m, "slow question")
	nm, _ := m.Update(key("enter")) // don't wait: the fake hangs until cancelled
	m = nm.(Model)
	if !m.chat.busy {
		t.Fatal("should be busy while answering")
	}
	m = keys(t, m, "esc")
	deadline := time.Now().Add(2 * time.Second)
	for m.chat.busy && time.Now().Before(deadline) {
		m = run(t, m, waitAgent(m.chat.events, m.chat.seq))
	}
	if m.chat.busy || !strings.Contains(ansi.Strip(m.render()), "✕ stopped") {
		t.Fatal("esc should stop the answer and say so")
	}
	if !m.chat.focus {
		t.Fatal("stopping keeps the box focused")
	}
	m = keys(t, m, "ctrl+l")
	if len(m.chat.lines) != 0 || m.chat.session != "" {
		t.Fatal("ctrl+l clears the chat")
	}
}

func TestAskPanelFitsEverySize(t *testing.T) {
	for _, sz := range sizes {
		fa := &fakeAgent{events: append(longAnswer()[:3], agent.Event{Kind: "text", Text: "新功能 🚀 " + strings.Repeat("x", 300) + "\n\nsecond paragraph"}, agent.Event{Kind: "error", Text: strings.Repeat("e", 400)})}
		m := chatModel(t, fa, sz[0], sz[1])
		m = keys(t, m, "c")
		checkFrame(t, m, "ask focused")
		m = typeText(t, m, strings.Repeat("long question ", 20))
		m = keys(t, m, "enter")
		checkFrame(t, m, "ask answered")
		m = keys(t, m, "esc")
		for tb := 1; tb <= 4; tb++ {
			m = keys(t, m, string(rune('0'+tb)))
			checkFrame(t, m, "ask tab")
		}
	}
}

func TestNoAgentHidesPanel(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 140, 40)
	m = keys(t, m, "c")
	if m.chat.focus || strings.Contains(m.render(), "ask claude") {
		t.Fatal("without an assistant there is no ask panel")
	}
}

func TestAskPanelScroll(t *testing.T) {
	fa := &fakeAgent{events: longAnswer()}
	m := chatModel(t, fa, 140, 30)
	m = keys(t, m, "c")
	m = typeText(t, m, "explain")
	m = keys(t, m, "enter")
	bottom := ansi.Strip(m.render())
	if !strings.Contains(bottom, "claude · 8.0s") {
		t.Fatal("follows the newest text by default")
	}
	nm, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	m = nm.(Model)
	if m.chat.scroll == 0 {
		t.Fatal("PgUp should scroll up")
	}
	up := ansi.Strip(checkFrame(t, m, "scrolled"))
	if strings.Contains(up, "claude · 8.0s") || !strings.Contains(up, "more (PgDn)") {
		t.Error("scrolled view should hide the newest line and say how to get back")
	}
	for i := 0; i < 50; i++ { // can't scroll past the start
		nm, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
		m = nm.(Model)
	}
	if !strings.Contains(ansi.Strip(m.render()), "› explain") {
		t.Error("scrolling to the top shows the question")
	}
	checkFrame(t, m, "top")
	for i := 0; i < 50; i++ {
		nm, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
		m = nm.(Model)
	}
	if m.chat.scroll != 0 {
		t.Fatal("PgDn returns to the newest text")
	}
	// mouse wheel over the pane scrolls the chat; over the list moves the cursor
	nm, _ = m.Update(tea.MouseWheelMsg{X: 130, Y: 20, Button: tea.MouseWheelUp})
	m = nm.(Model)
	if m.chat.scroll != 3 {
		t.Fatalf("wheel over pane: scroll=%d", m.chat.scroll)
	}
	before := m.cursor[m.tab]
	nm, _ = m.Update(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelDown})
	m = nm.(Model)
	if m.cursor[m.tab] != before+1 || m.chat.scroll != 3 {
		t.Fatal("wheel over the list moves the cursor, not the chat")
	}
	// a new question jumps back to the newest text
	m = typeText(t, m, "more")
	m = keys(t, m, "enter")
	if m.chat.scroll != 0 {
		t.Fatal("asking again follows the new answer")
	}
}

func TestAskSlashCommands(t *testing.T) {
	fa := &fakeAgent{events: longAnswer()}
	m := chatModel(t, fa, 140, 40)
	m = keys(t, m, "c")
	m = typeText(t, m, "hello")
	m = keys(t, m, "enter")
	if len(m.chat.lines) == 0 || m.chat.session == "" {
		t.Fatal("setup: expected an answer and a session")
	}
	m = typeText(t, m, "/clear")
	m = keys(t, m, "enter")
	if len(m.chat.lines) != 0 || m.chat.session != "" || len(fa.asked) != 1 {
		t.Fatalf("/clear must clear locally and not ask claude: lines=%d asked=%v", len(m.chat.lines), fa.asked)
	}
	m = typeText(t, m, "/model haiku")
	m = keys(t, m, "enter")
	if fa.model != "haiku" || !strings.Contains(ansi.Strip(m.render()), "model set to haiku") {
		t.Fatalf("/model haiku: model=%q", fa.model)
	}
	m = typeText(t, m, "/model default")
	m = keys(t, m, "enter")
	if fa.model != "" {
		t.Fatal("/model default resets")
	}
	m = typeText(t, m, "/help")
	m = keys(t, m, "enter")
	if !strings.Contains(ansi.Strip(m.render()), "/model") || len(fa.asked) != 1 {
		t.Fatal("/help lists commands locally")
	}
	m = typeText(t, m, "/review this")
	m = keys(t, m, "enter")
	if len(fa.asked) != 2 || fa.asked[1] != "/review this" {
		t.Fatalf("unknown /commands go to claude unchanged: %v", fa.asked)
	}
}

func TestAskNoticeOnce(t *testing.T) {
	fa := &fakeAgent{events: longAnswer()}
	accepted := 0
	m := New(Options{Backend: backend.NewDemo(0), Now: func() time.Time { return fixedNow }, Agent: fa,
		AskNotice: []string{"Before your first question:", "• it costs money", "• it has full access"}, OnAskAccepted: func() { accepted++ }})
	m = run(t, m, m.Init())
	m = send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40})
	m = keys(t, m, "c")
	out := ansi.Strip(checkFrame(t, m, "notice"))
	if !strings.Contains(out, "it costs money") || !strings.Contains(out, "ok, continue") {
		t.Fatal("first use shows the notice")
	}
	m = typeText(t, m, "hello")
	m = keys(t, m, "enter")
	if len(fa.asked) != 0 || accepted != 1 {
		t.Fatalf("enter accepts the notice and sends nothing: asked=%v accepted=%d", fa.asked, accepted)
	}
	m = typeText(t, m, "hello")
	m = keys(t, m, "enter")
	if len(fa.asked) != 1 {
		t.Fatal("after accepting, questions are sent")
	}
	// esc on the notice closes the box without accepting
	m2 := New(Options{Backend: backend.NewDemo(0), Agent: fa, AskNotice: []string{"x"}})
	m2 = send(t, m2, tea.WindowSizeMsg{Width: 140, Height: 40})
	m2 = run(t, m2, m2.Init())
	m2 = keys(t, m2, "c", "esc")
	if m2.chat.focus || m2.chat.noticed {
		t.Fatal("esc leaves without accepting")
	}
}

func TestAskContextNamesCodeDir(t *testing.T) {
	m := New(Options{Backend: backend.NewDemo(0), Now: func() time.Time { return fixedNow }, Agent: &fakeAgent{}, ScanRoot: "examples/shop"})
	m = run(t, m, m.Init())
	abs, _ := filepath.Abs("examples/shop")
	if ctx := m.chatContext(); !strings.Contains(ctx, "--code "+abs) {
		t.Fatalf("context should tell the assistant the scanned code dir, got %q", ctx)
	}
	m2 := New(Options{Backend: backend.NewDemo(0), Agent: &fakeAgent{}})
	if strings.Contains(m2.chatContext(), "--code") {
		t.Fatal("no --code hint without a scan dir")
	}
}
