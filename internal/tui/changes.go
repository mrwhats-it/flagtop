package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
)

// Changes tab: every change flagtop has seen between loads, newest first,
// with undo. Changes made anywhere show up (flagtop, the Flagsmith website,
// an assistant), because each load is compared with the previous one.

const (
	maxHistory = 500
	flashFor   = 2 * time.Second
)

type flashClearMsg struct{}

// recordChanges compares a new load with the previous one.
func (m *Model) recordChanges(prev, next *core.Snapshot) tea.Cmd {
	if !m.historyLoaded && next != nil {
		m.historyLoaded = true
		if m.opt.HistoryFor != nil {
			m.history = m.opt.HistoryFor(next.Project)
		}
	}
	ch := core.Changes(prev, next, m.opt.Now())
	if len(ch) == 0 {
		return nil
	}
	atTop := m.cursor[tabChanges] == 0 // following the newest change
	m.history = append(append([]core.Change(nil), ch...), m.history...)
	if len(m.history) > maxHistory {
		m.history = m.history[:maxHistory]
	}
	if m.opt.OnChanges != nil {
		m.opt.OnChanges(next.Project, ch)
	}
	// light up the cells that just changed
	if m.flash == nil {
		m.flash = map[string]time.Time{}
	}
	until := m.opt.Now().Add(flashFor)
	for _, c := range ch {
		if e, ok := next.Env(c.Env); ok {
			m.flash[c.Flag+"\x00"+e.Key] = until
		}
		m.flash[c.Flag+"\x00"] = until
	}
	if atTop {
		m.cursor[tabChanges], m.selName[tabChanges] = 0, m.rowName(tabChanges, 0)
	} else {
		m.cursor[tabChanges] += len(ch) // keep the same entry selected
		m.selName[tabChanges] = m.rowName(tabChanges, m.cursor[tabChanges])
	}
	return tea.Tick(flashFor+50*time.Millisecond, func(time.Time) tea.Msg { return flashClearMsg{} })
}

func (m Model) flashing(flag, envKey string) bool {
	t, ok := m.flash[flag+"\x00"+envKey]
	return ok && m.opt.Now().Before(t)
}

func (m *Model) pruneFlash() {
	now := m.opt.Now()
	for k, t := range m.flash {
		if !now.Before(t) {
			delete(m.flash, k)
		}
	}
}

func changeText(c core.Change) string {
	switch c.Kind {
	case core.ChangeEnabled:
		return c.From + " → " + c.To
	case core.ChangeValue:
		return quoteVal(c.From) + " → " + quoteVal(c.To)
	case core.ChangeCreated:
		return "new flag"
	case core.ChangeRemoved:
		return "archived or deleted"
	}
	return c.Kind
}

func (m Model) changesTable(width int) string {
	agoW, envW := 6, 12
	nameW := clamp(width/3, 12, 32)
	whatW := max(8, width-2-agoW-nameW-envW)
	lines := []string{trunc(m.st.head.Render(pad("  WHEN", agoW+2)+pad("FLAG", nameW)+pad("ENV", envW)+pad("CHANGE", whatW)), width)}
	if len(m.history) == 0 {
		return lines[0] + "\n" + m.emptyState(width, "No changes seen yet. flagtop records every change it notices between refreshes: made here, on the Flagsmith website or by an assistant.")
	}
	lo, hi := m.visibleRange(tabChanges)
	now := m.opt.Now()
	for i := lo; i < hi; i++ {
		c := m.history[i]
		sel := i == m.cursor[tabChanges]
		mark := "  "
		if sel {
			mark = "▸ "
		}
		st := m.st.app
		if c.Kind == core.ChangeEnabled && c.To == "on" {
			st = m.st.on
		} else if c.Kind == core.ChangeEnabled {
			st = m.st.off
		}
		segs := []seg{{mark, m.st.accent, false}, {pad(core.Age(now, c.Time), agoW), m.st.faint, false},
			{pad(trunc(c.Flag, nameW-1), nameW), m.st.app, false}, {pad(envShort(c.Env, envW-1), envW), m.st.muted, false},
			{pad(trunc(changeText(c), whatW), whatW), st, false}}
		lines = append(lines, m.row(segs, sel, width))
	}
	return strings.Join(lines, "\n")
}

func (m Model) changeDetail(width int) []string {
	if m.cursor[tabChanges] >= len(m.history) {
		return nil
	}
	c := m.history[m.cursor[tabChanges]]
	out := []string{"", m.st.title.Render("This change")}
	where := c.Env
	if where == "" {
		where = "all environments"
	}
	out = append(out, m.st.muted.Render(trunc(c.Time.Local().Format("Mon 15:04:05")+" · "+where, width)),
		m.st.app.Render(wrap(changeText(c), width)))
	if c.Undoable() {
		out = append(out, m.st.accent.Render("u undo: put "+trunc(c.From, 20)+" back"))
	} else {
		out = append(out, m.st.faint.Render(wrap("flagtop can't undo this one; restore it on the Flagsmith website.", width)))
	}
	return out
}

func (m Model) planUndo() (tea.Model, tea.Cmd) {
	if m.cursor[tabChanges] >= len(m.history) || m.snap == nil {
		return m, nil
	}
	c := m.history[m.cursor[tabChanges]]
	if !c.Undoable() {
		return m, m.setToast("can't undo "+c.Kind+" changes from flagtop", true)
	}
	e, ok := m.snap.Env(c.Env)
	f, ok2 := m.snap.Flag(c.Flag)
	if !ok || !ok2 {
		return m, m.setToast(c.Flag+" or "+c.Env+" no longer exists", true)
	}
	cur := f.States[e.Key]
	ch := backend.Change{Flag: c.Flag, Env: e.Name}
	var line string
	if c.Kind == core.ChangeEnabled {
		want := c.From == "on"
		if cur.Enabled == want {
			return m, m.setToast("already "+c.From+": nothing to undo", false)
		}
		ch.Enabled = &want
		line = fmt.Sprintf("enabled      %s → %s", onOff(cur.Enabled), c.From)
	} else {
		if cur.Value == c.From {
			return m, m.setToast("value is already "+quoteVal(c.From)+": nothing to undo", false)
		}
		v := c.From
		ch.Value = &v
		line = "value        " + quoteVal(cur.Value) + " → " + quoteVal(c.From)
	}
	lines := []string{"environment  " + e.Name, line}
	if (c.Kind == core.ChangeEnabled && onOff(cur.Enabled) != c.To) || (c.Kind == core.ChangeValue && cur.Value != c.To) {
		lines = append(lines, "! it has changed again since this change")
	}
	m.pend = &pending{title: "Undo change to " + c.Flag, prod: e.IsProd(), lines: lines, change: &ch}
	m.modal = modalConfirm
	return m, nil
}

// splash is shown while the very first load runs.
func (m Model) splash(width, h int) string {
	cols := m.logoColors()
	var rows []string
	logo := bigText(logoFont, "FLAGTOP", 1)
	if lipgloss.Width(logo[0]) > width-4 || h < len(logo)+3 {
		return ""
	}
	for i, r := range logo {
		rows = append(rows, lipgloss.NewStyle().Foreground(cols[i]).Bold(true).Render(r))
	}
	rows = append(rows, "", m.st.muted.Render("connecting to "+trunc(m.opt.Backend.Target(), width-20)+"…"))
	return lipgloss.Place(width, h, lipgloss.Center, lipgloss.Center, strings.Join(rows, "\n"))
}
