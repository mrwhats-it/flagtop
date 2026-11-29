package tui

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
	"github.com/mrwhats-it/flagtop/internal/live"
)

// The live river: every simulated shopper is a dot. Dots enter on the left,
// reach the Flagsmith gate, and move into the lane of the group Flagsmith
// put them in: one lane per arm, plus a lane for shoppers outside the
// experiment. Shoppers who buy turn into stars at the right edge.

const (
	liveFrame     = 60 * time.Millisecond
	maxDotsFrame  = 8   // dots added per frame; above this a dot stands for several shoppers
	expPollFrames = 160 // ~10 s between reads of Flagsmith's results while live
)

type particle struct {
	x, y, ty, vx float64
	lane         int // arm index, or -1 for "not in the experiment"
	conv         bool
}

type liveState struct {
	sim     *live.Sim
	exp     core.Experiment
	parts   []particle
	frame   int
	rng     *rand.Rand
	perDot  int
	glow    map[string]int // arm key -> frames left of the "bought" glow
	stopped bool
}

type liveTickMsg struct{}
type rolloutMsg struct {
	pct float64
	err error
}

func liveTick() tea.Cmd {
	return tea.Tick(liveFrame, func(time.Time) tea.Msg { return liveTickMsg{} })
}

func (m Model) selectedExp() (core.Experiment, bool) {
	if m.cursor[tabExp] < len(m.exps) {
		return m.exps[m.cursor[tabExp]], true
	}
	return core.Experiment{}, false
}

// planLive asks before sending simulated shoppers into an experiment.
func (m Model) planLive() (tea.Model, tea.Cmd) {
	if m.live != nil && !m.live.stopped {
		m.live.sim.Stop()
		m.live.stopped = true
		return m, m.setToast("live shoppers stopped", false)
	}
	x, ok := m.selectedExp()
	if !ok {
		return m, nil
	}
	if _, ok := m.opt.Backend.(backend.Experimenter); !ok {
		return m, m.setToast("this backend cannot run experiments", true)
	}
	if x.Status != "running" {
		return m, m.setToast("start the experiment first: only running experiments take traffic", true)
	}
	e, _ := m.snap.Env(x.Env)
	m.pend = &pending{title: "Send live shoppers to " + x.Name, prod: e.IsProd(), startLive: true,
		lines: []string{"flag         " + x.Flag + " · " + x.Env,
			"what happens simulated shoppers visit; Flagsmith decides who sees which variant",
			"events       real $flag_exposure and " + metricEvent(x) + " events, sent to Flagsmith",
			"simulated    only the choice to buy (control 10%, variant +40%)"}}
	m.modal = modalConfirm
	return m, nil
}

func metricEvent(x core.Experiment) string {
	if x.MetricEvent != "" {
		return x.MetricEvent
	}
	return x.Metric
}

func (m Model) startLive() (tea.Model, tea.Cmd) {
	x, ok := m.selectedExp()
	ex, ok2 := m.opt.Backend.(backend.Experimenter)
	if !ok || !ok2 {
		return m, nil
	}
	if m.live != nil {
		m.live.sim.Stop()
	}
	sim := live.New(ex, m.snap, x, live.Options{})
	sim.Start(context.Background())
	m.live = &liveState{sim: sim, exp: x, rng: rand.New(rand.NewSource(time.Now().UnixNano())), perDot: 1, glow: map[string]int{}}
	return m, tea.Batch(liveTick(), m.setToast("✓ live shoppers started: checking assignments against Flagsmith…", false))
}

// planRollout asks before changing how many identities the experiment enrols.
func (m Model) planRollout(dir int) (tea.Model, tea.Cmd) {
	x, ok := m.selectedExp()
	if !ok {
		return m, nil
	}
	if _, ok := m.opt.Backend.(backend.Experimenter); !ok || x.Status != "running" {
		return m, m.setToast("only a running experiment has a rollout", true)
	}
	cur := x.Rollout
	if m.live != nil && m.live.exp.ID == x.ID {
		if st := m.live.sim.Stats(); st.Rollout > 0 || st.Phase == "running" {
			cur = st.Rollout
		}
	}
	if cur < 0 {
		return m, m.setToast("rollout not known yet, try again in a moment", true)
	}
	to := backend.NextRollout(cur, dir)
	if to == cur {
		return m, m.setToast(fmt.Sprintf("rollout is already %g%%", cur), false)
	}
	e, _ := m.snap.Env(x.Env)
	m.pend = &pending{title: "Change rollout of " + x.Name, prod: e.IsProd(), rollout: &to,
		lines: []string{"environment  " + x.Env, fmt.Sprintf("enrolled     %g%% → %g%% of identities", cur, to),
			"Variant weights stay the same; only who takes part changes."}}
	m.modal = modalConfirm
	return m, nil
}

func (m Model) applyRollout(pct float64) tea.Cmd {
	x, ok := m.selectedExp()
	ex, ok2 := m.opt.Backend.(backend.Experimenter)
	if !ok || !ok2 {
		return nil
	}
	snap := m.snap
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		return rolloutMsg{pct, ex.SetRollout(ctx, snap, x, pct)}
	}
}

func (m Model) onRollout(msg rolloutMsg) (tea.Model, tea.Cmd) {
	m.busy = false
	if msg.err != nil {
		return m, m.setToast("✕ rollout change failed: "+short(msg.err), true)
	}
	if m.live != nil {
		m.live.sim.Reload()
	}
	return m, tea.Batch(m.setToast(fmt.Sprintf("✓ rollout → %g%% in Flagsmith", msg.pct), false), m.loadExps())
}

func (m Model) onLiveTick() (tea.Model, tea.Cmd) {
	l := m.live
	if l == nil {
		return m, nil
	}
	l.frame++
	w, h := m.riverSize()
	shoppers := l.sim.Drain(4000)
	// a dot stands for perDot shoppers when traffic is heavy
	l.perDot = max(1, (len(shoppers)+maxDotsFrame-1)/maxDotsFrame)
	arms := l.armKeys()
	for i := 0; i < len(shoppers); i += l.perDot {
		sh := shoppers[i]
		lane := -1
		if sh.Enrolled {
			for j, k := range arms {
				if k == sh.Arm {
					lane = j
				}
			}
		}
		speed := float64(w) / (3.4 * float64(time.Second) / float64(liveFrame))
		l.parts = append(l.parts, particle{x: -l.rng.Float64() * 2, y: float64(h)/2 + (l.rng.Float64()-0.5)*float64(h)*0.5,
			vx: speed * (0.8 + 0.4*l.rng.Float64()), lane: lane, conv: sh.Converted, ty: -1})
	}
	gate := float64(w) * 0.28
	kept := l.parts[:0]
	for _, p := range l.parts {
		p.x += p.vx
		if p.x >= gate {
			if p.ty < 0 {
				top, bot := laneRows(p.lane, len(arms), h)
				p.ty = float64(top) + l.rng.Float64()*float64(max(1, bot-top))
			}
			p.y += (p.ty - p.y) * 0.3
		} else {
			p.y += (float64(h)/2 - p.y) * 0.02
		}
		if p.x >= float64(w)-1 {
			if p.conv && p.lane >= 0 && p.lane < len(arms) {
				l.glow[arms[p.lane]] = 6
			}
			continue
		}
		kept = append(kept, p)
	}
	l.parts = kept
	if len(l.parts) > 1500 {
		l.parts = l.parts[len(l.parts)-1500:]
	}
	for k, v := range l.glow {
		if v > 0 {
			l.glow[k] = v - 1
		}
	}
	cmds := []tea.Cmd{liveTick()}
	if l.frame%expPollFrames == 40 && !m.loading {
		cmds = append(cmds, m.loadExps())
	}
	st := l.sim.Stats()
	if l.stopped || st.Phase == "failed" {
		// keep animating until the last dots have left the screen
		if len(l.parts) == 0 {
			if st.Phase == "failed" {
				m.live = nil
				return m, m.setToast("✕ live shoppers stopped: "+trunc(st.Err, 120), true)
			}
			return m, nil
		}
	}
	return m, tea.Batch(cmds...)
}

func (l *liveState) armKeys() []string {
	st := l.sim.Stats()
	keys := make([]string, 0, len(st.Arms))
	for _, a := range st.Arms {
		keys = append(keys, a.Key)
	}
	return keys
}

// laneRows returns the rows [top, bottom) of a lane. Arms share the upper
// part of the river; shoppers outside the experiment use the bottom rows.
func laneRows(lane, arms, h int) (int, int) {
	outside := max(2, h/5)
	if lane < 0 || arms == 0 {
		return h - outside, h
	}
	each := max(1, (h-outside-1)/arms)
	top := lane*each + 1
	return top, min(h-outside, top+each-1)
}

// riverSize is the drawing area of the river on the Experiments tab.
func (m Model) riverSize() (int, int) {
	w := m.w - m.liveStatsW() - 3
	h := m.bodyHeight() - m.liveListH() - 2
	return max(10, w), max(6, h)
}

func (m Model) liveStatsW() int {
	if m.w >= 100 {
		return clamp(m.w*32/100, 34, 46)
	}
	return 0
}

func (m Model) liveListH() int { return min(len(m.exps), 3) + 2 }

var laneColors = [][2]string{{"#2563EB", "#60A5FA"}, {"#DB2777", "#F472B6"}, {"#B45309", "#FBBF24"}, {"#0F766E", "#2DD4BF"}}

func (m Model) laneStyle(i int) lipgloss.Style {
	c := laneColors[i%len(laneColors)]
	return lipgloss.NewStyle().Foreground(lipgloss.LightDark(m.dark)(lipgloss.Color(c[0]), lipgloss.Color(c[1])))
}

func (m Model) starStyle() lipgloss.Style {
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.LightDark(m.dark)(lipgloss.Color("#A16207"), lipgloss.Color("#FDE047")))
}

// liveBody is the Experiments tab while shoppers are flowing.
func (m Model) liveBody(width, h int) string {
	l := m.live
	st := l.sim.Stats()
	listH := m.liveListH()
	list := fit(m.expTableN(width, listH-1), width, listH-1)
	rw, rh := m.riverSize()
	river := m.riverView(rw, rh, st)
	title := m.riverTitle(rw, st)
	left := title + "\n" + river
	sw := m.liveStatsW()
	var main string
	if sw > 0 {
		sep := strings.TrimRight(strings.Repeat(m.st.faint.Render("│")+"\n", rh+1), "\n")
		main = lipgloss.JoinHorizontal(lipgloss.Top, fit(left, rw, rh+1), " ", sep, " ", fit(m.liveStats(sw, st), sw, rh+1))
	} else {
		main = fit(left, width, rh+1)
	}
	return fit(list+"\n"+m.st.faint.Render(strings.Repeat("─", width))+"\n"+main, width, h)
}

func (m Model) riverTitle(w int, st live.Stats) string {
	gate := int(float64(w) * 0.28)
	left := m.st.muted.Render("shoppers →")
	mid := m.st.accent.Render(fmt.Sprintf("Flagsmith: %g%% enrolled", st.Rollout))
	right := m.st.muted.Render("bought? ★")
	lw := lipgloss.Width(left)
	pos := max(lw+1, gate-lipgloss.Width(mid)/2)
	line := left + strings.Repeat(" ", max(1, pos-lw)) + mid
	return joinLR(line, right, w)
}

type cell struct {
	r  rune
	st int // 0 none, 1 faint, 2 incoming, 3 gate, 4 star, 10+i lane i
}

func (m Model) riverView(w, h int, st live.Stats) string {
	l := m.live
	grid := make([][]cell, h)
	for y := range grid {
		grid[y] = make([]cell, w)
		for x := range grid[y] {
			grid[y][x] = cell{' ', 0}
		}
	}
	gate := int(float64(w) * 0.28)
	arms := len(st.Arms)
	// lane guides and labels
	for i := -1; i < arms; i++ {
		top, _ := laneRows(i, arms, h)
		if top-1 >= 0 && top-1 < h {
			for x := gate + 1; x < w; x++ {
				if grid[top-1][x].r == ' ' {
					grid[top-1][x] = cell{'┈', 1}
				}
			}
		}
	}
	for y := 0; y < h; y++ {
		grid[y][gate] = cell{'┃', 3}
	}
	// particles
	end := float64(w) * 0.84
	for _, p := range l.parts {
		x, y := int(p.x), int(math.Round(p.y))
		if x < 0 || x >= w || y < 0 || y >= h || x == gate {
			continue
		}
		c := cell{'•', 2}
		if p.x >= float64(gate) {
			switch {
			case p.lane < 0:
				c = cell{'·', 1}
			case p.x >= end && p.conv:
				c = cell{'★', 4}
			case p.x >= end:
				c = cell{'·', 1}
			default:
				c = cell{'●', 10 + p.lane}
			}
		}
		grid[y][x] = c
	}
	// right-hand buckets
	for i := 0; i < arms; i++ {
		top, bot := laneRows(i, arms, h)
		for y := top; y < bot && y < h; y++ {
			grid[y][w-1] = cell{'▐', 10 + i}
		}
	}
	lines := make([]string, h)
	styleOf := func(s int) lipgloss.Style {
		switch s {
		case 1:
			return m.st.faint
		case 2:
			return m.st.app
		case 3:
			return m.st.accent
		case 4:
			return m.starStyle()
		}
		if s >= 10 {
			return m.laneStyle(s - 10)
		}
		return lipgloss.NewStyle()
	}
	for y := 0; y < h; y++ {
		var b strings.Builder
		run, cur := []rune{}, -1
		flush := func() {
			if len(run) > 0 {
				if cur == 0 {
					b.WriteString(string(run))
				} else {
					b.WriteString(styleOf(cur).Render(string(run)))
				}
			}
			run = run[:0]
		}
		for x := 0; x < w; x++ {
			c := grid[y][x]
			if c.st != cur {
				flush()
				cur = c.st
			}
			run = append(run, c.r)
		}
		flush()
		lines[y] = b.String()
	}
	// lane labels drawn over the guides, just right of the gate
	for i := -1; i < arms; i++ {
		top, _ := laneRows(i, arms, h)
		row := top - 1
		if row < 0 || row >= h {
			continue
		}
		var label string
		var ls lipgloss.Style
		if i < 0 {
			label, ls = fmt.Sprintf(" not in experiment · sees %q ", valueOf(st, core.ControlKey)), m.st.faint
		} else {
			a := st.Arms[i]
			label, ls = fmt.Sprintf(" %s · %q ", a.Key, a.Value), m.laneStyle(i).Bold(true)
		}
		label = trunc(label, max(0, w-gate-4))
		prefix := lipgloss.NewStyle().Render(ansiCut(lines[row], gate+2))
		rest := ansiCutFrom(lines[row], gate+2+lipgloss.Width(label))
		lines[row] = prefix + ls.Render(label) + rest
	}
	return strings.Join(lines, "\n")
}

func valueOf(st live.Stats, key string) string {
	for _, a := range st.Arms {
		if a.Key == key {
			return a.Value
		}
	}
	return ""
}

func (m Model) liveStats(w int, st live.Stats) string {
	l := m.live
	var b []string
	dot := m.st.on.Render("●") + " " + m.st.ok.Render("LIVE")
	switch {
	case st.Phase == "checking":
		dot = m.st.warn.Render("◌ checking")
	case st.Phase == "failed":
		dot = m.st.danger.Render("✕ stopped")
	case !st.Running:
		dot = m.st.muted.Render("■ stopped")
	case l.frame/8%2 == 1:
		dot = m.st.faint.Render("●") + " " + m.st.ok.Render("LIVE")
	}
	b = append(b, dot+m.st.muted.Render(fmt.Sprintf("  %d shoppers/s · %s", st.Rate, clock(st.Elapsed))))
	b = append(b, m.st.app.Render(fmt.Sprintf("%s shoppers", thousands(st.Total)))+m.st.muted.Render(fmt.Sprintf(" · %g%% enrolled", st.Rollout)))
	b = append(b, m.st.app.Render(thousands(st.Sent))+m.st.muted.Render(" events → Flagsmith"))
	switch {
	case st.Checked > 0 && st.Matched == st.Checked:
		b = append(b, m.st.ok.Render("✓")+m.st.muted.Render(fmt.Sprintf(" assignments match Flagsmith %d/%d", st.Matched, st.Checked)))
	case st.Phase == "checking":
		b = append(b, m.st.warn.Render("… comparing assignments with Flagsmith"))
	}
	if st.Err != "" {
		b = append(b, m.st.danger.Render(trunc("! "+st.Err, w)))
	}
	if l.perDot > 1 {
		b = append(b, m.st.faint.Render(fmt.Sprintf("1 dot ≈ %d shoppers", l.perDot)))
	}
	b = append(b, "")
	maxRate := 0.0
	for _, a := range st.Arms {
		maxRate = math.Max(maxRate, a.Stats.Rate())
	}
	barW := max(6, w-9)
	var ctl core.ArmStats
	for i, a := range st.Arms {
		if a.Key == core.ControlKey {
			ctl = a.Stats
		}
		name := m.laneStyle(i).Bold(true).Render(trunc(a.Key, w/2)) + m.st.muted.Render(trunc(fmt.Sprintf("  %q", a.Value), w-lipgloss.Width(a.Key)-1))
		b = append(b, name)
		n := 0
		if maxRate > 0 {
			n = int(a.Stats.Rate() / (maxRate * 1.15) * float64(barW))
		}
		bar := m.laneStyle(i).Render(strings.Repeat("█", n)) + m.st.faint.Render(strings.Repeat("░", barW-n))
		if l.glow[a.Key] > 0 {
			bar = m.starStyle().Render(strings.Repeat("█", n)) + m.st.faint.Render(strings.Repeat("░", barW-n))
		}
		b = append(b, bar+m.st.app.Render(fmt.Sprintf(" %5.1f%%", a.Stats.Rate()*100)))
		b = append(b, m.st.faint.Render(fmt.Sprintf("  %s shoppers · %s bought", thousands(a.Stats.N), thousands(a.Stats.Conv))))
	}
	// live estimate, same formula as Flagsmith
	b = append(b, "", m.st.head.Render("LIVE ESTIMATE")+m.st.faint.Render(" · flagtop, Flagsmith's formula"))
	est := "collecting data…"
	for _, a := range st.Arms {
		if a.Key == core.ControlKey {
			continue
		}
		if lift, p, ok := core.ChanceToWin(ctl, a.Stats); ok {
			est = fmt.Sprintf("%s %+.0f%% · %.0f%% chance to win", a.Key, lift*100, p*100)
		}
	}
	b = append(b, m.st.app.Render(trunc(est, w)))
	// Flagsmith's own results
	x := m.currentExp()
	b = append(b, "", m.st.head.Render("FLAGSMITH RESULTS"))
	var win *core.VariantResult
	if v, ok := leader(x); ok && v.Name != core.ControlKey {
		win = &v
		b = append(b, m.st.app.Render(trunc(fmt.Sprintf("%s %+.0f%% · %.1f%% chance to win", v.Name, v.Lift*100, v.WinProbability*100), w)))
		if n := x.Variants; len(n) > 0 {
			tot := 0
			for _, vv := range n {
				tot += vv.Exposures
			}
			b = append(b, m.st.faint.Render(fmt.Sprintf("from %s identities", thousands(tot))))
		}
	} else {
		b = append(b, m.st.faint.Render("no results computed yet"))
	}
	when := ""
	if !x.ResultsAt.IsZero() {
		when = "as of " + x.ResultsAt.Local().Format("15:04:05")
	}
	if !st.NextRefresh.IsZero() && st.Running {
		left := time.Until(st.NextRefresh).Round(time.Second)
		if left > 0 {
			when += fmt.Sprintf(" · next update in %s", clock(left))
		}
	}
	if when != "" {
		b = append(b, m.st.faint.Render(trunc(strings.TrimPrefix(when, " · "), w)))
	}
	if win != nil && win.WinProbability >= 0.95 {
		box := m.st.ok
		if l.frame/6%2 == 1 {
			box = m.st.flash
		}
		text := fmt.Sprintf(" ★ WINNER  %s ★ ", win.Name)
		b = append(b, "", box.Render(pad(text, min(w, lipgloss.Width(text)+2))))
		b = append(b, m.st.faint.Render(trunc("Flagsmith is 95%+ sure. Roll it out to everyone.", w)))
	}
	return strings.Join(b, "\n")
}

// currentExp is the live experiment as last read from Flagsmith.
func (m Model) currentExp() core.Experiment {
	for _, x := range m.exps {
		if x.ID == m.live.exp.ID && x.Env == m.live.exp.Env {
			return x
		}
	}
	return m.live.exp
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	if s < 0 {
		s = 0
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func thousands(n int) string {
	s := fmt.Sprint(n)
	var out []byte
	for i := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return string(out)
}

// expTableN renders the experiments list in at most h lines.
func (m Model) expTableN(width, h int) string {
	lines := strings.Split(m.expTable(width), "\n")
	if len(lines) <= h {
		return strings.Join(lines, "\n")
	}
	// keep the header and the rows around the cursor
	c := m.cursor[tabExp] - m.offset[tabExp] + 1
	start := clamp(c-(h-2), 1, max(1, len(lines)-(h-1)))
	return strings.Join(append(lines[:1:1], lines[start:min(len(lines), start+h-1)]...), "\n")
}

func ansiCut(s string, w int) string { return ansi.Truncate(s, w, "") }

func ansiCutFrom(s string, w int) string { return ansi.TruncateLeft(s, w, "") }
