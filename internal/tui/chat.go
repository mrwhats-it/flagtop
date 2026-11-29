package tui

import (
	"context"
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/agent"
)

// The ask panel sits under the detail pane. It sends the question to the
// Claude Code / Codex install on this machine and shows its answer as it
// streams in. flagtop only adds a one-line note about what is on screen.

const (
	chatMinH  = 6 // rule + at least 4 transcript lines + input
	fadeLines = 3 // top lines of the transcript fade out when it overflows
)

type chatLine struct {
	role string // you, ai, tool, info, err
	text string
}

type chatState struct {
	lines   []chatLine
	input   textarea.Model
	focus   bool
	busy    bool
	session string
	events  <-chan agent.Event
	cancel  context.CancelFunc
	seq     int  // ignores events from a cancelled run
	scroll  int  // lines scrolled up from the newest text; 0 = follow
	noticed bool // first-use notice accepted in this session

	// R on the Stale screen: a prepared instruction waiting for enter/e/esc,
	// the flag whose code is being removed, and the archive question after it.
	suggest, suggestFlag string
	cleanup              string
	archiveAsk           string
}

type agentMsg struct {
	ev  agent.Event
	seq int
}
type agentClosedMsg struct{ seq int }

// chatInputMaxH: the ask box wraps long questions over up to this many rows.
const chatInputMaxH = 4

func newChatInput() textarea.Model {
	in := textarea.New()
	in.ShowLineNumbers = false
	in.SetPromptFunc(2, func(p textarea.PromptInfo) string {
		if p.LineNumber == 0 {
			return "› "
		}
		return "  "
	})
	in.Placeholder = "ask about these flags…  (/help)"
	in.CharLimit = 2000
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = chatInputMaxH
	in.MaxContentHeight = 200
	in.KeyMap.InsertNewline.SetEnabled(false) // enter sends
	st := textarea.DefaultDarkStyles()
	st.Focused.CursorLine = lipgloss.NewStyle()
	st.Focused.EndOfBuffer = lipgloss.NewStyle()
	st.Blurred.EndOfBuffer = lipgloss.NewStyle()
	in.SetStyles(st)
	in.SetWidth(40)
	return in
}

func waitAgent(ch <-chan agent.Event, seq int) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return agentClosedMsg{seq}
		}
		return agentMsg{ev, seq}
	}
}

// chatContext tells the assistant what the user is looking at.
func (m Model) chatContext() string {
	var b strings.Builder
	b.WriteString("You are answering inside flagtop, a terminal dashboard for Flagsmith feature flags. ")
	b.WriteString("flagtop commands are already configured for this Flagsmith server. ")
	b.WriteString("Your answer is shown in a narrow terminal pane: reply in short plain text, no markdown tables or headings. ")
	if m.snap != nil {
		fmt.Fprintf(&b, "Current project: %s. Screen: %s.", m.snap.Project, tabNames[m.tab])
		if f, ok := m.selectedFlag(); ok {
			fmt.Fprintf(&b, " Selected flag: %s.", f.Name)
		}
		if m.tab == tabDiff && len(m.snap.Envs) >= 2 {
			fmt.Fprintf(&b, " Comparing %s to %s.", m.snap.Envs[m.envA].Name, m.snap.Envs[m.envB].Name)
		}
	}
	if m.opt.ScanRoot != "" {
		// without this the assistant's stale scores and code references differ from the screen
		dir := m.opt.ScanRoot
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		fmt.Fprintf(&b, " The dashboard scans code in %s: pass --code %s to flagtop stale, refs and get so your results match the screen.", dir, dir)
	}
	return b.String()
}

func (m Model) ask(q string) (Model, tea.Cmd) {
	q = strings.TrimSpace(q)
	if q == "" || m.opt.Agent == nil {
		return m, nil
	}
	if strings.HasPrefix(q, "/") {
		if mm, ok := m.slash(q); ok {
			return mm, nil
		}
	}
	if m.chat.cancel != nil {
		m.chat.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.chat.seq++
	m.chat.cancel = cancel
	m.chat.busy = true
	m.chat.lines = append(m.chat.lines, chatLine{"you", q}, chatLine{"ai", ""})
	m.chat.input.SetValue("")
	m.chat.scroll = 0
	m.chat.events = m.opt.Agent.Ask(ctx, q, m.chatContext(), m.chat.session)
	return m, waitAgent(m.chat.events, m.chat.seq)
}

// slash handles the panel's own commands. The assistant runs in one-shot
// mode, where its interactive commands (/clear, /model …) don't exist, so
// flagtop provides the useful ones. Anything else is sent as a question.
func (m Model) slash(q string) (Model, bool) {
	fields := strings.Fields(q)
	cmd, arg := fields[0], strings.TrimSpace(strings.TrimPrefix(q, fields[0]))
	note := func(lines ...string) {
		m.chat.input.SetValue("")
		m.chat.scroll = 0
		for _, l := range lines {
			m.chat.lines = append(m.chat.lines, chatLine{"info", l})
		}
	}
	switch cmd {
	case "/clear", "/new", "/reset":
		m.chat.lines, m.chat.session, m.chat.scroll = nil, "", 0
		m.chat.input.SetValue("")
		return m, true
	case "/model":
		ms, ok := m.opt.Agent.(agent.ModelSetter)
		if !ok {
			note("this assistant can't switch models")
			return m, true
		}
		if arg == "" {
			cur := ms.Model()
			if cur == "" {
				cur = "default"
			}
			note("model: "+cur, "change it with /model <name>, e.g. /model haiku (faster, cheaper) or /model default")
			return m, true
		}
		if arg == "default" {
			arg = ""
		}
		ms.SetModel(arg)
		shown := arg
		if shown == "" {
			shown = "default"
		}
		note("model set to " + shown + " for the next questions")
		return m, true
	case "/help", "/?":
		note("/clear  start a new conversation (also ctrl+l)",
			"/model  show or change the model, e.g. /model haiku",
			"/help   this list",
			"other /commands are sent to "+m.opt.Agent.Name()+" as plain text")
		return m, true
	}
	return m, false
}

func (m Model) onAgent(msg agentMsg) (Model, tea.Cmd) {
	if msg.seq != m.chat.seq {
		return m, nil
	}
	ev := msg.ev
	last := len(m.chat.lines) - 1
	switch ev.Kind {
	case "text":
		if last >= 0 && m.chat.lines[last].role == "ai" {
			m.chat.lines[last].text += ev.Text
		} else {
			m.chat.lines = append(m.chat.lines, chatLine{"ai", strings.TrimLeft(ev.Text, "\n")})
		}
	case "tool":
		// keep the answer line last so streamed text lands after the tool call
		if last >= 0 && m.chat.lines[last].role == "ai" && strings.TrimSpace(m.chat.lines[last].text) == "" {
			m.chat.lines = m.chat.lines[:last]
		}
		m.chat.lines = append(m.chat.lines, chatLine{"tool", ev.Text}, chatLine{"ai", ""})
	case "done":
		if ev.Session != "" {
			m.chat.session = ev.Session
		}
		info := m.opt.Agent.Name() + fmt.Sprintf(" · %.1fs", ev.Elapsed.Seconds())
		if ev.Cost > 0 {
			info += fmt.Sprintf(" · $%.2f", ev.Cost)
		}
		m.trimEmptyAnswer()
		m.chat.lines = append(m.chat.lines, chatLine{"info", info})
		if flag := m.chat.cleanup; flag != "" {
			m.chat.cleanup = ""
			return m, tea.Batch(waitAgent(m.chat.events, msg.seq), m.gitDiff(flag))
		}
	case "error":
		m.trimEmptyAnswer()
		m.chat.lines = append(m.chat.lines, chatLine{"err", ev.Text})
		m.chat.cleanup = ""
	}
	return m, waitAgent(m.chat.events, msg.seq)
}

func (m *Model) trimEmptyAnswer() {
	if n := len(m.chat.lines); n > 0 && m.chat.lines[n-1].role == "ai" && strings.TrimSpace(m.chat.lines[n-1].text) == "" {
		m.chat.lines = m.chat.lines[:n-1]
	}
}

// needsNotice: the first-use notice must be accepted before anything is sent.
func (m Model) needsNotice() bool { return len(m.opt.AskNotice) > 0 && !m.chat.noticed }

func (m Model) chatKey(k tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.needsNotice() {
		switch k.String() {
		case "enter":
			m.chat.noticed = true
			if m.opt.OnAskAccepted != nil {
				m.opt.OnAskAccepted()
			}
		case "esc":
			m.chat.focus = false
			m.chat.input.Blur()
		}
		return m, nil
	}
	if m.chat.suggest != "" {
		switch k.String() {
		case "enter":
			return m.runSuggest(m.chat.suggest)
		case "e":
			// move the text into the ask box to change it
			m.chat.input.SetValue(m.chat.suggest)
			m.chat.input.MoveToEnd()
			m.chat.suggest = ""
			return m, m.chat.input.Focus()
		case "esc":
			m.chat.suggest, m.chat.suggestFlag = "", ""
			m.chat.focus = false
			return m, nil
		}
		return m, nil
	}
	if m.chat.archiveAsk != "" && !m.chat.busy {
		return m.archiveKey(keyName(k))
	}
	switch k.String() {
	case "esc":
		if m.chat.busy && m.chat.cancel != nil {
			m.chat.cancel() // stop the running answer, keep the panel focused
			return m, nil
		}
		m.chat.focus = false
		m.chat.suggestFlag = ""
		m.chat.input.Blur()
		return m, nil
	case "enter":
		if m.chat.busy {
			return m, nil
		}
		q := m.chat.input.Value()
		if m.chat.suggestFlag != "" {
			return m.runSuggest(q) // edited cleanup instruction
		}
		return m.ask(q)
	case "ctrl+l":
		if !m.chat.busy {
			m.chat.lines, m.chat.session, m.chat.scroll = nil, "", 0
		}
		return m, nil
	case "pgup":
		m.scrollChat(max(1, m.chatBodyH()-1))
		return m, nil
	case "pgdown":
		m.scrollChat(-max(1, m.chatBodyH()-1))
		return m, nil
	case "shift+up", "ctrl+up":
		m.scrollChat(1)
		return m, nil
	case "shift+down", "ctrl+down":
		m.scrollChat(-1)
		return m, nil
	}
	var cmd tea.Cmd
	m.chat.input, cmd = m.chat.input.Update(k)
	return m, cmd
}

// pane renders the right-hand column: the existing detail on top, the ask
// panel below. The detail keeps its space; the panel gets the rest.
func (m Model) pane(width, h int) string {
	detail, chatH := m.paneLayout(width, h)
	if chatH == 0 {
		return fit(strings.Join(detail, "\n"), width, h)
	}
	return fit(strings.Join(detail, "\n")+"\n\n"+m.chatView(width, chatH), width, h)
}

// paneLayout splits the pane: detail lines on top, chatH rows for the panel
// (0 when the panel is hidden or does not fit).
func (m Model) paneLayout(width, h int) ([]string, int) {
	detail := strings.Split(m.detailView(width), "\n")
	if m.opt.Agent == nil && len(m.chat.lines) == 0 {
		return detail, 0
	}
	for len(detail) > 0 && strings.TrimSpace(ansi.Strip(detail[len(detail)-1])) == "" {
		detail = detail[:len(detail)-1]
	}
	room := h - chatMinH - 1
	if room < 1 {
		return detail, 0 // too short: detail only
	}
	if len(detail) > room {
		detail = detail[:room]
	}
	return detail, h - len(detail) - 1 // one blank line between detail and panel
}

// chatBodyH is how many transcript lines are visible right now.
func (m Model) chatBodyH() int {
	_, chatH := m.paneLayout(m.paneWidth(), m.bodyHeight())
	return max(0, chatH-2)
}

// scrollChat moves the transcript view; positive = towards older text.
func (m *Model) scrollChat(delta int) {
	total := len(m.chatLines(m.paneWidth()))
	m.chat.scroll = clamp(m.chat.scroll+delta, 0, max(0, total-m.chatBodyH()))
}

// overPane reports whether a mouse position is over the right-hand pane.
func (m Model) overPane(x, y int) bool {
	if y < 3 || y >= m.h-1 {
		return false
	}
	if m.wide() {
		return x >= m.w-m.paneWidth()
	}
	return m.detail
}

func (m Model) chatView(width, h int) string {
	name := "assistant"
	if m.opt.Agent != nil {
		name = m.opt.Agent.Name()
	}
	title := "ask " + name
	if m.opt.Agent != nil {
		title += " · " + agent.Access(m.opt.Agent)
	}
	if m.chat.busy {
		title += " · thinking…"
	}
	rule := m.st.faint.Render("── ") + m.st.accent.Render(title) + " " +
		m.st.faint.Render(strings.Repeat("─", max(0, width-lipgloss.Width(title)-4)))
	rule = trunc(rule, width)

	input := m.chatInputView(width, name)
	inputH := strings.Count(input, "\n") + 1
	if inputH > h-2 { // keep at least one transcript line
		in := strings.Split(input, "\n")
		input = strings.Join(in[len(in)-max(1, h-2):], "\n")
		inputH = strings.Count(input, "\n") + 1
	}

	bodyH := max(0, h-1-inputH)
	all := m.chatLines(width)
	scroll := clamp(m.chat.scroll, 0, max(0, len(all)-bodyH))
	end := len(all) - scroll
	start := max(0, end-bodyH)
	lines := append([]styledLine(nil), all[start:end]...)
	above, below := start > 0, end < len(all)
	for len(lines) < bodyH {
		lines = append([]styledLine{{text: ""}}, lines...)
	}
	if below {
		// tell the user there is newer text and how to get back to it
		hint := fmt.Sprintf(" · ↓ %d more (PgDn)", len(all)-end)
		rule = m.st.faint.Render("── ") + m.st.accent.Render(title) + m.st.warn.Render(hint) + " " +
			m.st.faint.Render(strings.Repeat("─", max(0, width-lipgloss.Width(title+hint)-4)))
		rule = trunc(rule, width)
	}
	fades := m.fadeColors()
	var out []string
	for i, l := range lines {
		switch {
		case above && i < len(fades):
			// older text fades towards the top edge of the panel
			out = append(out, lipgloss.NewStyle().Foreground(fades[i]).Render(l.text))
		case below && len(lines)-1-i < len(fades):
			// newer text below the view fades towards the bottom edge
			out = append(out, lipgloss.NewStyle().Foreground(fades[len(lines)-1-i]).Render(l.text))
		default:
			out = append(out, l.st.Render(l.text))
		}
	}
	return rule + "\n" + strings.Join(out, "\n") + "\n" + input
}

type styledLine struct {
	text string
	st   lipgloss.Style
}

// chatLines wraps the transcript to the pane width.
func (m Model) chatLines(width int) []styledLine {
	if m.chat.focus && m.needsNotice() {
		var out []styledLine
		for i, l := range m.opt.AskNotice {
			st := m.st.app
			if i == 0 {
				st = m.st.warn
			}
			for _, wl := range strings.Split(ansi.Wrap(clean(l), max(4, width), ""), "\n") {
				out = append(out, styledLine{text: trunc(wl, width), st: st})
			}
		}
		return out
	}
	if len(m.chat.lines) == 0 && m.chat.suggest != "" {
		return nil
	}
	if len(m.chat.lines) == 0 {
		return []styledLine{{text: "Ask anything about your flags, e.g.", st: m.st.faint},
			{text: "“is it safe to remove this flag?”", st: m.st.faint}}
	}
	var out []styledLine
	for i, l := range m.chat.lines {
		var prefix string
		var st lipgloss.Style
		switch l.role {
		case "you":
			prefix, st = "› ", m.st.accent
			if i > 0 {
				out = append(out, styledLine{text: ""})
			}
		case "tool":
			prefix, st = "  $ ", m.st.faint
		case "info":
			prefix, st = "  ", m.st.faint
		case "diff":
			st = m.st.faint
			switch {
			case strings.HasPrefix(l.text, "+"):
				st = m.st.on
			case strings.HasPrefix(l.text, "-"):
				st = m.st.danger
			case strings.HasPrefix(l.text, "@@"):
				st = m.st.accent
			}
			out = append(out, styledLine{text: trunc(clean(l.text), width), st: st})
			continue
		case "err":
			prefix, st = "✕ ", m.st.danger
		default:
			prefix, st = "", m.st.app
		}
		text := l.text
		if l.role == "ai" {
			text = strings.TrimSpace(text)
			if text == "" {
				if m.chat.busy && i == len(m.chat.lines)-1 {
					out = append(out, styledLine{text: "…", st: m.st.faint})
				}
				continue
			}
		}
		if l.role == "tool" || l.role == "info" {
			out = append(out, styledLine{text: trunc(prefix+text, width), st: st})
			continue
		}
		for _, para := range strings.Split(text, "\n") {
			w := max(4, width-lipgloss.Width(prefix))
			wrapped := ansi.Wrap(clean(para), w, "")
			for j, wl := range strings.Split(wrapped, "\n") {
				p := strings.Repeat(" ", lipgloss.Width(prefix))
				if j == 0 {
					p = prefix
				}
				out = append(out, styledLine{text: trunc(p+wl, width), st: st})
			}
			if l.role != "ai" {
				prefix = strings.Repeat(" ", lipgloss.Width(prefix))
			}
		}
	}
	return out
}

// fadeColors steps from nearly invisible to the faint text color.
func (m Model) fadeColors() []color.Color {
	ld := lipgloss.LightDark(m.dark)
	return []color.Color{
		ld(lipgloss.Color("#E2E4E7"), lipgloss.Color("#26292D")),
		ld(lipgloss.Color("#C3C7CC"), lipgloss.Color("#3B4046")),
		ld(lipgloss.Color("#A2A8AF"), lipgloss.Color("#555B62")),
	}[:fadeLines]
}

// chatInputView is the bottom of the panel: the ask box, or the prepared
// cleanup instruction, or the archive question.
func (m Model) chatInputView(width int, name string) string {
	key := func(k, what string) string { return m.st.key.Render(k) + m.st.help.Render(" "+what) }
	switch {
	case m.opt.Agent == nil:
		return m.st.faint.Render(trunc("install Claude Code or Codex to ask questions here", width))
	case m.chat.focus && m.needsNotice():
		return key("enter", "ok, continue · ") + key("esc", "not now")
	case m.chat.suggest != "":
		// a light highlight marks text that has not been sent yet
		hl := m.st.suggest
		inner := max(4, width-2)
		var rows []string
		rows = append(rows, m.st.accent.Render(trunc("suggested · remove "+m.chat.suggestFlag+" from code", width)))
		for _, wl := range strings.Split(ansi.Wrap(clean(m.chat.suggest), inner, ""), "\n") {
			rows = append(rows, hl.Render(pad(" "+trunc(wl, inner)+" ", width)))
		}
		rows = append(rows, trunc(key("enter", "run · ")+key("e", "edit · ")+key("esc", "cancel"), width))
		return strings.Join(rows, "\n")
	case m.chat.archiveAsk != "" && !m.chat.busy:
		q := m.st.warn.Render(trunc("Archive "+m.chat.archiveAsk+" in Flagsmith?", width))
		hint := key("y", "archive · ") + key("n", "keep")
		undo := m.st.faint.Render(trunc("undo the code change: git -C "+m.cleanupRoot()+" checkout .", width))
		return q + "\n" + trunc(hint, width) + "\n" + undo
	case m.chat.focus:
		return m.chat.input.View()
	}
	return m.st.faint.Render("› ") + m.st.muted.Render(trunc("press c to ask "+name, width-2))
}
