package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// styles holds semantic tokens. Colors never carry meaning alone: every
// state also has a symbol or a word (on/off, ▸, !, ✕).
type styles struct {
	app, title, badge, muted, faint, accent lipgloss.Style
	on, off, warn, danger, ok               lipgloss.Style
	tabOn, tabOff, head, sel, selEnv        lipgloss.Style
	modal, modalDanger, key, help           lipgloss.Style
	flash, suggest                          lipgloss.Style
}

func newStyles(dark bool) styles {
	ld := lipgloss.LightDark(dark)
	c := func(light, dark string) color.Color { return ld(lipgloss.Color(light), lipgloss.Color(dark)) }
	accent := c("#5A3FD0", "#9D85FF")
	green := c("#0A7F3F", "#4ADE80")
	amber := c("#9A5B00", "#FBBF24")
	red := c("#B42318", "#F87171")
	muted := c("#5F6670", "#9AA3AE")
	faint := c("#8A919A", "#5C636B")
	selBg := c("#E8E3FF", "#2D2650")
	fg := c("#1A1C1E", "#E6E8EA")

	return styles{
		app:    lipgloss.NewStyle().Foreground(fg),
		title:  lipgloss.NewStyle().Bold(true).Foreground(fg),
		badge:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(accent).Padding(0, 1),
		muted:  lipgloss.NewStyle().Foreground(muted),
		faint:  lipgloss.NewStyle().Foreground(faint),
		accent: lipgloss.NewStyle().Foreground(accent).Bold(true),
		on:     lipgloss.NewStyle().Foreground(green),
		off:    lipgloss.NewStyle().Foreground(muted),
		warn:   lipgloss.NewStyle().Foreground(amber),
		danger: lipgloss.NewStyle().Foreground(red).Bold(true),
		ok:     lipgloss.NewStyle().Foreground(green).Bold(true),
		tabOn:  lipgloss.NewStyle().Bold(true).Foreground(accent).Underline(true),
		tabOff: lipgloss.NewStyle().Foreground(muted),
		head:   lipgloss.NewStyle().Foreground(muted).Bold(true),
		sel:    lipgloss.NewStyle().Background(selBg).Foreground(fg),
		selEnv: lipgloss.NewStyle().Background(accent).Foreground(lipgloss.Color("#FFFFFF")).Bold(true),
		modal: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).
			Padding(1, 2),
		modalDanger: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(red).
			Padding(1, 2),
		key:     lipgloss.NewStyle().Foreground(accent).Bold(true),
		flash:   lipgloss.NewStyle().Background(green).Foreground(c("#FFFFFF", "#0B1A10")).Bold(true),
		help:    lipgloss.NewStyle().Foreground(muted),
		suggest: lipgloss.NewStyle().Background(c("#F1EEFF", "#221E36")).Foreground(fg),
	}
}
