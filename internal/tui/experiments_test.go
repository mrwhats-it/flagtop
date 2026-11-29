package tui

import (
	"strings"
	"testing"

	"github.com/mrwhats-it/flagtop/internal/backend"
)

func TestExperimentRolloutAndResults(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 140, 40)
	m = keys(t, m, "4")
	for i, x := range m.exps {
		if x.Status == "running" {
			m.cursor[tabExp] = i
			break
		}
	}
	// flagtop must not make up traffic: L is not a key any more
	m = keys(t, m, "L")
	if m.modal != modalNone {
		t.Fatal("L must do nothing on the Experiments screen")
	}
	if strings.Contains(m.render(), "shoppers") {
		t.Fatal("the dashboard must not offer simulated shoppers")
	}
	// rollout changes after a preview
	m = keys(t, m, "+")
	if m.modal != modalConfirm || !strings.Contains(m.render(), "→") {
		t.Fatalf("+ must ask before changing the rollout:\n%s", m.render())
	}
	before := m.exps[m.cursor[tabExp]].Rollout
	m = keys(t, m, "y")
	if after := m.exps[m.cursor[tabExp]].Rollout; after <= before {
		t.Fatalf("rollout did not go up: %g → %g", before, after)
	}
	// f asks Flagsmith to compute results
	m = keys(t, m, "f")
	if !strings.Contains(m.toast, "Flagsmith") {
		t.Fatalf("f should report the result request: %q", m.toast)
	}
	checkFrame(t, m, "experiments")
}
