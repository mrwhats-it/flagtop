package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mrwhats-it/flagtop/internal/backend"
)

func TestLiveRiver(t *testing.T) {
	m := newModel(t, backend.NewDemo(0), 140, 40)
	m = keys(t, m, "4", "L")
	if m.modal != modalConfirm || !strings.Contains(m.render(), "only the choice to buy") {
		t.Fatal("L must ask first and say what is simulated")
	}
	m = keys(t, m, "y")
	if m.live == nil {
		t.Fatal("live shoppers did not start")
	}
	defer m.stopLive()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && m.live.sim.Stats().Total < 40 {
		time.Sleep(60 * time.Millisecond)
		nm, _ := m.Update(liveTickMsg{})
		m = nm.(Model)
	}
	if m.live.sim.Stats().Total < 40 {
		t.Fatal("no shoppers arrived")
	}
	out := checkFrame(t, m, "live")
	for _, want := range []string{"Flagsmith: 20% enrolled", "not in experiment", "control", "benefit_led", "assignments match Flagsmith", "LIVE ESTIMATE"} {
		if !strings.Contains(out, want) {
			t.Errorf("live view missing %q", want)
		}
	}
	for _, sz := range sizes {
		m = send(t, m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		nm, _ := m.Update(liveTickMsg{})
		m = nm.(Model)
		checkFrame(t, m, "live")
	}
	m = send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40})

	// rollout goes up one step after a confirmation
	m = keys(t, m, "+")
	if m.modal != modalConfirm || !strings.Contains(m.render(), "20% → 25%") {
		t.Fatalf("+ must ask before changing the rollout:\n%s", m.render())
	}
	m = keys(t, m, "y")
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && m.live.sim.Stats().Rollout != 25 {
		time.Sleep(50 * time.Millisecond)
	}
	if r := m.live.sim.Stats().Rollout; r != 25 {
		t.Fatalf("simulator still sees %g%% after the change", r)
	}
	m = keys(t, m, "L")
	if !m.live.stopped {
		t.Fatal("L must stop the shoppers")
	}
}
