package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/core"
)

const (
	minW      = 44 // below this we show the honest "too small" state
	minH      = 10
	wideW     = 110 // detail pane appears beside the table from here
	chromeH   = 4   // header + tabs + gap + footer
	envColW   = 8
	narrowEnv = 72 // below this only the selected environment column is shown
)

func (m Model) wide() bool { return m.w >= wideW }

// paneWidth is the width of the right-hand detail + ask column.
func (m Model) paneWidth() int {
	if !m.wide() {
		return m.w
	}
	return clamp(m.w*36/100, 36, 60)
}
func (m Model) bodyHeight() int  { return max(1, m.h-chromeH) }
func (m Model) tableHeight() int { return max(1, m.bodyHeight()-1) } // minus column header

// View renders the whole frame.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion // wheel scrolling; hold shift to select text
	v.WindowTitle = "flagtop"
	return v
}

func (m Model) render() string {
	if m.quitting {
		return ""
	}
	if m.w == 0 {
		return "flagtop: starting…"
	}
	if m.w < minW || m.h < minH {
		msg := fmt.Sprintf("Terminal too small (%d×%d).\nflagtop needs at least %d×%d.\n\nResize, or press q to quit.", m.w, m.h, minW, minH)
		return fit(lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, m.st.muted.Render(wrap(msg, m.w))), m.w, m.h)
	}
	body := m.body()
	out := strings.Join([]string{m.header(), m.tabs(), "", body, m.footer()}, "\n")
	if m.menu {
		out = m.withMenu(out)
	}
	return out
}

// ---------- header, tabs, footer ----------

func (m Model) header() string {
	left := m.st.badge.Render("flagtop")
	if m.snap != nil {
		left += " " + m.st.title.Render(m.snap.Project) + m.st.muted.Render(fmt.Sprintf(" · %d flags · %d envs", len(m.snap.Flags), len(m.snap.Envs)))
	}
	var right string
	switch {
	case m.busy:
		right = m.st.warn.Render("… applying change")
	case m.loading && m.snap == nil:
		right = m.st.muted.Render("↻ connecting…")
	case m.cached:
		ago := core.Age(m.opt.Now(), m.lastOK) + " ago"
		if ago == "now ago" {
			ago = "a moment ago"
		}
		right = m.st.muted.Render("↻ syncing… · showing saved data from " + ago)
	case m.loading:
		right = m.st.muted.Render("↻ syncing…")
	case m.err != nil && m.snap != nil:
		right = m.st.danger.Render("✕ offline") + m.st.muted.Render(" · showing data from "+core.Age(m.opt.Now(), m.lastOK)+" ago")
	case m.err != nil:
		right = m.st.danger.Render("✕ " + short(m.err))
	case !m.lastOK.IsZero():
		right = m.st.on.Render("●") + m.st.muted.Render(" synced "+core.Age(m.opt.Now(), m.lastOK)+" · "+m.opt.Backend.Target())
	}
	return joinLR(left, right, m.w)
}

func (m Model) tabs() string {
	var parts []string
	for t := tab(0); t < numTabs; t++ {
		label := fmt.Sprintf("%d %s", t+1, tabNames[t])
		if m.snap != nil {
			switch t {
			case tabDiff:
				label += fmt.Sprintf(" %d", len(m.diffRows))
			case tabStale:
				label += fmt.Sprintf(" %d", len(m.staleRows))
			case tabExp:
				if m.expLoaded {
					label += fmt.Sprintf(" %d", len(m.exps))
				}
			case tabChanges:
				if len(m.history) > 0 {
					label += fmt.Sprintf(" %d", len(m.history))
				}
			}
		}
		if t == m.tab {
			parts = append(parts, m.st.tabOn.Render(label))
		} else {
			parts = append(parts, m.st.tabOff.Render(label))
		}
	}
	line := strings.Join(parts, "   ")
	if q := m.filter.Value(); q != "" && !m.filtering {
		line += m.st.warn.Render("   filter: " + trunc(q, 30))
	}
	return trunc(line, m.w)
}

func (m Model) footer() string {
	if m.filtering {
		return trunc(m.filter.View(), m.w)
	}
	if m.toast != "" {
		st := m.st.ok
		if m.toastBad {
			st = m.st.danger
		}
		return trunc(st.Render(m.toast), m.w)
	}
	type kv struct{ k, v string }
	var keys []kv
	switch {
	case m.modal == modalConfirm:
		return trunc(m.st.key.Render("y")+m.st.help.Render(" apply")+m.st.faint.Render(" · ")+m.st.key.Render("n/esc")+m.st.help.Render(" cancel, nothing is changed"), m.w)
	case m.modal == modalEdit:
		return trunc(m.st.key.Render("enter")+m.st.help.Render(" preview")+m.st.faint.Render(" · ")+m.st.key.Render("esc")+m.st.help.Render(" cancel"), m.w)
	case m.help:
		return trunc(m.st.key.Render("?/esc")+m.st.help.Render(" close help"), m.w)
	case m.chat.focus:
		stop := " close"
		if m.chat.busy {
			stop = " stop answer"
		}
		return trunc(m.st.key.Render("enter")+m.st.help.Render(" ask")+m.st.faint.Render(" · ")+
			m.st.key.Render("PgUp/PgDn")+m.st.help.Render(" scroll")+m.st.faint.Render(" · ")+
			m.st.key.Render("esc")+m.st.help.Render(stop)+m.st.faint.Render(" · ")+
			m.st.key.Render("ctrl+l")+m.st.help.Render(" clear chat"), m.w)
	}
	switch m.tab {
	case tabFlags:
		keys = []kv{{"j/k", "move"}, {"h/l", "env"}, {"space", "toggle"}, {"e", "edit value"}, {"/", "filter"}}
	case tabDiff:
		keys = []kv{{"j/k", "move"}, {"a/b", "pick envs"}, {"s", "swap"}, {"p", "promote A→B"}, {"/", "filter"}}
	case tabStale:
		keys = []kv{{"j/k", "move"}, {"R", "remove from code"}, {"x", "archive"}, {"/", "filter"}}
	case tabExp:
		switch {
		case m.live != nil && !m.live.stopped:
			keys = []kv{{"L", "stop shoppers"}, {"+/-", "rollout"}, {"[/]", "speed"}, {"R", "ask Flagsmith for results"}, {"j/k", "move"}}
		default:
			keys = []kv{{"L", "live shoppers"}, {"+/-", "rollout"}, {"j/k", "move"}}
		}
	case tabChanges:
		keys = []kv{{"j/k", "move"}, {"u", "undo"}}
	}
	if m.opt.Agent != nil {
		keys = append(keys, kv{"c", "ask " + m.opt.Agent.Name()})
	}
	if !m.wide() {
		keys = append(keys, kv{"enter", "details"})
	}
	keys = append(keys, kv{"1-5", "tabs"}, kv{"r", "refresh"}, kv{"?", "help"}, kv{"q", "quit"})
	var b strings.Builder
	used := 0
	for i, x := range keys {
		chunk := m.st.key.Render(x.k) + " " + m.st.help.Render(x.v)
		w := lipgloss.Width(chunk) + 3
		if used+w > m.w && i > 0 {
			break
		}
		if i > 0 {
			b.WriteString(m.st.faint.Render(" · "))
		}
		b.WriteString(chunk)
		used += w
	}
	return trunc(b.String(), m.w)
}

// ---------- body ----------

func (m Model) body() string {
	h := m.bodyHeight()
	if m.help {
		return fit(m.helpView(), m.w, h)
	}
	if m.modal != modalNone {
		box := m.modalView(false)
		if lipgloss.Height(box) > h {
			box = m.modalView(true) // short terminal: drop padding and spacer lines
		}
		return fit(lipgloss.Place(m.w, h, lipgloss.Center, lipgloss.Center, box), m.w, h)
	}
	if m.snap == nil {
		var msg string
		if m.err != nil {
			msg = m.st.danger.Render("Could not load flags") + "\n\n" + m.st.muted.Render(wrap(m.err.Error(), min(70, m.w-4))) +
				"\n\n" + m.st.muted.Render("Check FLAGSMITH_API_URL / FLAGSMITH_API_KEY, then press ") + m.st.key.Render("r") + m.st.muted.Render(" to retry.")
		} else {
			if sp := m.splash(m.w, h); sp != "" {
				return fit(sp, m.w, h)
			}
			msg = m.st.muted.Render("Loading flags from " + m.opt.Backend.Target() + "…")
		}
		return fit(lipgloss.Place(m.w, h, lipgloss.Center, lipgloss.Center, msg), m.w, h)
	}
	if m.tab == tabExp && m.live != nil && !(m.detail && !m.wide()) {
		return m.liveBody(m.w, h)
	}
	if !m.wide() && m.detail {
		return m.pane(m.w, h)
	}
	if m.wide() {
		dw := m.paneWidth()
		tw := m.w - dw - 3
		left := fit(m.table(tw), tw, h)
		right := m.pane(dw, h)
		sep := strings.TrimRight(strings.Repeat(m.st.faint.Render("│")+"\n", h), "\n")
		return lipgloss.JoinHorizontal(lipgloss.Top, left, " ", sep, " ", right)
	}
	return fit(m.table(m.w), m.w, h)
}

// seg is one table cell. When a row is selected the whole row gets the
// selection style, except a "hot" cell (the focused environment).
type seg struct {
	s   string
	st  lipgloss.Style
	hot bool
}

func (m Model) row(segs []seg, selected bool, width int) string {
	var b strings.Builder
	for _, s := range segs {
		switch {
		case selected && s.hot:
			b.WriteString(m.st.selEnv.Render(s.s))
		case selected:
			b.WriteString(m.st.sel.Render(s.s))
		default:
			b.WriteString(s.st.Render(s.s))
		}
	}
	line := b.String()
	if w := lipgloss.Width(line); w < width {
		pad := strings.Repeat(" ", width-w)
		if selected {
			pad = m.st.sel.Render(pad)
		}
		line += pad
	}
	return trunc(line, width)
}

func (m Model) visibleRange(t tab) (int, int) {
	n := m.rowCount(t)
	h := m.tableHeight()
	off := clamp(m.offset[t], 0, max(0, n-h))
	return off, min(n, off+h)
}

func (m Model) emptyState(width int, msg string) string {
	return lipgloss.Place(width, m.tableHeight(), lipgloss.Center, lipgloss.Center, m.st.muted.Render(wrap(msg, max(4, width-2))))
}

func (m Model) table(width int) string {
	switch m.tab {
	case tabFlags:
		return m.flagsTable(width)
	case tabDiff:
		return m.diffTable(width)
	case tabStale:
		return m.staleTable(width)
	case tabExp:
		return m.expTable(width)
	case tabChanges:
		return m.changesTable(width)
	}
	return ""
}

func (m Model) envCols(width int) []int {
	n := len(m.snap.Envs)
	if n == 0 {
		return nil
	}
	if width < narrowEnv || 2+16+n*envColW+11 > width {
		return []int{m.envCol}
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	return idx
}

func (m Model) stateCell(st core.State, ok bool) (string, lipgloss.Style) {
	switch {
	case !ok:
		return "-", m.st.faint
	case st.Enabled:
		return "● on", m.st.on
	default:
		return "○ off", m.st.off
	}
}

func (m Model) flagsTable(width int) string {
	cols := m.envCols(width)
	tagW := 0
	if width >= 90 {
		tagW = 14
	}
	ageW := 5
	nameW := max(8, width-2-len(cols)*envColW-tagW-ageW-1)
	single := len(cols) == 1 && len(m.snap.Envs) > 1

	var hdr strings.Builder
	hdr.WriteString(m.st.head.Render(pad("  NAME", nameW+2)))
	for _, ci := range cols {
		name := envShort(m.snap.Envs[ci].Name, envColW-1)
		if single {
			name = "‹" + envShort(m.snap.Envs[ci].Name, envColW-3) + "›"
		}
		st := m.st.head
		if ci == m.envCol {
			st = m.st.accent.Underline(true)
		}
		hdr.WriteString(st.Render(name) + strings.Repeat(" ", max(0, envColW-lipgloss.Width(name))))
	}
	if tagW > 0 {
		hdr.WriteString(m.st.head.Render(pad("TAGS", tagW)))
	}
	hdr.WriteString(m.st.head.Render(pad(" AGE", ageW+1)))
	lines := []string{trunc(hdr.String(), width)}

	if len(m.flagRows) == 0 {
		msg := "No flags in this project yet. Create one in Flagsmith, then press r."
		if m.filter.Value() != "" {
			msg = "No flags match “" + m.filter.Value() + "”. Press esc to clear the filter."
		}
		return lines[0] + "\n" + m.emptyState(width, msg)
	}
	lo, hi := m.visibleRange(tabFlags)
	now := m.opt.Now()
	for i := lo; i < hi; i++ {
		f := m.flagRows[i]
		sel := i == m.cursor[tabFlags]
		mark := "  "
		if sel {
			mark = "▸ "
		}
		name := f.Name
		if f.Type == "MULTIVARIATE" {
			name += " ⧉"
		}
		segs := []seg{{mark, m.st.accent, false}, {pad(trunc(name, nameW-1), nameW), m.st.app, false}}
		for _, ci := range cols {
			st, ok := f.States[m.snap.Envs[ci].Key]
			txt, sty := m.stateCell(st, ok)
			if m.flashing(f.Name, m.snap.Envs[ci].Key) {
				sty = m.st.flash // just changed: light up for a moment
			}
			segs = append(segs, seg{pad(txt, envColW), sty, ci == m.envCol})
		}
		if tagW > 0 {
			segs = append(segs, seg{pad(trunc(strings.Join(f.Tags, ","), tagW-1), tagW), m.st.muted, false})
		}
		segs = append(segs, seg{pad(" "+core.Age(now, f.Created), ageW+1), m.st.faint, false})
		lines = append(lines, m.row(segs, sel, width))
	}
	return strings.Join(lines, "\n")
}

func (m Model) diffTable(width int) string {
	if len(m.snap.Envs) < 2 {
		return m.emptyState(width, "Diff needs at least two environments.")
	}
	a, b := m.snap.Envs[m.envA], m.snap.Envs[m.envB]
	title := m.st.accent.Render(a.Name) + m.st.muted.Render("  →  ") + m.st.accent.Render(b.Name)
	if b.IsProd() {
		title += m.st.warn.Render("  (production)")
	}
	cw := clamp((width-30)/3, 10, 26)
	kindW := 9
	nameW := max(8, width-2-2*cw-kindW)
	hdr := m.st.head.Render(pad("  FLAG", nameW+2) + pad(envShort(a.Name, cw-1), cw) + pad(envShort(b.Name, cw-1), cw) + pad("CHANGE", kindW))
	summary := m.st.muted.Render(fmt.Sprintf("   %d of %d flags differ", len(m.diffRows), len(m.snap.Flags)))
	if strip, ok := m.rolloutStrip(width - lipgloss.Width(summary)); ok {
		title = strip
	}
	lines := []string{trunc(title+summary, width)}
	if len(m.diffRows) == 0 {
		return lines[0] + "\n" + lipgloss.Place(width, m.tableHeight()-1, lipgloss.Center, lipgloss.Center,
			m.st.ok.Render("✓ in sync")+m.st.muted.Render(" — "+a.Name+" and "+b.Name+" match for every flag."))
	}
	lines = append(lines, trunc(hdr, width))
	lo, hi := m.visibleRange(tabDiff)
	hi = min(hi, lo+max(1, m.tableHeight()-1))
	for i := lo; i < hi; i++ {
		r := m.diffRows[i]
		sel := i == m.cursor[tabDiff]
		mark := "  "
		if sel {
			mark = "▸ "
		}
		at, ast := m.diffCell(r.A, cw)
		bt, bst := m.diffCell(r.B, cw)
		segs := []seg{{mark, m.st.accent, false}, {pad(trunc(r.Flag, nameW-1), nameW), m.st.app, false},
			{pad(at, cw), ast, false}, {pad(bt, cw), bst, false}, {pad(string(r.Kind), kindW), m.st.warn, false}}
		lines = append(lines, m.row(segs, sel, width))
	}
	return strings.Join(lines, "\n")
}

// rolloutStrip draws every environment in order with the number of flags
// that differ between neighbours: Development ──8──▶ Staging ──13──▶ Prod.
// The two environments being compared are highlighted. It returns false
// when it doesn't fit in width.
func (m Model) rolloutStrip(width int) (string, bool) {
	envs := m.snap.Envs
	if len(envs) < 2 || len(m.cache.pairs) != len(envs)-1 {
		return "", false
	}
	build := func(short bool) string {
		var b strings.Builder
		for i, e := range envs {
			name := e.Name
			if short {
				name = envShort(e.Name, 10)
			}
			st := m.st.muted
			if i == m.envA || i == m.envB {
				st = m.st.accent
			}
			b.WriteString(st.Render(name))
			if i+1 < len(envs) {
				n := m.cache.pairs[i]
				arrow := m.st.faint
				switch {
				case (i == m.envA && i+1 == m.envB) || (i == m.envB && i+1 == m.envA):
					arrow = m.st.accent
				case n == 0:
					arrow = m.st.on
				}
				label := fmt.Sprint(n)
				if n == 0 {
					label = "✓"
				}
				b.WriteString(arrow.Render(" ──" + label + "──▶ "))
			}
		}
		return b.String()
	}
	if s := build(false); lipgloss.Width(s) <= width {
		return s, true
	}
	if s := build(true); lipgloss.Width(s) <= width {
		return s, true
	}
	return "", false
}

func (m Model) diffCell(s *core.State, w int) (string, lipgloss.Style) {
	if s == nil {
		return "-", m.st.faint
	}
	txt, st := m.stateCell(*s, true)
	if s.Value != "" {
		txt += " " + s.Value
	}
	return trunc(txt, w-1), st
}

func (m Model) staleTable(width int) string {
	scoreW, idleW := 10, 6
	nameW := clamp(width/3, 12, 34)
	whyW := max(6, width-2-nameW-scoreW-idleW)
	hdr := m.st.head.Render(pad("  FLAG", nameW+2) + pad("SCORE", scoreW) + pad("IDLE", idleW) + pad("WHY", whyW))
	lines := []string{trunc(hdr, width)}
	if len(m.staleRows) == 0 {
		return lines[0] + "\n" + m.emptyState(width, "✓ No stale flags. Nothing is fully rolled out, dead, or idle.")
	}
	lo, hi := m.visibleRange(tabStale)
	for i := lo; i < hi; i++ {
		r := m.staleRows[i]
		sel := i == m.cursor[tabStale]
		mark := "  "
		if sel {
			mark = "▸ "
		}
		bar := scoreBar(r.Score)
		segs := []seg{{mark, m.st.accent, false}, {pad(trunc(r.Flag, nameW-1), nameW), m.st.app, false},
			{pad(bar, scoreW), m.scoreStyle(r.Score), false}, {pad(fmt.Sprintf("%dd", r.IdleDays), idleW), m.st.faint, false},
			{pad(trunc(reasonText(r.Reasons), whyW), whyW), m.st.muted, false}}
		lines = append(lines, m.row(segs, sel, width))
	}
	return strings.Join(lines, "\n")
}

func (m Model) scoreStyle(s int) lipgloss.Style {
	switch {
	case s >= 60:
		return m.st.on
	case s >= 35:
		return m.st.warn
	}
	return m.st.muted
}

func scoreBar(score int) string {
	n := (score + 10) / 20
	return strings.Repeat("■", n) + strings.Repeat("□", 5-n) + fmt.Sprintf(" %d", score)
}

var reasonLabels = map[string]string{
	core.ReasonFullyOn:    "on everywhere",
	core.ReasonFullyOff:   "off everywhere",
	core.ReasonUnchanged:  "no changes",
	core.ReasonNoCodeRefs: "unused in code",
}

func reasonText(rs []string) string {
	var out []string
	for _, r := range rs {
		if l, ok := reasonLabels[r]; ok {
			out = append(out, l)
		} else {
			out = append(out, r)
		}
	}
	return strings.Join(out, " · ")
}

func (m Model) expTable(width int) string {
	if !m.expLoaded {
		return m.emptyState(width, "Loading experiments…")
	}
	if m.expErr != nil {
		return m.emptyState(width, "Experiments unavailable: "+short(m.expErr))
	}
	if len(m.exps) == 0 {
		return m.emptyState(width, "No experiments yet. Create one in Flagsmith → Experiments, or run: flagtop experiment new --help")
	}
	stW, envW := 11, 12
	nameW := clamp(width/3, 12, 30)
	leadW := max(8, width-2-nameW-stW-envW)
	lines := []string{trunc(m.st.head.Render(pad("  EXPERIMENT", nameW+2)+pad("STATUS", stW)+pad("ENV", envW)+pad("LEADER", leadW)), width)}
	lo, hi := m.visibleRange(tabExp)
	for i := lo; i < hi; i++ {
		x := m.exps[i]
		sel := i == m.cursor[tabExp]
		mark := "  "
		if sel {
			mark = "▸ "
		}
		lead, lst := "no data yet", m.st.faint
		if v, ok := leader(x); ok {
			lead = fmt.Sprintf("%s  %.0f%% to win", v.Name, v.WinProbability*100)
			lst = m.st.on
			if v.WinProbability < 0.95 {
				lst = m.st.warn
			}
		}
		segs := []seg{{mark, m.st.accent, false}, {pad(trunc(x.Name, nameW-1), nameW), m.st.app, false},
			{pad(x.Status, stW), m.statusStyle(x.Status), false}, {pad(envShort(x.Env, envW-1), envW), m.st.muted, false},
			{pad(trunc(lead, leadW), leadW), lst, false}}
		lines = append(lines, m.row(segs, sel, width))
	}
	return strings.Join(lines, "\n")
}

func (m Model) statusStyle(s string) lipgloss.Style {
	switch s {
	case "running":
		return m.st.on
	case "paused":
		return m.st.warn
	}
	return m.st.muted
}

func leader(x core.Experiment) (core.VariantResult, bool) {
	best, ok := core.VariantResult{}, false
	for _, v := range x.Variants {
		if v.WinProbability >= 0 && (!ok || v.WinProbability > best.WinProbability) {
			best, ok = v, true
		}
	}
	return best, ok
}

// ---------- detail pane ----------

func (m Model) detailView(width int) string {
	if m.tab == tabExp {
		return m.expDetail(width)
	}
	f, ok := m.selectedFlag()
	if !ok {
		return m.st.faint.Render("Nothing selected.")
	}
	now := m.opt.Now()
	var b []string
	b = append(b, m.st.title.Render(trunc(f.Name, width)))
	if f.Description != "" {
		b = append(b, m.st.muted.Render(wrap(f.Description, width)))
	}
	meta := strings.ToLower(f.Type)
	if f.Variants > 0 {
		meta += fmt.Sprintf(" · %d variants", f.Variants)
	}
	meta += " · created " + core.Age(now, f.Created) + " ago"
	b = append(b, m.st.faint.Render(trunc(meta, width)))
	if len(f.Tags) > 0 {
		b = append(b, m.st.muted.Render(trunc("tags   "+strings.Join(f.Tags, ", "), width)))
	}
	if len(f.Owners) > 0 {
		b = append(b, m.st.muted.Render(trunc("owners "+strings.Join(f.Owners, ", "), width)))
	}
	b = append(b, "")
	for i, e := range m.snap.Envs {
		st, ok := f.States[e.Key]
		txt, sty := m.stateCell(st, ok)
		label := pad(trunc(e.Name, 13), 14)
		ls := m.st.muted
		if m.tab == tabFlags && i == m.envCol {
			ls = m.st.accent
		}
		line := ls.Render(label) + sty.Render(pad(txt, 6))
		if ok && !st.Updated.IsZero() {
			line += m.st.faint.Render(" changed " + core.Age(now, st.Updated) + " ago")
		}
		b = append(b, trunc(line, width))
		if ok && st.Value != "" {
			b = append(b, m.st.faint.Render(pad("", 14))+m.st.app.Render(trunc("= "+st.Value, width-14)))
		}
		if ok && st.SegmentOverrides > 0 {
			b = append(b, m.st.warn.Render(pad("", 14)+fmt.Sprintf("! %d segment override(s)", st.SegmentOverrides)))
		}
	}
	if m.tab == tabChanges {
		b = append(b, m.changeDetail(width)...)
	}
	if m.tab == tabStale {
		for _, r := range m.staleRows {
			if r.Flag == f.Name {
				b = append(b, "", m.st.title.Render("Why it looks stale"))
				for _, rs := range r.Reasons {
					b = append(b, m.st.muted.Render("• "+reasonText([]string{rs})))
				}
				b = append(b, m.st.accent.Render(wrap("→ "+r.Suggestion, width)))
			}
		}
	}
	if sc := m.opt.Scan; sc != nil {
		refs := sc.RefsFor(f.Name)
		b = append(b, "", m.st.title.Render(fmt.Sprintf("Code references (%d)", len(refs))))
		if len(refs) == 0 {
			b = append(b, m.st.faint.Render("none found in "+trunc(m.opt.ScanRoot, width-14)))
		}
		for i, r := range refs {
			if i == 6 {
				b = append(b, m.st.faint.Render(fmt.Sprintf("… %d more", len(refs)-6)))
				break
			}
			b = append(b, m.st.muted.Render(trunc(fmt.Sprintf("%s:%d", r.File, r.Line), width)))
		}
	}
	return strings.Join(b, "\n")
}

func (m Model) expDetail(width int) string {
	if m.cursor[tabExp] >= len(m.exps) {
		return m.st.faint.Render("No experiment selected.")
	}
	x := m.exps[m.cursor[tabExp]]
	b := []string{m.st.title.Render(trunc(x.Name, width)),
		m.st.muted.Render(trunc("flag "+x.Flag+" · "+x.Env, width))}
	if x.Metric != "" {
		b = append(b, m.st.muted.Render(trunc("metric "+x.Metric, width)))
	}
	if x.Rollout >= 0 && x.Status == "running" {
		b = append(b, m.st.muted.Render(trunc(fmt.Sprintf("rollout %g%% of identities enrolled", x.Rollout), width)))
	}
	if x.Hypothesis != "" {
		b = append(b, m.st.faint.Render(wrap(x.Hypothesis, width)))
	}
	if x.Status == "running" {
		b = append(b, "", m.st.key.Render("L")+m.st.help.Render(" send live shoppers · ")+m.st.key.Render("+/-")+m.st.help.Render(" change rollout"))
	}
	b = append(b, "")
	if len(x.Variants) == 0 {
		b = append(b, m.st.faint.Render(wrap("No results yet. Results appear once the app sends exposure and conversion events.", width)))
		return strings.Join(b, "\n")
	}
	barW := max(6, width-24)
	for _, v := range x.Variants {
		rate := 0.0
		if v.Exposures > 0 {
			rate = float64(v.Conversions) / float64(v.Exposures) * 100
		}
		b = append(b, m.st.app.Render(trunc(v.Name, width)))
		if v.WinProbability >= 0 {
			n := int(v.WinProbability*float64(barW) + 0.5)
			st := m.st.muted
			if v.WinProbability >= 0.95 {
				st = m.st.on
			}
			b = append(b, st.Render(strings.Repeat("█", n))+m.st.faint.Render(strings.Repeat("░", barW-n))+m.st.app.Render(fmt.Sprintf(" %3.0f%% win", v.WinProbability*100)))
		}
		b = append(b, m.st.faint.Render(fmt.Sprintf("%d users · %d conversions · %.1f%%", v.Exposures, v.Conversions, rate)), "")
	}
	if v, ok := leader(x); ok {
		if v.WinProbability >= 0.95 {
			b = append(b, m.st.ok.Render(wrap(fmt.Sprintf("✓ %s is the winner (%.0f%%). Roll it out with the same flag.", v.Name, v.WinProbability*100), width)))
		} else {
			b = append(b, m.st.warn.Render(wrap(fmt.Sprintf("No clear winner yet: %s leads at %.0f%%. Keep it running until one variant reaches 95%%.", v.Name, v.WinProbability*100), width)))
		}
	}
	return strings.Join(b, "\n")
}

// ---------- overlays ----------

func (m Model) modalView(compact bool) string {
	if m.modal == modalPicker {
		return m.pickerView()
	}
	boxW := min(64, m.w-2)
	inner := boxW - 6
	gap := ""
	if compact {
		inner = boxW - 2
	}
	if m.modal == modalEdit {
		body := []string{m.st.title.Render(trunc("Edit value · "+m.editFlag, inner)),
			m.st.muted.Render(trunc("environment "+m.editEnv, inner)), gap, trunc(m.edit.View(), inner), gap,
			m.st.key.Render("enter") + m.st.help.Render(" preview · ") + m.st.key.Render("esc") + m.st.help.Render(" cancel")}
		return m.boxStyle(m.st.modal, compact).Width(boxW).Render(joinNonGap(body, compact))
	}
	p := m.pend
	if p == nil {
		return ""
	}
	body := []string{m.st.title.Render(trunc(p.title, inner)), gap}
	for _, l := range p.lines {
		if compact {
			body = append(body, m.st.app.Render(trunc(l, inner)))
		} else {
			body = append(body, m.st.app.Render(wrap(l, inner)))
		}
	}
	style := m.st.modal
	if p.prod {
		style = m.st.modalDanger
		body = append(body, gap, m.st.danger.Render(trunc("⚠ This changes production for real users.", inner)))
	}
	body = append(body, gap, m.st.key.Render("y")+m.st.help.Render(" apply   ")+m.st.key.Render("n")+m.st.help.Render(" cancel"))
	return m.boxStyle(style, compact).Width(boxW).Render(joinNonGap(body, compact))
}

func (m Model) boxStyle(st lipgloss.Style, compact bool) lipgloss.Style {
	if compact {
		return st.Padding(0, 1)
	}
	return st
}

// joinNonGap joins lines; in compact mode empty spacer lines are dropped.
func joinNonGap(lines []string, compact bool) string {
	if !compact {
		return strings.Join(lines, "\n")
	}
	var out []string
	for _, l := range lines {
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func (m Model) helpView() string {
	sec := func(t string, rows ...[2]string) string {
		out := []string{m.st.accent.Render(t)}
		for _, r := range rows {
			out = append(out, "  "+m.st.key.Render(pad(r[0], 12))+m.st.app.Render(r[1]))
		}
		return strings.Join(out, "\n")
	}
	parts := []string{
		m.st.title.Render("flagtop — keyboard reference") + m.st.muted.Render("   (? or esc to close)"), "",
		sec("Everywhere", [2]string{"1 2 3 4", "Flags · Diff · Stale · Experiments"}, [2]string{"tab", "next tab"},
			[2]string{"j k ↑ ↓", "move"}, [2]string{"g G", "top / bottom"}, [2]string{"ctrl+d/u", "half page"},
			[2]string{"/", "filter (name, tag:x, on:prod, off:dev)"}, [2]string{"r", "refresh now"}, [2]string{"P", "switch project"}, [2]string{"esc", "menu (resume · help · quit)"}, [2]string{"q", "quit"}),
		"",
		sec("Flags", [2]string{"h l ← →", "pick environment"}, [2]string{"space", "toggle in that environment"}, [2]string{"e", "edit value"}),
		"",
		sec("Diff", [2]string{"a b", "change env A / B"}, [2]string{"s", "swap A and B"}, [2]string{"p", "promote: copy A's state to B"}),
		"",
		sec("Stale", [2]string{"R", "remove flag from code (with Claude)"}, [2]string{"x", "archive flag"}),
		"",
		sec("Experiments", [2]string{"L", "send live shoppers (simulated) to the experiment"}, [2]string{"+ -", "change how many identities are enrolled"},
			[2]string{"[ ]", "fewer / more shoppers per second"}, [2]string{"R", "ask Flagsmith to compute results now"}),
		"",
		sec("Changes", [2]string{"u", "undo the selected change (with preview)"}),
		"",
		sec("Ask (Claude Code / Codex)", [2]string{"c", "type a question about what is on screen"}, [2]string{"enter", "send"},
			[2]string{"esc", "stop the answer / leave the box"}, [2]string{"PgUp PgDn", "scroll the answer (or mouse wheel)"},
			[2]string{"ctrl+l", "clear the chat"}),
		"",
		m.st.muted.Render("Every change shows a preview first. Nothing is written until you press y."),
		m.st.muted.Render("Agents: run `flagtop --help` for the JSON commands behind every screen."),
	}
	return strings.Join(parts, "\n")
}

// ---------- helpers ----------

// clean replaces control characters that would break a one-line cell
// (newlines, tabs, carriage returns) while keeping ANSI escapes intact.
func clean(s string) string {
	if !strings.ContainsAny(s, "\n\r\t\v\f\x00\x07\x08") {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r':
			return '⏎'
		case '\t', '\v', '\f':
			return ' '
		case 0, 7, 8:
			return -1
		}
		return r
	}, s)
}

func trunc(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = clean(s)
	if lipgloss.Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

func pad(s string, w int) string {
	s = clean(s)
	if n := lipgloss.Width(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return trunc(s, w)
}

// fit forces a block to exactly w×h cells: truncates long lines, pads short
// ones and adds or drops lines. This keeps the frame from ever overflowing.
func fit(s string, w, h int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		lines[i] = pad(trunc(l, w), w)
	}
	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", w))
	}
	return strings.Join(lines, "\n")
}

func wrap(s string, w int) string {
	if w < 4 {
		return trunc(s, w)
	}
	return lipgloss.NewStyle().Width(w).Render(strings.ReplaceAll(clean(s), "⏎", " "))
}

func joinLR(l, r string, w int) string {
	lw, rw := lipgloss.Width(l), lipgloss.Width(r)
	if lw+rw+1 > w {
		if lw >= w {
			return trunc(l, w)
		}
		return l + " " + trunc(r, w-lw-1)
	}
	return l + strings.Repeat(" ", w-lw-rw) + r
}

func envShort(name string, w int) string {
	switch strings.ToLower(name) {
	case "development":
		name = "Dev"
	case "staging":
		name = "Staging"
	case "production":
		name = "Prod"
	}
	return trunc(name, w)
}
