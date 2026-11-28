package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// cmdShopConfig writes examples/shop/config.js: the Flagsmith URL and the
// client-side environment keys of the current project. Environment keys are
// public by design (apps ship them to browsers); the admin API key is never
// written there.
func cmdShopConfig(a *app) *cobra.Command {
	var out string
	c := &cobra.Command{
		Use:    "shop-config",
		Short:  "Write the sample shop's config.js for the current project",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := a.load()
			if err != nil {
				return err
			}
			envs := map[string]string{}
			def := ""
			for _, e := range s.Envs {
				envs[e.Name] = e.Key
				if e.IsProd() || def == "" {
					def = e.Name
				}
			}
			// browsers may try IPv6 ::1 for "localhost" and hang, while Docker
			// publishes on 127.0.0.1 only: use the IPv4 address
			apiURL := strings.Replace(a.resolvedURL, "://localhost", "://127.0.0.1", 1)
			cfg := map[string]any{"apiUrl": apiURL, "project": s.Project, "environments": envs, "defaultEnvironment": def, "refreshSeconds": 3}
			b, _ := json.MarshalIndent(cfg, "", "  ")
			js := "// written by `flagtop shop-config` for project " + s.Project + "\nwindow.FLAGTOP_SHOP = " + string(b) + ";\n"
			if out == "-" {
				_, err = fmt.Fprint(a.out, js)
				return err
			}
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(out, []byte(js), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "wrote %s for project %q (%d environments)\n", out, s.Project, len(envs))
			return nil
		},
	}
	c.Flags().StringVarP(&out, "out", "o", "examples/shop/config.js", "file to write, or - for stdout")
	return c
}
