package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
)

// cmdSeed fills a Flagsmith project with realistic demo flags, mirroring the
// built-in --demo data. Hidden: it is for demos and local testing.
func cmdSeed(a *app) *cobra.Command {
	var n int
	c := &cobra.Command{
		Use:    "seed",
		Short:  "Create demo flags in the configured Flagsmith project",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			be, err := a.backend()
			if err != nil {
				return err
			}
			fs, ok := be.(*backend.Flagsmith)
			if !ok {
				return fmt.Errorf("seed needs a real Flagsmith server, not --demo")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			s, err := fs.Load(ctx)
			if err != nil {
				return err
			}
			want := []string{"Development", "Staging", "Production"}
			for _, name := range want[min(len(s.Envs), 3):] {
				if err := fs.Raw(ctx, "POST", "/environments/", map[string]any{"name": name, "project": s.ProjectID}, nil); err != nil {
					return fmt.Errorf("create environment %s: %w", name, err)
				}
			}
			demo := backend.NewDemo(n)
			ds, _ := demo.Load(ctx)

			// tags
			tagID := map[string]int{}
			var existing []struct {
				ID    int    `json:"id"`
				Label string `json:"label"`
			}
			_ = fs.Raw(ctx, "GET", fmt.Sprintf("/projects/%d/tags/", s.ProjectID), nil, &struct {
				Results *[]struct {
					ID    int    `json:"id"`
					Label string `json:"label"`
				} `json:"results"`
			}{&existing})
			for _, t := range existing {
				tagID[t.Label] = t.ID
			}
			colors := []string{"#3d4db6", "#ea5a45", "#f1d502", "#60bd4e", "#fe5505", "#1492f4", "#9932cc"}
			for _, f := range ds.Flags {
				for _, t := range f.Tags {
					if _, ok := tagID[t]; ok {
						continue
					}
					var out struct {
						ID int `json:"id"`
					}
					if err := fs.Raw(ctx, "POST", fmt.Sprintf("/projects/%d/tags/", s.ProjectID),
						map[string]any{"label": t, "color": colors[len(tagID)%len(colors)], "project": s.ProjectID}, &out); err != nil {
						return fmt.Errorf("create tag %s: %w", t, err)
					}
					tagID[t] = out.ID
				}
			}

			created := 0
			for _, f := range ds.Flags {
				if _, ok := s.Flag(f.Name); ok {
					continue
				}
				var ids []int
				for _, t := range f.Tags {
					ids = append(ids, tagID[t])
				}
				init := ""
				for _, st := range f.States {
					if st.Value != "" {
						init = st.Value
					}
				}
				body := map[string]any{"name": f.Name, "description": f.Description, "default_enabled": false, "tags": ids}
				if init != "" {
					body["initial_value"] = init
				}
				if err := fs.Raw(ctx, "POST", fmt.Sprintf("/projects/%d/features/", s.ProjectID), body, nil); err != nil {
					return fmt.Errorf("create flag %s: %w", f.Name, err)
				}
				created++
			}
			// set per-environment states to match the demo pattern
			s, err = fs.Load(ctx)
			if err != nil {
				return err
			}
			changed := 0
			for _, df := range ds.Flags {
				for i, de := range ds.Envs {
					if i >= len(s.Envs) {
						break
					}
					dst := df.States[de.Key]
					e := s.Envs[i]
					f, ok := s.Flag(df.Name)
					if !ok {
						continue
					}
					cur := f.States[e.Key]
					if cur.Enabled == dst.Enabled && cur.Value == dst.Value {
						continue
					}
					en, val := dst.Enabled, dst.Value
					if err := fs.Apply(ctx, s, backend.Change{Flag: f.Name, Env: e.Name, Enabled: &en, Value: &val}); err != nil {
						return fmt.Errorf("set %s in %s: %w", f.Name, e.Name, err)
					}
					changed++
				}
			}
			fmt.Fprintf(a.out, "seeded project %q: %d flags created, %d states set, envs: %s\n", s.Project, created, changed, envNames(s.Envs))
			return nil
		},
	}
	c.Flags().IntVar(&n, "n", 30, "number of flags")
	return c
}

func envNames(xs []core.Env) string {
	var out []string
	for _, x := range xs {
		out = append(out, x.Name)
	}
	return strings.Join(out, ", ")
}
