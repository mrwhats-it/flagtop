package tui

import (
	"errors"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
)

// Experiments screen actions. They are real changes in Flagsmith: the
// rollout (how many identities take part) and a request to recompute the
// results. flagtop never makes up traffic; the demo helper that sends
// simulated shoppers is a separate program (tools/simulate-shoppers).

type rolloutMsg struct {
	pct float64
	err error
}

type resultsMsg struct{ err error }

func (m Model) selectedExp() (core.Experiment, bool) {
	if m.cursor[tabExp] < len(m.exps) {
		return m.exps[m.cursor[tabExp]], true
	}
	return core.Experiment{}, false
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
	return m, tea.Batch(m.setToast(fmt.Sprintf("✓ rollout → %g%% in Flagsmith", msg.pct), false), m.loadExps())
}

// refreshResults asks Flagsmith to compute the selected experiment's results.
func (m Model) refreshResults() (tea.Model, tea.Cmd) {
	x, ok := m.selectedExp()
	ex, ok2 := m.opt.Backend.(backend.Experimenter)
	if !ok || !ok2 {
		return m, m.setToast("this backend has no experiment results to compute", true)
	}
	snap := m.snap
	return m, tea.Batch(m.setToast("asking Flagsmith to compute results…", false), func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		return resultsMsg{ex.RefreshResults(ctx, snap, x)}
	})
}

func (m Model) onResults(msg resultsMsg) (tea.Model, tea.Cmd) {
	switch {
	case errors.Is(msg.err, backend.ErrThrottled):
		return m, m.setToast("Flagsmith computes results at most every 5 minutes: showing its last results", false)
	case msg.err != nil:
		return m, m.setToast("✕ could not ask Flagsmith for results: "+short(msg.err), true)
	}
	// the computation runs in Flagsmith's background worker
	return m, tea.Batch(m.setToast("✓ Flagsmith is computing new results", false),
		tea.Tick(3*time.Second, func(time.Time) tea.Msg { return expReloadMsg{} }))
}

type expReloadMsg struct{}
