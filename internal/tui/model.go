// Package tui is flagtop's full-screen terminal dashboard (Bubble Tea v2).
package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/mrwhats-it/flagtop/internal/agent"
	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
	"github.com/mrwhats-it/flagtop/internal/scan"
)

type tab int

const (
	tabFlags tab = iota
	tabDiff
	tabStale
	tabExp
	tabChanges
	numTabs
)

var tabNames = [numTabs]string{"Flags", "Diff", "Stale", "Experiments", "Changes"}

// Options configures the dashboard.
type Options struct {
	Backend     backend.Backend
	Refresh     time.Duration // auto refresh interval; 0 disables
	Scan        *scan.Result  // optional code references
	ScanRoot    string
	Now         func() time.Time
	CallTimeout time.Duration
	Agent       agent.Runner                 // Claude Code / Codex for the ask panel; nil hides it
	Initial     *core.Snapshot               // cached data shown until the first load finishes
	OnLoad      func(*core.Snapshot)         // called after every successful load (cache)
	OnProject   func(backend.Project) string // called after switching project; returns a note
	// AskNotice, when set, is shown once before the first question and
	// OnAskAccepted remembers that the user read it.
	AskNotice     []string
	OnAskAccepted func()
	PickAtStart   bool // open the project picker right away (flagtop --pick)
	// HistoryFor loads saved changes of a project; OnChanges saves new ones.
	HistoryFor func(project string) []core.Change
	OnChanges  func(project string, ch []core.Change)
}

type modalKind int

const (
	modalNone modalKind = iota
	modalConfirm
	modalEdit
	modalPicker
)

type pending struct {
	title     string
	lines     []string
	prod      bool
	change    *backend.Change
	archive   string
	startLive bool     // send simulated shoppers to the selected experiment
	rollout   *float64 // change the selected experiment's rollout
}

// Model is the Bubble Tea model.
type Model struct {
	opt       Options
	st        styles
	dark      bool
	w, h      int
	snap      *core.Snapshot
	exps      []core.Experiment
	expErr    error
	expLoaded bool

	loading bool
	busy    bool // a write is in flight
	err     error
	lastOK  time.Time

	tab     tab
	cursor  [numTabs]int
	offset  [numTabs]int
	selName [numTabs]string
	envCol  int // selected environment (flags tab)
	envA    int
	envB    int
	detail  bool // narrow layout: detail view open

	filter    textinput.Model
	filtering bool

	modal             modalKind
	pend              *pending
	edit              textinput.Model
	editFlag, editEnv string

	chat chatState

	cached bool // showing Initial data, fresh load still running

	history       []core.Change // Changes tab, newest first
	historyLoaded bool
	flash         map[string]time.Time // flag+env -> highlight until

	projects    []backend.Project
	pickSel     int
	pickErr     error
	pickLoading bool

	live *liveState // simulated shoppers flowing into an experiment

	menu    bool // esc menu (RESUME / HELP / QUIT)
	menuSel int

	help     bool
	toast    string
	toastBad bool
	toastSeq int
	quitting bool

	cache struct {
		snap       *core.Snapshot
		envA, envB int
		diff       []core.DiffRow
		stale      []core.StaleRow
		pairs      []int // differences between each environment and the next one
		pairsFor   *core.Snapshot
	}

	// derived rows, rebuilt by rebuild()
	flagRows  []core.Flag
	diffRows  []core.DiffRow
	staleRows []core.StaleRow
}

// messages
type snapMsg struct {
	snap *core.Snapshot
	err  error
}
type expMsg struct {
	exps []core.Experiment
	err  error
}
type appliedMsg struct {
	desc string
	err  error
}
type tickMsg struct{}
type toastClearMsg struct{ seq int }

// New builds the model.
func New(o Options) Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.CallTimeout == 0 {
		o.CallTimeout = 15 * time.Second
	}
	fi := textinput.New()
	fi.Prompt = "/ "
	fi.Placeholder = "filter: name, tag:x, on:prod, off:staging"
	fi.CharLimit = 200
	ed := textinput.New()
	ed.Prompt = "value › "
	ed.CharLimit = 2000
	m := Model{opt: o, st: newStyles(true), dark: true, filter: fi, edit: ed, loading: true, envB: 1}
	m.chat.input = newChatInput()
	if o.PickAtStart {
		if _, ok := o.Backend.(backend.ProjectSwitcher); ok {
			m.modal, m.pickLoading = modalPicker, true
		}
	}
	if o.Initial != nil {
		m.snap, m.cached, m.lastOK = o.Initial, true, o.Initial.FetchedAt
		m.rebuild()
	}
	return m
}

// Init starts loading and asks the terminal for its background color.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.load(), tea.RequestBackgroundColor}
	if m.modal == modalPicker {
		cmds = append(cmds, m.loadProjects())
	}
	if m.opt.Refresh > 0 {
		cmds = append(cmds, m.tick())
	}
	return tea.Batch(cmds...)
}

func (m Model) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), m.opt.CallTimeout)
}

func (m Model) load() tea.Cmd {
	be := m.opt.Backend
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		s, err := be.Load(ctx)
		return snapMsg{s, err}
	}
}

func (m Model) loadExps() tea.Cmd {
	be, s := m.opt.Backend, m.snap
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		e, err := be.Experiments(ctx, s)
		return expMsg{e, err}
	}
}

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.opt.Refresh, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) setToast(s string, bad bool) tea.Cmd {
	m.toast, m.toastBad = s, bad
	m.toastSeq++
	seq := m.toastSeq
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg { return toastClearMsg{seq} })
}

// rebuild recomputes derived rows and keeps each tab's selection on the same item.
func (m *Model) rebuild() {
	if m.snap == nil {
		return
	}
	q := m.filter.Value()
	n := len(m.snap.Envs)
	if n >= 2 {
		m.envA, m.envB = clamp(m.envA, 0, n-1), clamp(m.envB, 0, n-1)
	}
	// expensive results are cached until the data or the env pair changes,
	// so typing in the filter only re-filters.
	if m.cache.snap != m.snap || m.cache.envA != m.envA || m.cache.envB != m.envB {
		m.cache.snap, m.cache.envA, m.cache.envB = m.snap, m.envA, m.envB
		m.cache.diff = nil
		if n >= 2 {
			m.cache.diff = core.Diff(m.snap, m.snap.Envs[m.envA], m.snap.Envs[m.envB])
		}
		var refs map[string]int
		if m.opt.Scan != nil {
			refs = m.opt.Scan.Counts
		}
		m.cache.stale = core.Stale(m.snap, core.StaleOptions{Now: m.opt.Now(), CodeRefs: refs})
	}
	if m.cache.pairs == nil || len(m.cache.pairs) != max(0, n-1) || m.cache.pairsFor != m.snap {
		m.cache.pairsFor = m.snap
		m.cache.pairs = make([]int, max(0, n-1))
		for i := 0; i+1 < n; i++ {
			m.cache.pairs[i] = len(core.Diff(m.snap, m.snap.Envs[i], m.snap.Envs[i+1]))
		}
	}
	m.flagRows = make([]core.Flag, 0, len(m.snap.Flags))
	var match map[string]bool
	if q != "" {
		match = make(map[string]bool)
	}
	for _, f := range m.snap.Flags {
		if core.Match(f, m.snap, q) {
			m.flagRows = append(m.flagRows, f)
			if match != nil {
				match[f.Name] = true
			}
		}
	}
	m.diffRows, m.staleRows = m.cache.diff, m.cache.stale
	if match != nil {
		m.diffRows = nil
		for _, r := range m.cache.diff {
			if match[r.Flag] {
				m.diffRows = append(m.diffRows, r)
			}
		}
		m.staleRows = nil
		for _, r := range m.cache.stale {
			if match[r.Flag] {
				m.staleRows = append(m.staleRows, r)
			}
		}
	}
	m.envCol = clamp(m.envCol, 0, max(0, len(m.snap.Envs)-1))
	for t := tab(0); t < numTabs; t++ {
		m.reselect(t)
	}
}

func (m *Model) rowCount(t tab) int {
	switch t {
	case tabFlags:
		return len(m.flagRows)
	case tabDiff:
		return len(m.diffRows)
	case tabStale:
		return len(m.staleRows)
	case tabExp:
		return len(m.exps)
	case tabChanges:
		return len(m.history)
	}
	return 0
}

func (m *Model) rowName(t tab, i int) string {
	if i < 0 || i >= m.rowCount(t) {
		return ""
	}
	switch t {
	case tabFlags:
		return m.flagRows[i].Name
	case tabDiff:
		return m.diffRows[i].Flag
	case tabStale:
		return m.staleRows[i].Flag
	case tabExp:
		return m.exps[i].Name
	case tabChanges:
		return m.history[i].Flag
	}
	return ""
}

// reselect moves the cursor back onto the remembered item after data changes.
func (m *Model) reselect(t tab) {
	n := m.rowCount(t)
	if name := m.selName[t]; name != "" {
		for i := 0; i < n; i++ {
			if m.rowName(t, i) == name {
				m.cursor[t] = i
				return
			}
		}
	}
	m.cursor[t] = clamp(m.cursor[t], 0, max(0, n-1))
	m.selName[t] = m.rowName(t, m.cursor[t])
}

func (m *Model) move(delta int) {
	t := m.tab
	n := m.rowCount(t)
	if n == 0 {
		return
	}
	m.cursor[t] = clamp(m.cursor[t]+delta, 0, n-1)
	m.selName[t] = m.rowName(t, m.cursor[t])
}

func (m Model) selectedFlag() (*core.Flag, bool) {
	if m.snap == nil {
		return nil, false
	}
	name := m.rowName(m.tab, m.cursor[m.tab])
	if m.tab == tabExp {
		if m.cursor[tabExp] < len(m.exps) {
			name = m.exps[m.cursor[tabExp]].Flag
		}
	}
	if name == "" {
		return nil, false
	}
	return m.snap.Flag(name)
}

// Update handles every message. It never blocks: I/O runs in Cmds.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	nm, cmd := m.update(msg)
	mm := nm.(Model)
	mm.fixOffsets()
	return mm, cmd
}

// fixOffsets scrolls each tab so its cursor stays visible.
func (m *Model) fixOffsets() {
	for t := tab(0); t < numTabs; t++ {
		h := m.tableHeight()
		if t == tabDiff {
			h-- // diff has a title line above its column header
		}
		h = max(1, h)
		n := m.rowCount(t)
		c := m.cursor[t]
		if c < m.offset[t] {
			m.offset[t] = c
		}
		if c >= m.offset[t]+h {
			m.offset[t] = c - h + 1
		}
		m.offset[t] = clamp(m.offset[t], 0, max(0, n-h))
	}
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.filter.SetWidth(max(10, m.w-4))
		m.edit.SetWidth(max(10, min(60, m.w-16)))
		m.chat.input.SetWidth(max(10, m.paneWidth()))
		return m, nil

	case agentMsg:
		return m.onAgent(msg)

	case diffMsg:
		return m.onDiff(msg)

	case agentClosedMsg:
		if msg.seq == m.chat.seq {
			m.chat.busy = false
			m.chat.cancel = nil
		}
		return m, nil

	case tea.BackgroundColorMsg:
		m.dark = msg.IsDark()
		m.st = newStyles(m.dark)
		return m, nil

	case snapMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.err = nil
		prev := m.snap
		m.snap = msg.snap
		m.cached = false
		m.lastOK = m.opt.Now()
		m.rebuild()
		if m.opt.OnLoad != nil {
			m.opt.OnLoad(msg.snap)
		}
		cmds := []tea.Cmd{m.recordChanges(prev, msg.snap)}
		if m.tab == tabExp || m.expLoaded {
			cmds = append(cmds, m.loadExps())
		}
		return m, tea.Batch(cmds...)

	case flashClearMsg:
		m.pruneFlash()
		return m, nil

	case liveTickMsg:
		return m.onLiveTick()

	case rolloutMsg:
		return m.onRollout(msg)

	case projectsMsg:
		m.pickLoading = false
		m.projects, m.pickErr = msg.list, msg.err
		m.pickSel = 0
		for i, p := range m.projects {
			if m.snap != nil && p.Name == m.snap.Project {
				m.pickSel = i
			}
		}
		return m, nil

	case expMsg:
		m.expLoaded = true
		m.exps, m.expErr = msg.exps, msg.err
		m.reselect(tabExp)
		return m, nil

	case appliedMsg:
		m.busy = false
		if msg.err != nil {
			return m, m.setToast("✕ "+msg.desc+" failed: "+short(msg.err), true)
		}
		m.loading = true
		return m, tea.Batch(m.setToast("✓ "+msg.desc, false), m.load())

	case tickMsg:
		cmds := []tea.Cmd{m.tick()}
		if !m.loading && !m.busy && m.modal == modalNone {
			m.loading = true
			cmds = append(cmds, m.load())
		}
		return m, tea.Batch(cmds...)

	case toastClearMsg:
		if msg.seq == m.toastSeq {
			m.toast = ""
		}
		return m, nil

	case tea.KeyPressMsg:
		return m.key(msg)

	case tea.MouseWheelMsg:
		// wheel over the right pane scrolls the ask panel, elsewhere the list
		if m.menu || m.help || m.modal != modalNone {
			return m, nil
		}
		ms := msg.Mouse()
		step := 0
		switch ms.Button {
		case tea.MouseWheelUp:
			step = 1
		case tea.MouseWheelDown:
			step = -1
		}
		if step == 0 {
			return m, nil
		}
		if m.overPane(ms.X, ms.Y) {
			m.scrollChat(3 * step)
		} else {
			m.move(-step)
		}
		return m, nil
	}

	// forward anything else (cursor blink etc.) to focused inputs
	var cmd tea.Cmd
	if m.modal == modalEdit {
		m.edit, cmd = m.edit.Update(msg)
	} else if m.chat.focus {
		m.chat.input, cmd = m.chat.input.Update(msg)
	} else if m.filtering {
		m.filter, cmd = m.filter.Update(msg)
	}
	return m, cmd
}

// keyName returns the key as flagtop's shortcuts spell it. Some terminals
// report a capital letter as "shift+p" instead of "P"; both mean P.
func keyName(k tea.KeyPressMsg) string {
	s := k.String()
	if rest, ok := strings.CutPrefix(s, "shift+"); ok && len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
		return strings.ToUpper(rest)
	}
	return s
}

func (m Model) key(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := keyName(k)
	if s == "ctrl+c" {
		m.stopLive()
		m.quitting = true
		return m, tea.Quit
	}
	if s == "ctrl+z" {
		return m, tea.Suspend
	}

	// modal dialogs capture all keys
	switch m.modal {
	case modalConfirm:
		switch s {
		case "y", "Y", "enter":
			return m.confirm()
		case "n", "N", "esc", "q":
			m.modal, m.pend = modalNone, nil
			return m, m.setToast("cancelled, nothing changed", false)
		}
		return m, nil
	case modalPicker:
		return m.pickerKey(s)
	case modalEdit:
		switch s {
		case "esc":
			m.modal = modalNone
			m.edit.Blur()
			return m, nil
		case "enter":
			m.edit.Blur()
			m.modal = modalNone
			return m.planValue(m.editFlag, m.editEnv, m.edit.Value())
		}
		var cmd tea.Cmd
		m.edit, cmd = m.edit.Update(k)
		return m, cmd
	}

	if m.chat.focus {
		return m.chatKey(k)
	}

	if m.menu {
		return m.menuKey(s)
	}

	if m.help {
		switch s {
		case "?", "esc", "q", "enter":
			m.help = false
		}
		return m, nil
	}

	if m.filtering {
		switch s {
		case "esc":
			m.filtering = false
			m.filter.Blur()
			m.filter.SetValue("")
			m.rebuild()
			return m, nil
		case "enter", "down", "up":
			m.filtering = false
			m.filter.Blur()
			return m, nil
		}
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(k)
		m.rebuild()
		return m, cmd
	}

	switch s {
	case "q":
		if m.detail {
			m.detail = false
			return m, nil
		}
		m.stopLive()
		m.quitting = true
		return m, tea.Quit
	case "esc":
		switch {
		case m.detail:
			m.detail = false
		case m.filter.Value() != "":
			m.filter.SetValue("")
			m.rebuild()
		default: // nothing left to close: open the menu
			m.menu, m.menuSel = true, menuQuit
		}
		return m, nil
	case "?":
		m.help = true
		return m, nil
	case "P":
		if _, ok := m.opt.Backend.(backend.ProjectSwitcher); ok {
			m.modal, m.pickLoading, m.pickErr = modalPicker, true, nil
			return m, m.loadProjects()
		}
	case "c":
		if m.opt.Agent != nil && m.snap != nil {
			if !m.wide() {
				m.detail = true
			}
			m.chat.focus = true
			return m, m.chat.input.Focus()
		}
	case "r", "ctrl+r":
		if m.loading {
			return m, nil
		}
		m.loading = true
		cmds := []tea.Cmd{m.load()}
		return m, tea.Batch(cmds...)
	case "/":
		m.filtering = true
		return m, m.filter.Focus()
	case "1", "2", "3", "4", "5":
		return m.switchTab(tab(s[0] - '1'))
	case "tab":
		return m.switchTab((m.tab + 1) % numTabs)
	case "shift+tab":
		return m.switchTab((m.tab + numTabs - 1) % numTabs)
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "g", "home":
		m.move(-1 << 30)
	case "G", "end":
		m.move(1 << 30)
	case "ctrl+d", "pgdown":
		m.move(max(1, m.bodyHeight()/2))
	case "ctrl+u", "pgup":
		m.move(-max(1, m.bodyHeight()/2))
	case "enter":
		if !m.wide() {
			m.detail = !m.detail
		}
	}
	if m.snap == nil {
		return m, nil
	}
	n := len(m.snap.Envs)
	switch m.tab {
	case tabFlags:
		switch s {
		case "h", "left", "[":
			if n > 0 {
				m.envCol = (m.envCol + n - 1) % n
			}
		case "l", "right", "]":
			if n > 0 {
				m.envCol = (m.envCol + 1) % n
			}
		case "space", " ", "t":
			return m.planToggle()
		case "e":
			return m.startEdit()
		}
	case tabDiff:
		switch s {
		case "a":
			if n > 1 {
				m.envA = (m.envA + 1) % n
				if m.envA == m.envB {
					m.envA = (m.envA + 1) % n
				}
				m.rebuild()
			}
		case "b":
			if n > 1 {
				m.envB = (m.envB + 1) % n
				if m.envA == m.envB {
					m.envB = (m.envB + 1) % n
				}
				m.rebuild()
			}
		case "s":
			m.envA, m.envB = m.envB, m.envA
			m.rebuild()
		case "p":
			return m.planPromote()
		}
	case tabStale:
		switch s {
		case "x":
			return m.planArchive()
		case "R":
			return m.planRemove()
		}
	case tabChanges:
		if s == "u" {
			return m.planUndo()
		}
	case tabExp:
		switch s {
		case "L":
			return m.planLive()
		case "+", "=":
			return m.planRollout(1)
		case "-", "_":
			return m.planRollout(-1)
		case "]", "[":
			if m.live != nil && !m.live.stopped {
				r := m.live.sim.Stats().Rate
				if s == "]" {
					r *= 2
				} else {
					r /= 2
				}
				m.live.sim.SetRate(r)
				return m, m.setToast(fmt.Sprintf("%d shoppers per second", max(1, min(500, r))), false)
			}
		case "R":
			if m.live != nil && !m.live.stopped {
				m.live.sim.RefreshNow()
				return m, m.setToast("asking Flagsmith to compute results (it allows this every 5 minutes)", false)
			}
		}
	}
	return m, nil
}

func (m Model) switchTab(t tab) (tea.Model, tea.Cmd) {
	m.tab = t
	m.detail = false
	if t == tabExp && !m.expLoaded && m.snap != nil {
		return m, m.loadExps()
	}
	return m, nil
}

func (m Model) planToggle() (tea.Model, tea.Cmd) {
	f, ok := m.selectedFlag()
	if !ok || len(m.snap.Envs) == 0 {
		return m, nil
	}
	e := m.snap.Envs[m.envCol]
	st := f.States[e.Key]
	to := !st.Enabled
	m.pend = &pending{
		title:  "Toggle " + f.Name,
		prod:   e.IsProd(),
		lines:  []string{fmt.Sprintf("environment  %s", e.Name), fmt.Sprintf("enabled      %s → %s", onOff(st.Enabled), onOff(to))},
		change: &backend.Change{Flag: f.Name, Env: e.Name, Enabled: &to},
	}
	m.modal = modalConfirm
	return m, nil
}

func (m Model) startEdit() (tea.Model, tea.Cmd) {
	f, ok := m.selectedFlag()
	if !ok || len(m.snap.Envs) == 0 {
		return m, nil
	}
	e := m.snap.Envs[m.envCol]
	m.editFlag, m.editEnv = f.Name, e.Name
	m.edit.SetValue(f.States[e.Key].Value)
	m.edit.CursorEnd()
	m.modal = modalEdit
	return m, m.edit.Focus()
}

func (m Model) planValue(flag, env, val string) (tea.Model, tea.Cmd) {
	f, ok := m.snap.Flag(flag)
	e, ok2 := m.snap.Env(env)
	if !ok || !ok2 {
		return m, m.setToast("flag or environment no longer exists", true)
	}
	old := f.States[e.Key].Value
	if old == val {
		return m, m.setToast("value unchanged, nothing to do", false)
	}
	m.pend = &pending{
		title:  "Set value of " + f.Name,
		prod:   e.IsProd(),
		lines:  []string{"environment  " + e.Name, "value        " + quoteVal(old) + " → " + quoteVal(val)},
		change: &backend.Change{Flag: f.Name, Env: e.Name, Value: &val},
	}
	m.modal = modalConfirm
	return m, nil
}

func (m Model) planPromote() (tea.Model, tea.Cmd) {
	if len(m.diffRows) == 0 || len(m.snap.Envs) < 2 {
		return m, nil
	}
	r := m.diffRows[m.cursor[tabDiff]]
	if r.A == nil {
		return m, m.setToast("flag has no state in "+m.snap.Envs[m.envA].Name, true)
	}
	a, b := m.snap.Envs[m.envA], m.snap.Envs[m.envB]
	en, val := r.A.Enabled, r.A.Value
	lines := []string{"copy " + a.Name + " → " + b.Name}
	if r.B == nil || r.B.Enabled != en {
		from := "-"
		if r.B != nil {
			from = onOff(r.B.Enabled)
		}
		lines = append(lines, fmt.Sprintf("enabled  %s → %s", from, onOff(en)))
	}
	if r.B == nil || r.B.Value != val {
		from := ""
		if r.B != nil {
			from = r.B.Value
		}
		lines = append(lines, "value    "+quoteVal(from)+" → "+quoteVal(val))
	}
	m.pend = &pending{title: "Promote " + r.Flag, prod: b.IsProd(), lines: lines,
		change: &backend.Change{Flag: r.Flag, Env: b.Name, Enabled: &en, Value: &val}}
	m.modal = modalConfirm
	return m, nil
}

func (m Model) planArchive() (tea.Model, tea.Cmd) {
	if len(m.staleRows) == 0 {
		return m, nil
	}
	r := m.staleRows[m.cursor[tabStale]]
	lines := []string{"reasons  " + strings.Join(r.Reasons, ", "), "hint     " + r.Suggestion,
		"Archiving hides the flag in every environment. It can be restored in Flagsmith."}
	if m.opt.Scan != nil {
		if n := m.opt.Scan.Counts[r.Flag]; n > 0 {
			lines = append(lines, fmt.Sprintf("! still referenced %d× in code", n))
		}
	}
	m.pend = &pending{title: "Archive " + r.Flag, prod: true, lines: lines, archive: r.Flag}
	m.modal = modalConfirm
	return m, nil
}

func (m Model) confirm() (tea.Model, tea.Cmd) {
	p := m.pend
	m.modal, m.pend = modalNone, nil
	if p == nil || m.busy {
		return m, nil
	}
	if p.startLive {
		return m.startLive()
	}
	m.busy = true
	if p.rollout != nil {
		return m, m.applyRollout(*p.rollout)
	}
	be, snap := m.opt.Backend, m.snap
	if p.archive != "" {
		name := p.archive
		return m, func() tea.Msg {
			ctx, cancel := m.ctx()
			defer cancel()
			return appliedMsg{"archived " + name, be.Archive(ctx, snap, name)}
		}
	}
	c := *p.change
	desc := describe(c)
	return m, func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		return appliedMsg{desc, be.Apply(ctx, snap, c)}
	}
}

func describe(c backend.Change) string {
	var parts []string
	if c.Enabled != nil {
		parts = append(parts, onOff(*c.Enabled))
	}
	if c.Value != nil {
		parts = append(parts, "value="+quoteVal(*c.Value))
	}
	return fmt.Sprintf("%s → %s in %s", c.Flag, strings.Join(parts, ", "), c.Env)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func quoteVal(s string) string {
	if s == "" {
		return "(empty)"
	}
	return fmt.Sprintf("%q", trunc(s, 40))
}

func short(err error) string {
	switch {
	case errors.Is(err, backend.ErrAuth):
		return "API key rejected"
	case errors.Is(err, backend.ErrNetwork):
		return "server unreachable"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	}
	return trunc(err.Error(), 80)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// stopLive ends a running simulation and waits briefly so the events it
// still holds reach Flagsmith.
func (m *Model) stopLive() {
	if m.live == nil {
		return
	}
	m.live.sim.Stop()
	select {
	case <-m.live.sim.Done():
	case <-time.After(3 * time.Second):
	}
}
