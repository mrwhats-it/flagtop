package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
	"github.com/mrwhats-it/flagtop/internal/live"
)

func (a *app) experimenter() (backend.Experimenter, *core.Snapshot, error) {
	be, s, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	ex, ok := be.(backend.Experimenter)
	if !ok {
		return nil, nil, &CodedError{"unsupported", ExitUnsupported, "this backend cannot run experiments", "", nil}
	}
	return ex, s, nil
}

// findExperiment matches an id, a name or a flag name; running ones win.
func (a *app) findExperiment(s *core.Snapshot, ref string) (core.Experiment, error) {
	be, err := a.backend()
	if err != nil {
		return core.Experiment{}, err
	}
	ctx, cancel := a.ctx()
	defer cancel()
	xs, err := be.Experiments(ctx, s)
	if err != nil {
		return core.Experiment{}, err
	}
	var found []core.Experiment
	for _, x := range xs {
		if strconv.Itoa(x.ID) == ref || strings.EqualFold(x.Name, ref) || strings.EqualFold(x.Flag, ref) {
			found = append(found, x)
		}
	}
	for _, x := range found {
		if x.Status == "running" {
			return x, nil
		}
	}
	if len(found) > 0 {
		return found[0], nil
	}
	var names []string
	for _, x := range xs {
		names = append(names, fmt.Sprintf("%d %q", x.ID, x.Name))
	}
	hint := "run `flagtop experiments` to list experiments"
	if len(names) > 0 {
		hint = "experiments: " + strings.Join(names, ", ")
	}
	return core.Experiment{}, &CodedError{"not_found", ExitNotFound, fmt.Sprintf("experiment %q not found", ref), hint, nil}
}

func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "_"):
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func cmdExperiment(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "experiment",
		Short: "Create an experiment, change its rollout (see also: experiments)",
	}
	c.AddCommand(cmdExperimentNew(a), cmdExperimentRollout(a))
	return c
}

func cmdExperimentNew(a *app) *cobra.Command {
	var sp backend.ExperimentSpec
	var dry, yes bool
	c := &cobra.Command{
		Use:   "new --env ENV --flag FLAG --control VALUE --variant VALUE",
		Short: "Create and start a two-variant experiment (sets up event storage, flag, metric)",
		Long: `Create and start an A/B experiment in Flagsmith Experimentation.

On a self-hosted server this also tells Flagsmith to store experiment events
in its own database, creates the multivariate flag (or adds the variant to an
existing one), and creates the metric. Half of the enrolled identities see the
variant; --rollout sets how many identities are enrolled.`,
		Example: `  flagtop experiment new --env staging --flag checkout_button_copy \
    --control "Buy now" --variant "Get it today" --metric purchase --rollout 10 --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if sp.Env == "" || sp.Flag == "" || sp.Variant == "" {
				return &CodedError{"usage", ExitUsage, "--env, --flag and --variant are required", "", nil}
			}
			if sp.Rollout <= 0 || sp.Rollout > 100 {
				return &CodedError{"usage", ExitUsage, "--rollout must be between 0 and 100", "", nil}
			}
			if sp.VariantKey == "" {
				sp.VariantKey = slug(sp.Variant)
			}
			if sp.VariantKey == core.ControlKey || sp.VariantKey == "" {
				return &CodedError{"usage", ExitUsage, "the variant needs a key other than \"control\"", "set --variant-key", nil}
			}
			if sp.Name == "" {
				sp.Name = sp.Flag
			}
			if sp.Hypothesis == "" {
				sp.Hypothesis = fmt.Sprintf("%q gets more %s than %q.", sp.Variant, sp.Metric, sp.Control)
			}
			ex, s, err := a.experimenter()
			if err != nil {
				return err
			}
			e, ok := s.Env(sp.Env)
			if !ok {
				return envNotFound(s, sp.Env)
			}
			sp.Env = e.Name
			p := plan{Action: "experiment new", Flag: sp.Flag, Env: e.Name, To: fmt.Sprintf("running, %g%% enrolled, %s vs %s", sp.Rollout, sp.Control, sp.Variant), Production: e.IsProd()}
			confirm := fmt.Sprintf("flagtop experiment new --env %s --flag %s --control %s --variant %s --variant-key %s --metric %s --rollout %g --yes",
				shellQuote(e.Name), shellQuote(sp.Flag), shellQuote(sp.Control), shellQuote(sp.Variant), shellQuote(sp.VariantKey), shellQuote(sp.Metric), sp.Rollout)
			var created core.Experiment
			if err := a.commitRun(p, dry, yes, confirm, func(ctx context.Context) error {
				created, err = ex.CreateExperiment(ctx, s, sp)
				return err
			}, true); err != nil || dry || created.ID == 0 {
				return err
			}
			if a.jsonOut {
				p.Applied = true
				return a.emit(map[string]any{"applied": true, "production": p.Production, "experiment": created,
					"next": "your app's SDK now sends exposure and metric events; check results with: flagtop experiments --json"})
			}
			fmt.Fprintf(a.out, "experiment %d %q is running in %s (%g%% enrolled).\nNext: send events from your app, then check results with: flagtop experiments\n", created.ID, created.Name, created.Env, created.Rollout)
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&sp.Env, "env", "", "environment (required)")
	f.StringVar(&sp.Flag, "flag", "", "multivariate flag; created if missing (required)")
	f.StringVar(&sp.Control, "control", "control", "value served to the control group")
	f.StringVar(&sp.Variant, "variant", "", "value served to the variant (required)")
	f.StringVar(&sp.VariantKey, "variant-key", "", "short name of the variant in results (default: from --variant)")
	f.StringVar(&sp.Metric, "metric", "purchase", "event name that counts as a conversion")
	f.StringVar(&sp.Name, "name", "", "experiment name (default: the flag name)")
	f.StringVar(&sp.Hypothesis, "hypothesis", "", "what you expect to happen")
	f.Float64Var(&sp.Rollout, "rollout", 10, "percent of identities enrolled")
	f.BoolVar(&dry, "dry-run", false, "show what would change, change nothing")
	f.BoolVarP(&yes, "yes", "y", false, "apply without asking")
	return c
}

func cmdExperimentRollout(a *app) *cobra.Command {
	var dry, yes bool
	c := &cobra.Command{
		Use:     "rollout EXPERIMENT PERCENT",
		Short:   "Change how many identities a running experiment enrols",
		Example: `  flagtop experiment rollout checkout_button_copy 50 --dry-run --json`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			pct, err := strconv.ParseFloat(strings.TrimSuffix(args[1], "%"), 64)
			if err != nil || pct < 0 || pct > 100 {
				return &CodedError{"usage", ExitUsage, "PERCENT must be a number from 0 to 100", "", nil}
			}
			ex, s, err := a.experimenter()
			if err != nil {
				return err
			}
			x, err := a.findExperiment(s, args[0])
			if err != nil {
				return err
			}
			if x.Status != "running" {
				return &CodedError{"not_running", ExitError, fmt.Sprintf("experiment %q is %s", x.Name, x.Status), "only a running experiment has a rollout", nil}
			}
			e, _ := s.Env(x.Env)
			p := plan{Action: "experiment rollout", Flag: x.Flag, Env: x.Env, From: fmt.Sprintf("%g%%", x.Rollout), To: fmt.Sprintf("%g%%", pct),
				Production: e.IsProd(), Noop: x.Rollout == pct}
			confirm := fmt.Sprintf("flagtop experiment rollout %d %g --yes", x.ID, pct)
			return a.commit(p, dry, yes, confirm, func(ctx context.Context) error { return ex.SetRollout(ctx, s, x, pct) })
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would change, change nothing")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "apply without asking")
	return c
}

type simArm struct {
	Key         string  `json:"key"`
	Value       string  `json:"value"`
	Identities  int     `json:"identities"`
	Conversions int     `json:"conversions"`
	Rate        float64 `json:"conversion_rate"`
	Simulated   float64 `json:"simulated_buy_rate"`
}

type simOut struct {
	Experiment    string   `json:"experiment"`
	Flag          string   `json:"flag"`
	Env           string   `json:"env"`
	Seconds       int      `json:"seconds"`
	Shoppers      int      `json:"shoppers"`
	NotEnrolled   int      `json:"not_enrolled"`
	Rollout       float64  `json:"rollout_percent"`
	EventsSent    int      `json:"events_sent"`
	Checked       int      `json:"assignments_checked"`
	Matched       int      `json:"assignments_matched"`
	Arms          []simArm `json:"arms"`
	Estimate      *verdict `json:"live_estimate,omitempty"`
	Flagsmith     *verdict `json:"flagsmith_results"`
	FlagsmithNote string   `json:"flagsmith_note,omitempty"`
	Note          string   `json:"note"`
}

type verdict struct {
	Leader      string     `json:"leader"`
	Lift        float64    `json:"lift"`
	ChanceToWin float64    `json:"chance_to_win"`
	Verdict     string     `json:"verdict"` // winner | inconclusive
	AsOf        *time.Time `json:"as_of,omitempty"`
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

func verdictOf(name string, lift, p float64) *verdict {
	v := &verdict{Leader: name, Lift: round3(lift), ChanceToWin: round3(p), Verdict: "inconclusive"}
	if p >= 0.95 {
		v.Verdict = "winner"
	}
	return v
}

func cmdSimulate(a *app) *cobra.Command {
	var o live.Options
	var dur time.Duration
	var dry, yes bool
	c := &cobra.Command{
		Use:   "simulate EXPERIMENT",
		Short: "Send simulated shoppers through a running experiment (real Flagsmith events)",
		Long: `Send simulated shoppers through a running experiment.

Each shopper is assigned a variant the way a server-side Flagsmith SDK does it
(local evaluation; flagtop first checks a few assignments against Flagsmith's
own answer). Exposures and conversions are sent to Flagsmith as real events,
so Flagsmith computes the results. Only the shoppers' choice to buy is
simulated: control buys with --base probability, the variant with
--base × (1 + --lift).`,
		Example: `  flagtop simulate checkout_button_copy --for 60s --yes --json
  flagtop simulate 1 --rate 100 --lift 0 --for 2m   # an A/A test: expect no winner`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ex, s, err := a.experimenter()
			if err != nil {
				return err
			}
			x, err := a.findExperiment(s, args[0])
			if err != nil {
				return err
			}
			if x.Status != "running" {
				return &CodedError{"not_running", ExitError, fmt.Sprintf("experiment %q is %s", x.Name, x.Status), "only a running experiment accepts traffic", nil}
			}
			e, _ := s.Env(x.Env)
			p := plan{Action: "simulate", Flag: x.Flag, Env: x.Env, To: fmt.Sprintf("%d shoppers/s for %s into %q", max(o.Rate, 1), dur, x.Name), Production: e.IsProd()}
			confirm := fmt.Sprintf("go run ./tools/simulate-shoppers %d --rate %d --for %s --yes", x.ID, o.Rate, dur)
			var res simOut
			err = a.commitRun(p, dry, yes, confirm, func(context.Context) error {
				res, err = a.runSim(ex, s, x, o, dur)
				return err
			}, true)
			if err != nil || dry || res.Experiment == "" {
				return err
			}
			if a.jsonOut {
				return a.emit(res)
			}
			tw := a.table()
			fmt.Fprintf(a.out, "%d shoppers in %ds · %g%% enrolled · %d events sent · assignments match Flagsmith %d/%d\n",
				res.Shoppers, res.Seconds, res.Rollout, res.EventsSent, res.Matched, res.Checked)
			fmt.Fprintln(tw, "ARM\tVALUE\tIDENTITIES\tCONVERSIONS\tRATE")
			for _, r := range res.Arms {
				fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%.1f%%\n", r.Key, r.Value, r.Identities, r.Conversions, r.Rate*100)
			}
			tw.Flush()
			if v := res.Estimate; v != nil {
				fmt.Fprintf(a.out, "live estimate:     %s %+.0f%%, %.1f%% chance to win (%s)\n", v.Leader, v.Lift*100, v.ChanceToWin*100, v.Verdict)
			}
			if v := res.Flagsmith; v != nil {
				when := ""
				if v.AsOf != nil {
					when = ", as of " + v.AsOf.Local().Format("15:04:05")
				}
				fmt.Fprintf(a.out, "Flagsmith results: %s %+.0f%%, %.1f%% chance to win (%s)%s\n", v.Leader, v.Lift*100, v.ChanceToWin*100, v.Verdict, when)
			}
			if res.FlagsmithNote != "" {
				fmt.Fprintln(a.out, res.FlagsmithNote)
			}
			fmt.Fprintln(a.out, res.Note)
			return nil
		},
	}
	f := c.Flags()
	f.IntVar(&o.Rate, "rate", 40, "shoppers per second")
	f.DurationVar(&dur, "for", 30*time.Second, "how long to run")
	f.Float64Var(&o.BaseRate, "base", 0.10, "simulated chance that a control shopper buys")
	f.Float64Var(&o.Lift, "lift", 0.40, "simulated relative lift of the variant (0 = A/A test)")
	f.BoolVar(&dry, "dry-run", false, "show what would happen, send nothing")
	f.BoolVarP(&yes, "yes", "y", false, "run without asking")
	return c
}

func (a *app) runSim(ex backend.Experimenter, s *core.Snapshot, x core.Experiment, o live.Options, dur time.Duration) (simOut, error) {
	if o.Lift == 0 {
		o.Lift = 1e-9 // live.Options treats 0 as "default"; keep an explicit A/A test
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	o.FirstRefresh = -1 // ask once, after the run, so the results include it
	sim := live.New(ex, s, x, o)
	sim.Start(ctx)
	deadline := time.After(dur)
	progress := time.NewTicker(5 * time.Second)
	defer progress.Stop()
loop:
	for {
		select {
		case <-deadline:
			break loop
		case <-sim.Done():
			break loop
		case <-ctx.Done():
			break loop
		case <-progress.C:
			if !a.jsonOut {
				st := sim.Stats()
				fmt.Fprintf(os.Stderr, "… %ds: %d shoppers, %d events sent\n", int(st.Elapsed.Seconds()), st.Total, st.Sent)
			}
		}
	}
	sim.Stop()
	<-sim.Done()
	st := sim.Stats()
	if st.Phase == "failed" {
		return simOut{}, fmt.Errorf("simulation stopped: %s", st.Err)
	}
	res := simOut{Experiment: x.Name, Flag: x.Flag, Env: x.Env, Seconds: int(st.Elapsed.Seconds() + 0.5), Shoppers: st.Total, NotEnrolled: st.Outside,
		Rollout: st.Rollout, EventsSent: st.Sent, Checked: st.Checked, Matched: st.Matched,
		Note: "Assignments, events and results are Flagsmith's; only the shoppers' choice to buy is simulated."}
	var ctl core.ArmStats
	for _, arm := range st.Arms {
		res.Arms = append(res.Arms, simArm{Key: arm.Key, Value: arm.Value, Identities: arm.Stats.N, Conversions: arm.Stats.Conv,
			Rate: round3(arm.Stats.Rate()), Simulated: round3(arm.TrueRate)})
		if arm.Key == core.ControlKey {
			ctl = arm.Stats
		}
	}
	for _, arm := range st.Arms {
		if arm.Key == core.ControlKey {
			continue
		}
		if lift, p, ok := core.ChanceToWin(ctl, arm.Stats); ok && (res.Estimate == nil || p > res.Estimate.ChanceToWin) {
			res.Estimate = verdictOf(arm.Key, lift, p)
		}
	}
	// Flagsmith's own numbers, computed after this run's events arrived.
	rctx, rcancel := a.ctx()
	rerr := ex.RefreshResults(rctx, s, x)
	rcancel()
	switch {
	case rerr == nil:
		res.FlagsmithNote = "Flagsmith computed these results after this run."
		time.Sleep(3 * time.Second) // the computation runs in Flagsmith's background thread
	case errors.Is(rerr, backend.ErrThrottled):
		res.FlagsmithNote = "Flagsmith computes results at most every 5 minutes; these are from its last computation, run `flagtop experiments --json` later for newer ones."
	default:
		res.FlagsmithNote = "could not ask Flagsmith for new results: " + rerr.Error()
	}
	qctx, cancel := a.ctx()
	defer cancel()
	if be, err := a.backend(); err == nil {
		if xs, err := be.Experiments(qctx, s); err == nil {
			for _, y := range xs {
				if y.ID != x.ID || y.Env != x.Env {
					continue
				}
				for _, v := range y.Variants {
					if v.Name != core.ControlKey && v.WinProbability >= 0 && (res.Flagsmith == nil || v.WinProbability > res.Flagsmith.ChanceToWin) {
						res.Flagsmith = verdictOf(v.Name, v.Lift, v.WinProbability)
						if !y.ResultsAt.IsZero() {
							t := y.ResultsAt
							res.Flagsmith.AsOf = &t
						}
					}
				}
			}
		}
	}
	if res.Flagsmith == nil {
		res.FlagsmithNote += " Not enough data for a result yet (Flagsmith needs at least 50 identities and 5 conversions per variant)."
	}
	return res, nil
}
