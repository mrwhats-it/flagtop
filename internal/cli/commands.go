// Package cli wires flagtop's commands. Every TUI screen has a command
// here with --json output so agents and scripts get the same data.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/mrwhats-it/flagtop/internal/agent"
	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
	"github.com/mrwhats-it/flagtop/internal/scan"
	"github.com/mrwhats-it/flagtop/internal/tui"
)

// Version is set at build time.
var Version = "0.3.1"

type app struct {
	jsonOut bool
	fields  string
	demo    bool
	apiURL  string
	apiKey  string
	project string
	codeDir string
	timeout time.Duration
	out     io.Writer
	in      io.Reader
	be      backend.Backend // injectable for tests

	resolvedURL, resolvedProject string
	isTTY                        func() bool
}

// Config is the optional ~/.config/flagtop/config.json.
type Config struct {
	APIURL  string `json:"api_url"`
	APIKey  string `json:"api_key"`
	Project string `json:"project"`
}

// ConfigPath returns the config file location.
func ConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "flagtop", "config.json")
}

func loadConfig() Config {
	var c Config
	if b, err := os.ReadFile(ConfigPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

func (a *app) backend() (backend.Backend, error) {
	if a.be != nil {
		return a.be, nil
	}
	if a.demo || os.Getenv("FLAGTOP_DEMO") == "1" {
		a.be = backend.NewDemo(0)
		return a.be, nil
	}
	cfg := loadConfig()
	first := func(xs ...string) string {
		for _, x := range xs {
			if x != "" {
				return x
			}
		}
		return ""
	}
	url := first(a.apiURL, os.Getenv("FLAGSMITH_API_URL"), cfg.APIURL, "http://localhost:8000")
	key := first(a.apiKey, os.Getenv("FLAGSMITH_API_KEY"), cfg.APIKey)
	proj := first(a.project, os.Getenv("FLAGSMITH_PROJECT"), cfg.Project)
	if key == "" {
		return nil, &CodedError{"no_api_key", ExitAuth, "no Flagsmith API key configured",
			"run `flagtop init` to connect, set FLAGSMITH_API_KEY, or try `flagtop --demo`", nil}
	}
	a.resolvedURL, a.resolvedProject = url, proj
	a.be = backend.NewFlagsmith(url, key, proj)
	return a.be, nil
}

func (a *app) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), a.timeout)
}

func (a *app) load() (backend.Backend, *core.Snapshot, error) {
	be, err := a.backend()
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := a.ctx()
	defer cancel()
	s, err := be.Load(ctx)
	return be, s, err
}

func (a *app) fieldList() []string {
	if a.fields == "" {
		return nil
	}
	return strings.Split(a.fields, ",")
}

func (a *app) emit(v any) error { return emitJSON(a.out, v, a.fieldList()) }

func (a *app) table() *tabwriter.Writer { return tabwriter.NewWriter(a.out, 2, 4, 2, ' ', 0) }

func (a *app) scanCode(s *core.Snapshot) (*scan.Result, error) {
	if a.codeDir == "" {
		return nil, nil
	}
	names := make([]string, len(s.Flags))
	for i, f := range s.Flags {
		names[i] = f.Name
	}
	return scan.Scan(a.codeDir, names)
}

// NewRoot builds the command tree.
func NewRoot() *cobra.Command {
	a := &app{out: os.Stdout, in: os.Stdin, timeout: 20 * time.Second,
		isTTY: func() bool { return term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stdin.Fd()) }}
	return newRoot(a)
}

// NewSimulator builds the separate demo program that sends simulated
// shoppers to an experiment (tools/simulate-shoppers). It is not part of the
// flagtop command: a flag dashboard should never make up traffic.
func NewSimulator() *cobra.Command {
	a := &app{out: os.Stdout, in: os.Stdin, timeout: 20 * time.Second,
		isTTY: func() bool { return term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stdin.Fd()) }}
	root := newRoot(a) // same settings, key and flags as flagtop
	sim := cmdSimulate(a)
	sim.Use = "simulate-shoppers EXPERIMENT"
	sim.Example = strings.ReplaceAll(sim.Example, "flagtop simulate", "go run ./tools/simulate-shoppers")
	sim.PersistentFlags().AddFlagSet(root.PersistentFlags())
	sim.SilenceUsage, sim.SilenceErrors = true, true
	return sim
}

func newRoot(a *app) *cobra.Command {
	var refresh time.Duration
	var askWith string
	var pick bool
	root := &cobra.Command{
		Use:   "flagtop",
		Short: "A keyboard-driven terminal dashboard for Flagsmith feature flags",
		Long: `flagtop is a terminal dashboard for Flagsmith (cloud or self-hosted).

Run it with no arguments to open the dashboard. Every screen is also a
command with --json output, so scripts and AI agents get the same data:

  flagtop flags --json              all flags and their state per environment
  flagtop diff staging production   what differs between two environments
  flagtop stale --code .            flags that are safe to clean up
  flagtop toggle new_checkout --env production --on --dry-run

Writes never happen silently: --dry-run shows the plan, and a write in a
non-interactive shell needs --yes (exit code 5 otherwise).

Configure with FLAGSMITH_API_URL (default http://localhost:8000),
FLAGSMITH_API_KEY (organisation API key) and FLAGSMITH_PROJECT (id or name),
or try it with no server at all: flagtop --demo

Let Claude Code and Codex use flagtop: flagtop skill install`,
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !a.isTTY() || a.jsonOut {
				return listFlags(a, "", "")
			}
			// first start: no key anywhere yet, walk through setup
			if a.be == nil && !a.demo && os.Getenv("FLAGTOP_DEMO") != "1" && !a.hasCredentials() {
				if err := runSetup(a); err != nil {
					return err
				}
			}
			be, err := a.backend()
			if err != nil {
				return err
			}
			if _, demo := be.(*backend.Demo); demo {
				// the ask panel's assistant runs flagtop too: keep it on demo data
				_ = os.Setenv("FLAGTOP_DEMO", "1")
			}
			opt := tui.Options{Backend: be, Refresh: refresh, ScanRoot: a.codeDir, Agent: agent.Detect(askWith), PickAtStart: pick}
			if opt.Agent != nil {
				// explain cost and access once, before the first question
				marker := filepath.Join(filepath.Dir(ConfigPath()), "ask-notice-accepted")
				if _, err := os.Stat(marker); err != nil {
					wd, _ := os.Getwd()
					opt.AskNotice = []string{
						"Before your first question:",
						"• Questions go to " + opt.Agent.Name() + " on this machine and use your own account. On the default model one answer cost us about $0.20-0.26; /model haiku is much cheaper.",
						"• It has " + agent.Access(opt.Agent) + ": it can run commands and edit files in " + wd + ". Start flagtop with FLAGTOP_ASK_READONLY=1 to limit it to flagtop commands.",
					}
					opt.OnAskAccepted = func() {
						_ = os.MkdirAll(filepath.Dir(marker), 0o700)
						_ = os.WriteFile(marker, []byte("ok\n"), 0o600)
					}
				}
			}
			if _, real := be.(*backend.Flagsmith); real {
				// show the last data instantly while fresh data loads
				cache := cachePath(a.resolvedURL, a.resolvedProject)
				opt.Initial = readCache(cache)
				opt.OnLoad = func(s *core.Snapshot) { writeCache(cache, s) }
				// change history, kept per server and project
				histProject := a.resolvedProject
				opt.HistoryFor = func(string) []core.Change { return readHistory(historyPath(a.resolvedURL, histProject)) }
				opt.OnChanges = func(_ string, ch []core.Change) { appendHistory(historyPath(a.resolvedURL, histProject), ch) }
				opt.OnProject = func(p backend.Project) string {
					cache = cachePath(a.resolvedURL, p.Name)
					histProject = p.Name
					cfg := loadConfig()
					if cfg.APIKey == "" && os.Getenv("FLAGSMITH_API_KEY") == "" {
						return ""
					}
					cfg.Project = p.Name
					if cfg.APIURL == "" {
						cfg.APIURL = a.resolvedURL
					}
					if err := saveConfig(cfg); err != nil {
						return "not saved: " + err.Error()
					}
					if os.Getenv("FLAGSMITH_PROJECT") != "" {
						return "saved, but FLAGSMITH_PROJECT overrides it at next start"
					}
					return "remembered for next start"
				}
			}
			if a.codeDir != "" {
				// the scan only needs flag names: take them from the saved snapshot when there is one,
				// so --code doesn't wait for a full load before the first frame (2-3 s on a real server)
				s := opt.Initial
				if s == nil {
					if _, ls, err := a.load(); err == nil {
						s = ls
					}
				}
				if s != nil {
					opt.Scan, _ = a.scanCode(s)
				}
			}
			m := tui.New(opt)
			_, err = tea.NewProgram(m).Run()
			return err
		},
	}
	pf := root.PersistentFlags()
	pf.BoolVar(&a.jsonOut, "json", false, "machine-readable JSON output")
	pf.StringVar(&a.fields, "fields", "", "with --json: comma-separated fields to keep (saves tokens)")
	pf.BoolVar(&a.demo, "demo", false, "use built-in demo data instead of a Flagsmith server")
	pf.StringVar(&a.apiURL, "api-url", "", "Flagsmith URL (env FLAGSMITH_API_URL)")
	pf.StringVar(&a.project, "project", "", "project id or name (env FLAGSMITH_PROJECT)")
	pf.StringVar(&a.codeDir, "code", "", "source directory to scan for flag references")
	pf.DurationVar(&a.timeout, "timeout", 20*time.Second, "network timeout")
	root.Flags().DurationVar(&refresh, "refresh", 30*time.Second, "dashboard auto-refresh interval (0 = off)")
	root.Flags().BoolVarP(&pick, "pick", "P", false, "start with the project list open (like claude --resume)")
	root.Flags().StringVar(&askWith, "ask-with", "", "assistant for the ask panel: claude, codex (not tested) or off (default: first found; env FLAGTOP_AGENT)")

	root.AddCommand(cmdFlags(a), cmdGet(a), cmdEnvs(a), cmdDiff(a), cmdStale(a), cmdToggle(a), cmdSet(a),
		cmdPromote(a), cmdArchive(a), cmdRefs(a), cmdExperiments(a), cmdExperiment(a), cmdSchema(root), cmdSeed(a), cmdConfig(a), cmdSkill(a), cmdInit(a), cmdShopConfig(a), cmdChanges(a))
	return root
}

// ---------- read commands ----------

type flagOut struct {
	Flag    string            `json:"flag"`
	On      map[string]bool   `json:"on"`
	Value   map[string]string `json:"value,omitempty"`
	Type    string            `json:"type,omitempty"`
	Tags    []string          `json:"tags,omitempty"`
	AgeDays int               `json:"age_days"`
}

func listFlags(a *app, env, query string) error {
	_, s, err := a.load()
	if err != nil {
		return err
	}
	var envs []core.Env
	if env != "" {
		e, ok := s.Env(env)
		if !ok {
			return envNotFound(s, env)
		}
		envs = []core.Env{e}
	} else {
		envs = s.Envs
	}
	now := time.Now()
	var rows []flagOut
	for _, f := range s.Flags {
		if !core.Match(f, s, query) {
			continue
		}
		o := flagOut{Flag: f.Name, On: map[string]bool{}, Tags: f.Tags, AgeDays: int(now.Sub(f.Created).Hours() / 24)}
		if f.Type == "MULTIVARIATE" {
			o.Type = "multivariate"
		}
		for _, e := range envs {
			if st, ok := f.States[e.Key]; ok {
				o.On[e.Name] = st.Enabled
				if st.Value != "" {
					if o.Value == nil {
						o.Value = map[string]string{}
					}
					o.Value[e.Name] = st.Value
				}
			}
		}
		rows = append(rows, o)
	}
	if a.jsonOut && env != "" {
		// one environment: flat rows, the cheapest shape for an agent to read
		type oneEnv struct {
			Flag  string   `json:"flag"`
			On    bool     `json:"on"`
			Value string   `json:"value,omitempty"`
			Tags  []string `json:"tags,omitempty"`
		}
		out := []oneEnv{}
		for _, r := range rows {
			out = append(out, oneEnv{r.Flag, r.On[envs[0].Name], r.Value[envs[0].Name], r.Tags})
		}
		return a.emit(out)
	}
	if a.jsonOut {
		if rows == nil {
			rows = []flagOut{}
		}
		return a.emit(rows)
	}
	tw := a.table()
	hdr := []string{"FLAG"}
	for _, e := range envs {
		hdr = append(hdr, strings.ToUpper(e.Name))
	}
	fmt.Fprintln(tw, strings.Join(append(hdr, "TAGS"), "\t"))
	for _, r := range rows {
		cells := []string{r.Flag}
		for _, e := range envs {
			on, ok := r.On[e.Name]
			c := "-"
			if ok {
				c = onOff(on)
			}
			cells = append(cells, c)
		}
		fmt.Fprintln(tw, strings.Join(append(cells, strings.Join(r.Tags, ",")), "\t"))
	}
	return tw.Flush()
}

func cmdFlags(a *app) *cobra.Command {
	var env, q string
	c := &cobra.Command{
		Use:   "flags",
		Short: "List flags with their on/off state in every environment",
		Example: `  flagtop flags
  flagtop flags --env production --json
  flagtop flags --query "tag:checkout off:prod" --json --fields flag,on`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return listFlags(a, env, q) },
	}
	c.Flags().StringVar(&env, "env", "", "only this environment")
	c.Flags().StringVarP(&q, "query", "q", "", `filter: words match name/description; also "tag:x", "on:env", "off:env"`)
	return c
}

func cmdGet(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "get FLAG",
		Short: "Show one flag in detail (all environments, values, overrides, code refs)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := a.load()
			if err != nil {
				return err
			}
			f, ok := s.Flag(args[0])
			if !ok {
				return flagNotFound(s, args[0])
			}
			type envState struct {
				Env       string    `json:"env"`
				On        bool      `json:"on"`
				Value     string    `json:"value,omitempty"`
				Updated   time.Time `json:"updated"`
				Overrides int       `json:"segment_overrides,omitempty"`
			}
			out := struct {
				Flag        string     `json:"flag"`
				Description string     `json:"description,omitempty"`
				Type        string     `json:"type"`
				Tags        []string   `json:"tags,omitempty"`
				Owners      []string   `json:"owners,omitempty"`
				Created     time.Time  `json:"created"`
				States      []envState `json:"states"`
				CodeRefs    []scan.Ref `json:"code_refs,omitempty"`
			}{Flag: f.Name, Description: f.Description, Type: f.Type, Tags: f.Tags, Owners: f.Owners, Created: f.Created}
			for _, e := range s.Envs {
				if st, ok := f.States[e.Key]; ok {
					out.States = append(out.States, envState{e.Name, st.Enabled, st.Value, st.Updated, st.SegmentOverrides})
				}
			}
			if sc, err := a.scanCode(s); err == nil && sc != nil {
				out.CodeRefs = sc.RefsFor(f.Name)
			}
			if a.jsonOut {
				return a.emit(out)
			}
			fmt.Fprintf(a.out, "%s  (%s)\n", out.Flag, strings.ToLower(out.Type))
			if out.Description != "" {
				fmt.Fprintln(a.out, out.Description)
			}
			tw := a.table()
			for _, st := range out.States {
				fmt.Fprintf(tw, "  %s\t%s\t%s\tchanged %s ago\n", st.Env, onOff(st.On), st.Value, core.Age(time.Now(), st.Updated))
			}
			tw.Flush()
			for _, r := range out.CodeRefs {
				fmt.Fprintf(a.out, "  ref %s:%d\n", r.File, r.Line)
			}
			return nil
		},
	}
}

func cmdEnvs(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "envs",
		Short: "List environments of the project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := a.load()
			if err != nil {
				return err
			}
			type envOut struct {
				Name string `json:"name"`
				ID   int    `json:"id"`
				Prod bool   `json:"production"`
			}
			var out []envOut
			for _, e := range s.Envs {
				out = append(out, envOut{e.Name, e.ID, e.IsProd()})
			}
			if a.jsonOut {
				return a.emit(out)
			}
			tw := a.table()
			fmt.Fprintln(tw, "ENVIRONMENT\tID\tPRODUCTION")
			for _, e := range out {
				fmt.Fprintf(tw, "%s\t%d\t%v\n", e.Name, e.ID, e.Prod)
			}
			return tw.Flush()
		},
	}
}

func cmdDiff(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "diff ENV_A ENV_B",
		Short:   "Show flags whose state differs between two environments",
		Example: "  flagtop diff staging production --json",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := a.load()
			if err != nil {
				return err
			}
			ea, ok := s.Env(args[0])
			if !ok {
				return envNotFound(s, args[0])
			}
			eb, ok := s.Env(args[1])
			if !ok {
				return envNotFound(s, args[1])
			}
			rows := core.Diff(s, ea, eb)
			// flat rows: a_on/b_on are null when the flag has no state there
			type row struct {
				Flag   string `json:"flag"`
				Change string `json:"change"`
				AOn    *bool  `json:"a_on"`
				BOn    *bool  `json:"b_on"`
				AValue string `json:"a_value,omitempty"`
				BValue string `json:"b_value,omitempty"`
			}
			out := struct {
				A      string `json:"a"`
				B      string `json:"b"`
				Differ int    `json:"differ"`
				Total  int    `json:"total"`
				Rows   []row  `json:"rows"`
			}{A: ea.Name, B: eb.Name, Differ: len(rows), Total: len(s.Flags), Rows: []row{}}
			for _, r := range rows {
				x := row{Flag: r.Flag, Change: string(r.Kind)}
				if r.A != nil {
					on := r.A.Enabled
					x.AOn, x.AValue = &on, r.A.Value
				}
				if r.B != nil {
					on := r.B.Enabled
					x.BOn, x.BValue = &on, r.B.Value
				}
				out.Rows = append(out.Rows, x)
			}
			if a.jsonOut {
				return a.emit(out)
			}
			fmt.Fprintf(a.out, "%s → %s: %d of %d flags differ\n", ea.Name, eb.Name, out.Differ, out.Total)
			if len(rows) == 0 {
				return nil
			}
			tw := a.table()
			fmt.Fprintf(tw, "FLAG\t%s\t%s\tCHANGE\n", strings.ToUpper(ea.Name), strings.ToUpper(eb.Name))
			cell := func(on *bool, v string) string {
				if on == nil {
					return "-"
				}
				if v != "" {
					return onOff(*on) + " " + v
				}
				return onOff(*on)
			}
			for _, r := range out.Rows {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Flag, cell(r.AOn, r.AValue), cell(r.BOn, r.BValue), r.Change)
			}
			return tw.Flush()
		},
	}
}

func cmdStale(a *app) *cobra.Command {
	var idle, minAge int
	c := &cobra.Command{
		Use:   "stale",
		Short: "Find flags that are probably safe to remove",
		Long: `Scores each flag 0-100 (higher = safer to remove) using:
  fully_rolled_out  on in every environment with the same value
  off_everywhere    off in every environment
  unchanged         no state change for --idle days
  no_code_refs      not referenced in --code (only when --code is given)`,
		Example: "  flagtop stale --code . --json --fields flag,score,reasons",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := a.load()
			if err != nil {
				return err
			}
			sc, err := a.scanCode(s)
			if err != nil {
				return err
			}
			var refs map[string]int
			if sc != nil {
				refs = sc.Counts
			}
			rows := core.Stale(s, core.StaleOptions{IdleDays: idle, MinAgeDays: minAge, CodeRefs: refs})
			if a.jsonOut {
				if rows == nil {
					rows = []core.StaleRow{}
				}
				return a.emit(rows)
			}
			if len(rows) == 0 {
				fmt.Fprintln(a.out, "No stale flags.")
				return nil
			}
			tw := a.table()
			fmt.Fprintln(tw, "FLAG\tSCORE\tIDLE\tREASONS\tSUGGESTION")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%d\t%dd\t%s\t%s\n", r.Flag, r.Score, r.IdleDays, strings.Join(r.Reasons, ","), r.Suggestion)
			}
			return tw.Flush()
		},
	}
	c.Flags().IntVar(&idle, "idle", 30, "days without changes before a flag counts as unchanged")
	c.Flags().IntVar(&minAge, "min-age", 14, "ignore flags younger than this many days")
	return c
}

func cmdRefs(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "refs [FLAG]",
		Short: "Find flag references in code (and SDK calls to flags that don't exist)",
		Example: `  flagtop refs --code ./src --json
  flagtop refs new_checkout_flow --code .`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.codeDir == "" {
				a.codeDir = "."
			}
			_, s, err := a.load()
			if err != nil {
				return err
			}
			sc, err := a.scanCode(s)
			if err != nil {
				return err
			}
			refs := sc.Refs
			if len(args) == 1 {
				if _, ok := s.Flag(args[0]); !ok {
					return flagNotFound(s, args[0])
				}
				refs = sc.RefsFor(args[0])
			}
			unused := []string{}
			for _, f := range s.Flags {
				if sc.Counts[f.Name] == 0 {
					unused = append(unused, f.Name)
				}
			}
			if refs == nil {
				refs = []scan.Ref{}
			}
			unknown := sc.Unknown
			if unknown == nil {
				unknown = []scan.Ref{}
			}
			out := struct {
				Files   int        `json:"files_scanned"`
				Refs    []scan.Ref `json:"refs"`
				Unused  []string   `json:"unused_flags,omitempty"`
				Missing []scan.Ref `json:"missing_in_flagsmith"`
			}{sc.Files, refs, nil, unknown}
			if len(args) == 0 {
				out.Unused = unused
			}
			if a.jsonOut {
				return a.emit(out)
			}
			fmt.Fprintf(a.out, "scanned %d files\n", sc.Files)
			for _, r := range refs {
				fmt.Fprintf(a.out, "%s\t%s:%d\n", r.Flag, r.File, r.Line)
			}
			if len(out.Unused) > 0 {
				fmt.Fprintf(a.out, "\nnot referenced in code (%d): %s\n", len(out.Unused), strings.Join(out.Unused, ", "))
			}
			if len(unknown) > 0 {
				fmt.Fprintln(a.out, "\nSDK calls to flags missing in Flagsmith:")
				for _, r := range unknown {
					fmt.Fprintf(a.out, "  %s\t%s:%d\n", r.Flag, r.File, r.Line)
				}
			}
			return nil
		},
	}
}

func cmdExperiments(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "experiments",
		Aliases: []string{"exp"},
		Short:   "List experiments with their leading variant and win probability",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			be, s, err := a.load()
			if err != nil {
				return err
			}
			ctx, cancel := a.ctx()
			defer cancel()
			xs, err := be.Experiments(ctx, s)
			if err != nil {
				return err
			}
			type expOut struct {
				Name     string               `json:"name"`
				Flag     string               `json:"flag"`
				Env      string               `json:"env"`
				Status   string               `json:"status"`
				Metric   string               `json:"metric,omitempty"`
				Rollout  float64              `json:"rollout_percent,omitempty"`
				AsOf     *time.Time           `json:"results_as_of,omitempty"`
				Leader   string               `json:"leader,omitempty"`
				WinProb  float64              `json:"win_probability,omitempty"`
				Verdict  string               `json:"verdict"`
				Variants []core.VariantResult `json:"variants,omitempty"`
			}
			out := []expOut{}
			for _, x := range xs {
				o := expOut{Name: x.Name, Flag: x.Flag, Env: x.Env, Status: x.Status, Metric: x.Metric, Variants: x.Variants, Verdict: "no_data"}
				if x.Rollout > 0 {
					o.Rollout = x.Rollout
				}
				if !x.ResultsAt.IsZero() {
					t := x.ResultsAt
					o.AsOf = &t
				}
				best := -1.0
				for _, v := range x.Variants {
					if v.WinProbability > best {
						best, o.Leader = v.WinProbability, v.Name
					}
				}
				if best >= 0 {
					o.WinProb = best
					o.Verdict = "inconclusive"
					if best >= 0.95 {
						o.Verdict = "winner"
					}
				}
				out = append(out, o)
			}
			if a.jsonOut {
				return a.emit(out)
			}
			tw := a.table()
			fmt.Fprintln(tw, "EXPERIMENT\tFLAG\tENV\tSTATUS\tLEADER\tVERDICT")
			for _, o := range out {
				lead := "-"
				if o.Leader != "" {
					lead = fmt.Sprintf("%s (%.0f%%)", o.Leader, o.WinProb*100)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", o.Name, o.Flag, o.Env, o.Status, lead, o.Verdict)
			}
			return tw.Flush()
		},
	}
}

// ---------- write commands ----------

// plan is what a write would do. Agents read it from --dry-run.
type plan struct {
	Action     string `json:"action"`
	Flag       string `json:"flag"`
	Env        string `json:"env,omitempty"`
	From       any    `json:"from,omitempty"`
	To         any    `json:"to,omitempty"`
	Production bool   `json:"production"`
	Noop       bool   `json:"noop,omitempty"`
	Applied    bool   `json:"applied"`
	Confirm    string `json:"confirm_with,omitempty"`
}

// commit applies a plan if allowed: --dry-run never writes; non-interactive
// writes need --yes; interactive writes ask.
func (a *app) commit(p plan, dry, yes bool, confirmCmd string, do func(context.Context) error) error {
	return a.commitRun(p, dry, yes, confirmCmd, do, false)
}

// commitRun is commit; with quiet, a successful run reports nothing so the
// caller can print its own result (one JSON document per command).
func (a *app) commitRun(p plan, dry, yes bool, confirmCmd string, do func(context.Context) error, quiet bool) error {
	if p.Noop {
		return a.report(p, "nothing to do: already in that state")
	}
	if dry {
		p.Confirm = confirmCmd
		return a.report(p, "dry run, nothing changed")
	}
	if !yes {
		if !a.isTTY() || a.jsonOut {
			p.Confirm = confirmCmd
			return &CodedError{"confirmation_required", ExitNeedConfirm,
				fmt.Sprintf("%s %s needs confirmation", p.Action, p.Flag), "re-run with --yes to apply: " + confirmCmd, p}
		}
		warn := ""
		if p.Production {
			warn = " [PRODUCTION]"
		}
		fmt.Fprintf(a.out, "%s %s in %s: %v → %v%s\nApply? [y/N] ", p.Action, p.Flag, p.Env, p.From, p.To, warn)
		line, _ := bufio.NewReader(a.in).ReadString('\n')
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			fmt.Fprintln(a.out, "cancelled, nothing changed")
			return nil
		}
	}
	ctx, cancel := a.ctx()
	defer cancel()
	if err := do(ctx); err != nil {
		return err
	}
	p.Applied = true
	if quiet {
		return nil
	}
	return a.report(p, "applied")
}

func (a *app) report(p plan, human string) error {
	if a.jsonOut {
		return a.emit(p)
	}
	env := ""
	if p.Env != "" {
		env = " in " + p.Env
	}
	if p.From == nil && p.To != nil {
		fmt.Fprintf(a.out, "%s %s%s: %v (%s)\n", p.Action, p.Flag, env, p.To, human)
	} else if p.From != nil || p.To != nil {
		fmt.Fprintf(a.out, "%s %s%s: %v → %v (%s)\n", p.Action, p.Flag, env, p.From, p.To, human)
	} else {
		fmt.Fprintf(a.out, "%s %s%s (%s)\n", p.Action, p.Flag, env, human)
	}
	if p.Confirm != "" && !p.Applied {
		fmt.Fprintln(a.out, "to apply: "+p.Confirm)
	}
	return nil
}

func cmdToggle(a *app) *cobra.Command {
	var env string
	var on, off, dry, yes bool
	c := &cobra.Command{
		Use:   "toggle FLAG --env ENV [--on|--off]",
		Short: "Turn a flag on or off in one environment (flips it if neither --on nor --off)",
		Example: `  flagtop toggle new_checkout_flow --env staging --on
  flagtop toggle new_checkout_flow --env production --off --dry-run --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if on && off {
				return &CodedError{"usage", ExitUsage, "--on and --off are mutually exclusive", "", nil}
			}
			if env == "" {
				return &CodedError{"usage", ExitUsage, "--env is required", "run `flagtop envs` to list environments", nil}
			}
			be, s, err := a.load()
			if err != nil {
				return err
			}
			f, ok := s.Flag(args[0])
			if !ok {
				return flagNotFound(s, args[0])
			}
			e, ok := s.Env(env)
			if !ok {
				return envNotFound(s, env)
			}
			st := f.States[e.Key]
			to := !st.Enabled
			if on {
				to = true
			} else if off {
				to = false
			}
			p := plan{Action: "toggle", Flag: f.Name, Env: e.Name, From: onOff(st.Enabled), To: onOff(to), Production: e.IsProd(), Noop: to == st.Enabled}
			flag := "--on"
			if !to {
				flag = "--off"
			}
			confirm := fmt.Sprintf("flagtop toggle %s --env %s %s --yes", f.Name, shellQuote(e.Name), flag)
			return a.commit(p, dry, yes, confirm, func(ctx context.Context) error {
				return be.Apply(ctx, s, backend.Change{Flag: f.Name, Env: e.Name, Enabled: &to})
			})
		},
	}
	c.Flags().StringVar(&env, "env", "", "environment name, prefix or id (required)")
	c.Flags().BoolVar(&on, "on", false, "turn on")
	c.Flags().BoolVar(&off, "off", false, "turn off")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would change, change nothing")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "apply without asking")
	return c
}

func cmdSet(a *app) *cobra.Command {
	var env, value string
	var dry, yes bool
	c := &cobra.Command{
		Use:     "set FLAG --env ENV --value VALUE",
		Short:   "Change a flag's value (remote config) in one environment",
		Example: `  flagtop set rate_limit_v2 --env staging --value 500 --dry-run`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if env == "" || !cmd.Flags().Changed("value") {
				return &CodedError{"usage", ExitUsage, "--env and --value are required", "", nil}
			}
			be, s, err := a.load()
			if err != nil {
				return err
			}
			f, ok := s.Flag(args[0])
			if !ok {
				return flagNotFound(s, args[0])
			}
			e, ok := s.Env(env)
			if !ok {
				return envNotFound(s, env)
			}
			old := f.States[e.Key].Value
			p := plan{Action: "set", Flag: f.Name, Env: e.Name, From: old, To: value, Production: e.IsProd(), Noop: old == value}
			confirm := fmt.Sprintf("flagtop set %s --env %s --value %s --yes", f.Name, shellQuote(e.Name), shellQuote(value))
			return a.commit(p, dry, yes, confirm, func(ctx context.Context) error {
				return be.Apply(ctx, s, backend.Change{Flag: f.Name, Env: e.Name, Value: &value})
			})
		},
	}
	c.Flags().StringVar(&env, "env", "", "environment (required)")
	c.Flags().StringVar(&value, "value", "", "new value (required)")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would change, change nothing")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "apply without asking")
	return c
}

func cmdPromote(a *app) *cobra.Command {
	var from, to string
	var dry, yes bool
	c := &cobra.Command{
		Use:     "promote FLAG --from ENV --to ENV",
		Short:   "Copy a flag's on/off state and value from one environment to another",
		Example: `  flagtop promote new_checkout_flow --from staging --to production --dry-run`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if from == "" || to == "" {
				return &CodedError{"usage", ExitUsage, "--from and --to are required", "", nil}
			}
			be, s, err := a.load()
			if err != nil {
				return err
			}
			f, ok := s.Flag(args[0])
			if !ok {
				return flagNotFound(s, args[0])
			}
			ea, ok := s.Env(from)
			if !ok {
				return envNotFound(s, from)
			}
			eb, ok := s.Env(to)
			if !ok {
				return envNotFound(s, to)
			}
			sa, okA := f.States[ea.Key]
			sb := f.States[eb.Key]
			if !okA {
				return &CodedError{"not_found", ExitNotFound, f.Name + " has no state in " + ea.Name, "", nil}
			}
			type st struct {
				On    bool   `json:"on"`
				Value string `json:"value,omitempty"`
			}
			p := plan{Action: "promote", Flag: f.Name, Env: eb.Name, From: st{sb.Enabled, sb.Value}, To: st{sa.Enabled, sa.Value},
				Production: eb.IsProd(), Noop: sa.Enabled == sb.Enabled && sa.Value == sb.Value}
			confirm := fmt.Sprintf("flagtop promote %s --from %s --to %s --yes", f.Name, shellQuote(ea.Name), shellQuote(eb.Name))
			en, val := sa.Enabled, sa.Value
			return a.commit(p, dry, yes, confirm, func(ctx context.Context) error {
				return be.Apply(ctx, s, backend.Change{Flag: f.Name, Env: eb.Name, Enabled: &en, Value: &val})
			})
		},
	}
	c.Flags().StringVar(&from, "from", "", "source environment (required)")
	c.Flags().StringVar(&to, "to", "", "target environment (required)")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would change, change nothing")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "apply without asking")
	return c
}

func cmdArchive(a *app) *cobra.Command {
	var dry, yes bool
	c := &cobra.Command{
		Use:   "archive FLAG",
		Short: "Archive a flag (hidden everywhere, restorable in Flagsmith)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			be, s, err := a.load()
			if err != nil {
				return err
			}
			f, ok := s.Flag(args[0])
			if !ok {
				return flagNotFound(s, args[0])
			}
			p := plan{Action: "archive", Flag: f.Name, Production: true}
			return a.commit(p, dry, yes, fmt.Sprintf("flagtop archive %s --yes", f.Name), func(ctx context.Context) error {
				return be.Archive(ctx, s, f.Name)
			})
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would change, change nothing")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "apply without asking")
	return c
}

func cmdConfig(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Show where flagtop reads its settings from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := loadConfig()
			key := os.Getenv("FLAGSMITH_API_KEY")
			src := "env"
			if key == "" {
				key, src = cfg.APIKey, "config file"
			}
			if key == "" {
				src = "missing"
			}
			out := map[string]string{"config_file": ConfigPath(), "api_key_source": src,
				"api_url": firstNonEmpty(a.apiURL, os.Getenv("FLAGSMITH_API_URL"), cfg.APIURL, "http://localhost:8000"),
				"project": firstNonEmpty(a.project, os.Getenv("FLAGSMITH_PROJECT"), cfg.Project, "(first project)")}
			if a.jsonOut {
				return a.emit(out)
			}
			for _, k := range []string{"config_file", "api_url", "project", "api_key_source"} {
				fmt.Fprintf(a.out, "%-15s %s\n", k, out[k])
			}
			return nil
		},
	}
}

// ---------- helpers ----------

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'$`\\!*?;&|<>(){}[]#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func envNotFound(s *core.Snapshot, ref string) error {
	var names []string
	for _, e := range s.Envs {
		names = append(names, e.Name)
	}
	return &CodedError{"not_found", ExitNotFound, fmt.Sprintf("environment %q not found", ref),
		"valid environments: " + strings.Join(names, ", "), nil}
}

func flagNotFound(s *core.Snapshot, name string) error {
	// suggest close names
	var sugg []string
	ln := strings.ToLower(name)
	for _, f := range s.Flags {
		lf := strings.ToLower(f.Name)
		if strings.Contains(lf, ln) || strings.Contains(ln, lf) || levenshtein(lf, ln) <= 3 {
			sugg = append(sugg, f.Name)
		}
		if len(sugg) == 5 {
			break
		}
	}
	hint := "run `flagtop flags --json --fields flag` to list flags"
	if len(sugg) > 0 {
		hint = "did you mean: " + strings.Join(sugg, ", ")
	}
	return &CodedError{"not_found", ExitNotFound, fmt.Sprintf("flag %q not found", name), hint, nil}
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
