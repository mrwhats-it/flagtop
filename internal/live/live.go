// Package live sends simulated shoppers through a running Flagsmith
// experiment. Each shopper is evaluated the way a server-side SDK does it
// (local evaluation of the environment document), and every exposure and
// conversion is sent to Flagsmith as a real event, so Flagsmith computes the
// results itself. Only the shoppers' decisions to buy are simulated.
package live

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"time"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
)

// Shopper is one simulated visitor.
type Shopper struct {
	ID        string
	Enrolled  bool
	Arm       string // arm key; control for shoppers outside the experiment
	Converted bool
}

// ArmLive is one arm as the simulator sees it.
type ArmLive struct {
	Key      string        `json:"key"`
	Value    string        `json:"value"`
	Weight   float64       `json:"weight"`
	Stats    core.ArmStats `json:"counted"`
	TrueRate float64       `json:"simulated_buy_rate"` // the simulator's chance to buy, not a result
}

// Stats is a snapshot of a run.
type Stats struct {
	Running     bool          `json:"running"`
	Phase       string        `json:"phase"` // checking, running, stopped, failed
	Rate        int           `json:"shoppers_per_second"`
	Total       int           `json:"shoppers"`
	Outside     int           `json:"not_enrolled"`
	Arms        []ArmLive     `json:"arms"`
	Sent        int           `json:"events_sent"`
	Pending     int           `json:"-"`
	Checked     int           `json:"assignments_checked"`
	Matched     int           `json:"assignments_matched"`
	Rollout     float64       `json:"rollout_percent"`
	Err         string        `json:"error,omitempty"`
	Started     time.Time     `json:"started"`
	Elapsed     time.Duration `json:"-"`
	NextRefresh time.Time     `json:"-"`
	Refreshed   time.Time     `json:"-"` // when flagtop last asked Flagsmith to compute results
}

// Options tunes a run.
type Options struct {
	Rate     int     // shoppers per second (default 40)
	BaseRate float64 // control's chance to buy (default 0.10)
	Lift     float64 // first variant's relative lift over control (default 0.40)
	Check    int     // identifiers to compare with remote evaluation at start (default 10, <0 none)
	Prefix   string  // identifier prefix (default sim-<unix time>-)
	Seed     int64
	Now      func() time.Time
	// FirstRefresh is when to first ask Flagsmith for results (default 60 s,
	// so the results include this run's traffic); negative = never.
	FirstRefresh time.Duration
}

// RefreshEvery is how often the simulator asks Flagsmith for new results.
// Flagsmith accepts one refresh per 5 minutes.
const RefreshEvery = 5*time.Minute + 5*time.Second

// Sim is one run. All methods are safe for concurrent use.
type Sim struct {
	be   backend.Experimenter
	snap *core.Snapshot
	x    core.Experiment
	opt  Options
	rng  *rand.Rand

	mu      sync.Mutex
	alloc   core.Allocation
	st      Stats
	arms    map[string]*ArmLive
	recent  []Shopper
	pending []core.Event
	n       int
	reload  chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

// New prepares a run; call Start to begin.
func New(be backend.Experimenter, s *core.Snapshot, x core.Experiment, o Options) *Sim {
	if o.Rate <= 0 {
		o.Rate = 40
	}
	if o.BaseRate <= 0 {
		o.BaseRate = 0.10
	}
	if o.Lift == 0 {
		o.Lift = 0.40
	}
	if o.Check == 0 {
		o.Check = 10
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Prefix == "" {
		o.Prefix = fmt.Sprintf("sim-%d-", o.Now().Unix())
	}
	if o.Seed == 0 {
		o.Seed = o.Now().UnixNano()
	}
	return &Sim{be: be, snap: s, x: x, opt: o, rng: rand.New(rand.NewSource(o.Seed)),
		st: Stats{Rate: o.Rate, Phase: "checking"}, reload: make(chan struct{}, 1), done: make(chan struct{})}
}

// Experiment is the experiment this run sends shoppers to.
func (m *Sim) Experiment() core.Experiment { return m.x }

// Start begins the run in the background.
func (m *Sim) Start(ctx context.Context) {
	ctx, m.cancel = context.WithCancel(ctx)
	m.mu.Lock()
	m.st.Running, m.st.Started = true, m.opt.Now()
	m.mu.Unlock()
	go m.run(ctx)
}

// Stop ends the run after sending the events it still holds.
func (m *Sim) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
}

// Done is closed when the run has ended.
func (m *Sim) Done() <-chan struct{} { return m.done }

// SetRate changes the number of shoppers per second (1..500).
func (m *Sim) SetRate(n int) {
	m.mu.Lock()
	m.st.Rate = max(1, min(500, n))
	m.mu.Unlock()
}

// Reload reads the experiment's split again now (after a rollout change).
func (m *Sim) Reload() {
	select {
	case m.reload <- struct{}{}:
	default:
	}
}

// Stats returns a copy of the current counts.
func (m *Sim) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st
	s.Arms = nil
	for _, a := range m.alloc.Arms() {
		if al := m.arms[a.Key]; al != nil {
			s.Arms = append(s.Arms, *al)
		}
	}
	s.Pending = len(m.pending)
	if !s.Started.IsZero() {
		s.Elapsed = m.opt.Now().Sub(s.Started)
	}
	return s
}

// Drain returns the shoppers created since the last call (at most max).
func (m *Sim) Drain(maxN int) []Shopper {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.recent
	if len(out) > maxN {
		out = out[len(out)-maxN:]
	}
	m.recent = nil
	return out
}

func (m *Sim) fail(err error) {
	m.mu.Lock()
	m.st.Err, m.st.Phase, m.st.Running = err.Error(), "failed", false
	m.mu.Unlock()
}

func (m *Sim) setAlloc(a core.Allocation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alloc = a
	m.st.Rollout = a.Rollout
	if m.arms == nil {
		m.arms = map[string]*ArmLive{}
	}
	for i, arm := range a.Arms() {
		al := m.arms[arm.Key]
		if al == nil {
			al = &ArmLive{Key: arm.Key}
			m.arms[arm.Key] = al
		}
		al.Value, al.Weight = arm.Value, arm.Weight
		al.TrueRate = m.opt.BaseRate
		if i == 1 {
			al.TrueRate = m.opt.BaseRate * (1 + m.opt.Lift)
		} else if i > 1 {
			al.TrueRate = m.opt.BaseRate * (1 + m.opt.Lift/2)
		}
	}
}

func (m *Sim) run(ctx context.Context) {
	defer close(m.done)
	call := func(f func(context.Context) error) error {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return f(c)
	}
	var a core.Allocation
	if err := call(func(c context.Context) (err error) { a, err = m.be.Allocation(c, m.snap, m.x); return }); err != nil {
		m.fail(err)
		return
	}
	m.setAlloc(a)
	// Prove the local evaluation agrees with Flagsmith before sending traffic.
	ids := make([]string, max(0, m.opt.Check)) // Check < 0 skips the comparison
	for i := range ids {
		ids[i] = fmt.Sprintf("%scheck-%d", m.opt.Prefix, i)
	}
	var matched int
	if len(ids) > 0 {
		if err := call(func(c context.Context) (err error) {
			matched, err = m.be.CheckAssignments(c, m.snap, m.x, a, ids)
			return
		}); err != nil {
			m.fail(fmt.Errorf("checking assignments: %w", err))
			return
		}
	}
	m.mu.Lock()
	m.st.Checked, m.st.Matched = len(ids), matched
	m.mu.Unlock()
	if matched < len(ids) {
		m.fail(fmt.Errorf("local evaluation disagrees with Flagsmith for %d of %d shoppers; not sending traffic", len(ids)-matched, len(ids)))
		return
	}
	m.mu.Lock()
	m.st.Phase = "running"
	if m.opt.FirstRefresh >= 0 {
		first := m.opt.FirstRefresh
		if first == 0 {
			first = time.Minute
		}
		m.st.NextRefresh = m.opt.Now().Add(first)
	}
	m.mu.Unlock()

	// Shoppers are made in memory on a steady clock; talking to Flagsmith
	// (events, the split, results) runs in its own loop so a slow server
	// never slows the shoppers down.
	netDone := make(chan struct{})
	go func() {
		defer close(netDone)
		m.network(ctx, call)
	}()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	last := m.opt.Now()
	acc := 0.0
	for {
		select {
		case <-ctx.Done():
			<-netDone
			m.flush(call) // shoppers made while the network loop was stopping
			m.mu.Lock()
			m.st.Running, m.st.Phase = false, "stopped"
			m.mu.Unlock()
			return
		case <-tick.C:
		}
		now := m.opt.Now()
		m.mu.Lock()
		rate := m.st.Rate
		m.mu.Unlock()
		acc += now.Sub(last).Seconds() * float64(rate)
		last = now
		if n := int(acc); n > 0 {
			acc -= float64(n)
			m.generate(min(n, rate), now)
		}
	}
}

// network sends events every second, re-reads the split every 2 seconds
// (or at once after Reload) and asks for results when due.
func (m *Sim) network(ctx context.Context, call func(func(context.Context) error) error) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	lastFlush, lastAlloc := m.opt.Now(), m.opt.Now()
	for {
		select {
		case <-ctx.Done():
			m.flush(call)
			return
		case <-m.reload:
			lastAlloc = time.Time{}
		case <-tick.C:
		}
		now := m.opt.Now()
		if now.Sub(lastFlush) >= time.Second {
			lastFlush = now
			m.flush(call)
		}
		if now.Sub(lastAlloc) >= 2*time.Second {
			lastAlloc = now
			var na core.Allocation
			if err := call(func(c context.Context) (err error) { na, err = m.be.Allocation(c, m.snap, m.x); return }); err == nil {
				m.setAlloc(na)
			}
		}
		m.mu.Lock()
		due := !m.st.NextRefresh.IsZero() && now.After(m.st.NextRefresh)
		m.mu.Unlock()
		if due {
			m.refresh(call)
		}
	}
}

func (m *Sim) generate(n int, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	event := m.x.MetricEvent
	if event == "" {
		event = m.x.Metric
	}
	ts := now.UnixMilli()
	for i := 0; i < n; i++ {
		m.n++
		id := fmt.Sprintf("%s%d", m.opt.Prefix, m.n)
		in, arm := m.alloc.Assign(id)
		sh := Shopper{ID: id, Enrolled: in, Arm: arm.Key}
		m.st.Total++
		if !in {
			m.st.Outside++
		} else {
			al := m.arms[arm.Key]
			al.Stats.N++
			m.pending = append(m.pending, core.Event{Event: core.ExposureEvent, FeatureName: m.x.Flag, Identifier: id, Timestamp: ts, Value: arm.Key})
			if m.rng.Float64() < al.TrueRate {
				sh.Converted = true
				al.Stats.Conv++
				m.pending = append(m.pending, core.Event{Event: event, Identifier: id, Timestamp: ts + 1})
			}
		}
		m.recent = append(m.recent, sh)
	}
	if len(m.recent) > 4000 {
		m.recent = m.recent[len(m.recent)-4000:]
	}
}

func (m *Sim) flush(call func(func(context.Context) error) error) {
	m.mu.Lock()
	evs := m.pending
	m.pending = nil
	m.mu.Unlock()
	if len(evs) == 0 {
		return
	}
	err := call(func(c context.Context) error { return m.be.SendEvents(c, m.snap, m.x, evs) })
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.st.Err = err.Error()
		if errors.Is(err, backend.ErrUnsupported) {
			m.st.Phase, m.st.Running = "failed", false
			m.cancel()
		}
		return
	}
	m.st.Err = ""
	m.st.Sent += len(evs)
}

// refresh asks Flagsmith to compute results now. Flagsmith allows this once
// per 5 minutes; a throttled request just moves the next attempt.
func (m *Sim) refresh(call func(func(context.Context) error) error) {
	m.flush(call)
	err := call(func(c context.Context) error { return m.be.RefreshResults(c, m.snap, m.x) })
	now := m.opt.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		m.st.Refreshed = now
		m.st.NextRefresh = now.Add(RefreshEvery)
		return
	}
	m.st.NextRefresh = now.Add(time.Minute)
	if !errors.Is(err, backend.ErrThrottled) {
		m.st.Err = "results refresh: " + err.Error()
	}
}

// RefreshNow asks Flagsmith for new results on the next tick.
func (m *Sim) RefreshNow() {
	m.mu.Lock()
	m.st.NextRefresh = m.opt.Now()
	m.mu.Unlock()
}
