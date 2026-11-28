package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/mrwhats-it/flagtop/internal/backend"
)

// Project picker (P): every project the API key can see.

type projectsMsg struct {
	list []backend.Project
	err  error
}

func (m Model) loadProjects() tea.Cmd {
	ps, ok := m.opt.Backend.(backend.ProjectSwitcher)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		l, err := ps.Projects(ctx)
		return projectsMsg{l, err}
	}
}

func (m Model) pickerKey(s string) (tea.Model, tea.Cmd) {
	n := len(m.projects)
	switch s {
	case "esc", "q", "P":
		m.modal = modalNone
	case "j", "down", "tab":
		if n > 0 {
			m.pickSel = (m.pickSel + 1) % n
		}
	case "k", "up", "shift+tab":
		if n > 0 {
			m.pickSel = (m.pickSel + n - 1) % n
		}
	case "enter":
		if n == 0 {
			m.modal = modalNone
			return m, nil
		}
		p := m.projects[m.pickSel]
		m.modal = modalNone
		if m.snap != nil && p.Name == m.snap.Project {
			return m, nil
		}
		m.opt.Backend.(backend.ProjectSwitcher).UseProject(p)
		// fresh start for the new project
		m.snap, m.cached, m.expLoaded, m.exps = nil, false, false, nil
		m.selName, m.cursor, m.offset = [numTabs]string{}, [numTabs]int{}, [numTabs]int{}
		m.envCol, m.envA, m.envB = 0, 0, 1
		m.chat.session = ""
		m.history, m.historyLoaded, m.flash = nil, false, nil
		m.loading = true
		note := "switched to " + p.Name
		if m.opt.OnProject != nil {
			if extra := m.opt.OnProject(p); extra != "" {
				note += " · " + extra
			}
		}
		return m, tea.Batch(m.load(), m.setToast("✓ "+note, false))
	}
	return m, nil
}

func (m Model) pickerView() string {
	boxW := min(56, m.w-2)
	inner := boxW - 6
	lines := []string{m.st.title.Render("Switch project"), ""}
	switch {
	case m.pickLoading:
		lines = append(lines, m.st.muted.Render("loading projects…"))
	case m.pickErr != nil:
		lines = append(lines, m.st.danger.Render(trunc("✕ "+short(m.pickErr), inner)))
	case len(m.projects) == 0:
		lines = append(lines, m.st.muted.Render("this API key sees no projects"))
	default:
		cur := ""
		if m.snap != nil {
			cur = m.snap.Project
		}
		top := clamp(m.pickSel-6, 0, max(0, len(m.projects)-12))
		for i := top; i < min(len(m.projects), top+12); i++ {
			p := m.projects[i]
			mark, st := "  ", m.st.app
			if i == m.pickSel {
				mark, st = "▸ ", m.st.accent
			}
			name := p.Name
			if name == cur {
				name += "  (current)"
			}
			lines = append(lines, st.Render(trunc(mark+name, inner)))
		}
	}
	if !m.pickLoading && m.pickErr == nil && len(m.projects) == 1 {
		lines = append(lines, "", m.st.faint.Render(wrap("This API key can see only this project. A project in another organisation needs that organisation's API key (flagtop init).", inner)))
	}
	lines = append(lines, "", m.st.key.Render("enter")+m.st.help.Render(" open · ")+m.st.key.Render("esc")+m.st.help.Render(" cancel"))
	return m.st.modal.Width(boxW).Render(strings.Join(lines, "\n"))
}
