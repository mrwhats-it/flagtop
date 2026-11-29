package live

import (
	"context"
	"testing"
	"time"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
)

func TestSimSendsWhatItCounts(t *testing.T) {
	d := backend.NewDemo(0)
	ctx := context.Background()
	s, err := d.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	xs, _ := d.Experiments(ctx, s)
	x := xs[0]
	before := map[string]int{}
	for _, v := range x.Variants {
		before[v.Name] = v.Exposures
	}
	if err := d.SetRollout(ctx, s, x, 100); err != nil {
		t.Fatal(err)
	}
	sim := New(d, s, x, Options{Rate: 200, Seed: 1})
	sim.Start(ctx)
	time.Sleep(1500 * time.Millisecond)
	sim.Stop()
	<-sim.Done()
	st := sim.Stats()
	if st.Phase != "stopped" || st.Matched != st.Checked || st.Checked == 0 {
		t.Fatalf("phase %s, matched %d/%d, err %q", st.Phase, st.Matched, st.Checked, st.Err)
	}
	if st.Total < 150 {
		t.Fatalf("only %d shoppers in 1.5 s at 200/s", st.Total)
	}
	if st.Outside != 0 {
		t.Fatalf("%d shoppers outside a 100%% rollout", st.Outside)
	}
	exposures, conv := 0, 0
	for _, a := range st.Arms {
		exposures += a.Stats.N
		conv += a.Stats.Conv
	}
	if exposures != st.Total || st.Sent != exposures+conv {
		t.Fatalf("total %d, exposures %d, conversions %d, sent %d", st.Total, exposures, conv, st.Sent)
	}
	// the demo backend counted exactly what the simulator sent
	xs, _ = d.Experiments(ctx, s)
	got := 0
	for _, v := range xs[0].Variants {
		got += v.Exposures - before[v.Name]
	}
	if got != exposures {
		t.Fatalf("backend counted %d exposures, simulator sent %d", got, exposures)
	}
}

func TestSimHonoursRollout(t *testing.T) {
	d := backend.NewDemo(0)
	ctx := context.Background()
	s, _ := d.Load(ctx)
	xs, _ := d.Experiments(ctx, s)
	_ = d.SetRollout(ctx, s, xs[0], 10)
	sim := New(d, s, xs[0], Options{Rate: 400, Seed: 2, Check: -1})
	sim.Start(ctx)
	time.Sleep(1200 * time.Millisecond)
	sim.Stop()
	<-sim.Done()
	st := sim.Stats()
	share := 1 - float64(st.Outside)/float64(st.Total)
	if st.Total < 200 || share < 0.04 || share > 0.17 {
		t.Fatalf("enrolled share %.3f of %d shoppers, want about 0.10", share, st.Total)
	}
	_ = core.ControlKey
}
