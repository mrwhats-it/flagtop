package tui

import (
	"image/color"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The esc menu: a big FLAGTOP logo with RESUME / HELP / QUIT, drawn over
// the dashboard (in the spirit of btop's menu).

var menuItems = []string{"RESUME", "HELP", "QUIT"}

const menuQuit = 2

// logo font: 5 rows, block characters
var logoFont = map[rune][]string{
	'F': {"████", "█   ", "███ ", "█   ", "█   "},
	'L': {"█   ", "█   ", "█   ", "█   ", "████"},
	'A': {"▄██▄", "█  █", "████", "█  █", "█  █"},
	'G': {"▄███", "█   ", "█ ██", "█  █", "▀██▀"},
	'T': {"█████", "  █  ", "  █  ", "  █  ", "  █  "},
	'O': {"▄██▄", "█  █", "█  █", "█  █", "▀██▀"},
	'P': {"███▄", "█  █", "███▀", "█   ", "█   "},
}

// menu font: 3 rows, thin box-drawing letters ("Calvin S" style)
var thinFont = map[rune][]string{
	'R': {"┬─┐", "├┬┘", "┴└─"},
	'E': {"┌─┐", "├┤ ", "└─┘"},
	'S': {"┌─┐", "└─┐", "└─┘"},
	'U': {"┬ ┬", "│ │", "└─┘"},
	'M': {"┌┬┐", "│││", "┴ ┴"},
	'H': {"┬ ┬", "├─┤", "┴ ┴"},
	'L': {"┬  ", "│  ", "┴─┘"},
	'P': {"┌─┐", "├─┘", "┴  "},
	'Q': {"┌─┐ ", "│─┼┐", "└─┘└"},
	'I': {"┬", "│", "┴"},
	'T': {"┌┬┐", " │ ", " ┴ "},
}

func bigText(font map[rune][]string, s string, gap int) []string {
	rows := len(font['T'])
	out := make([]string, rows)
	for i, r := range s {
		g, ok := font[r]
		if !ok {
			continue
		}
		for row := 0; row < rows; row++ {
			if i > 0 {
				out[row] += strings.Repeat(" ", gap)
			}
			out[row] += g[row]
		}
	}
	return out
}

func (m Model) logoColors() []color.Color {
	ld := lipgloss.LightDark(m.dark)
	c := func(l, d string) color.Color { return ld(lipgloss.Color(l), lipgloss.Color(d)) }
	return []color.Color{c("#8B6CF6", "#D4C8FF"), c("#7653EE", "#B7A3FF"), c("#5F3DDB", "#9A80FF"),
		c("#4B2DB8", "#7C5CF0"), c("#3A2290", "#5E40CC")}
}

// menuBox renders the menu. compact is used when the terminal is too small
// for the big letters.
func (m Model) menuBox(compact bool) string {
	var lines []string
	if compact {
		lines = append(lines, m.st.badge.Render("flagtop"), "")
		for i, it := range menuItems {
			if i == m.menuSel {
				lines = append(lines, m.st.accent.Render("▸ "+it))
			} else {
				lines = append(lines, m.st.muted.Render("  "+it))
			}
		}
	} else {
		cols := m.logoColors()
		for i, row := range bigText(logoFont, "FLAGTOP", 1) {
			lines = append(lines, lipgloss.NewStyle().Foreground(cols[i]).Bold(true).Render(row))
		}
		lines = append(lines, lipgloss.PlaceHorizontal(lipgloss.Width(lines[0]), lipgloss.Right, m.st.faint.Render("feature flags, in your terminal")), "")
		for i, it := range menuItems {
			st := m.st.faint
			if i == m.menuSel {
				st = m.st.accent
			}
			for _, row := range bigText(thinFont, it, 1) {
				lines = append(lines, st.Render(row))
			}
			if i < len(menuItems)-1 {
				lines = append(lines, "")
			}
		}
		lines = append(lines, "", m.st.faint.Render("↑↓ choose · enter select · esc back"))
	}
	w := 0
	for _, l := range lines {
		w = max(w, lipgloss.Width(l))
	}
	for i, l := range lines {
		lines[i] = lipgloss.PlaceHorizontal(w, lipgloss.Center, l)
	}
	return m.st.modal.Padding(1, 3).Render(strings.Join(lines, "\n"))
}

func (m Model) menuKey(s string) (tea.Model, tea.Cmd) {
	switch s {
	case "up", "k", "shift+tab":
		m.menuSel = (m.menuSel + len(menuItems) - 1) % len(menuItems)
	case "down", "j", "tab":
		m.menuSel = (m.menuSel + 1) % len(menuItems)
	case "esc":
		m.menu = false
	case "q":
		m.stopLive()
		m.quitting = true
		return m, tea.Quit
	case "enter", "space", " ":
		m.menu = false
		switch m.menuSel {
		case 1:
			m.help = true
		case menuQuit:
			m.stopLive()
			m.quitting = true
			return m, tea.Quit
		}
	case "r":
		m.menuSel = 0
	case "h", "?":
		m.menuSel = 1
	}
	return m, nil
}

// overlay draws box on top of base, centred. Lines of base outside the box
// stay untouched, so the dashboard remains visible around the menu.
func overlay(base, box string, w, h int) string {
	bl := strings.Split(base, "\n")
	ol := strings.Split(box, "\n")
	bw := 0
	for _, l := range ol {
		bw = max(bw, lipgloss.Width(l))
	}
	x, y := max(0, (w-bw)/2), max(0, (h-len(ol))/2)
	for i, l := range ol {
		row := y + i
		if row >= len(bl) {
			break
		}
		line := bl[row]
		left := ansi.Truncate(line, x, "")
		if lw := lipgloss.Width(left); lw < x {
			left += strings.Repeat(" ", x-lw)
		}
		right := ansi.TruncateLeft(line, x+bw, "")
		l += strings.Repeat(" ", max(0, bw-lipgloss.Width(l)))
		bl[row] = trunc(left+"\x1b[m"+l+"\x1b[m"+right, w)
	}
	return strings.Join(bl, "\n")
}

func (m Model) withMenu(base string) string {
	box := m.menuBox(false)
	if lipgloss.Width(box) > m.w-2 || lipgloss.Height(box) > m.h {
		box = m.menuBox(true)
	}
	if lipgloss.Width(box) > m.w || lipgloss.Height(box) > m.h {
		return base
	}
	return overlay(base, box, m.w, m.h)
}
