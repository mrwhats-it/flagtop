package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// cmdSchema prints a machine-readable description of every command, so an
// agent can discover the interface in one call instead of reading --help.
func cmdSchema(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print every command, flag and exit code as JSON (for agents)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			type flagDoc struct {
				Name    string `json:"name"`
				Type    string `json:"type"`
				Usage   string `json:"usage"`
				Default string `json:"default,omitempty"`
			}
			type cmdDoc struct {
				Use     string    `json:"use"`
				Short   string    `json:"short"`
				Example string    `json:"example,omitempty"`
				Flags   []flagDoc `json:"flags,omitempty"`
				Writes  bool      `json:"writes,omitempty"`
			}
			writes := map[string]bool{"toggle": true, "set": true, "promote": true, "archive": true}
			var cmds []cmdDoc
			for _, c := range root.Commands() {
				if c.Hidden || c.Name() == "help" || c.Name() == "completion" || c.Name() == "schema" {
					continue
				}
				d := cmdDoc{Use: c.Use, Short: c.Short, Example: c.Example, Writes: writes[c.Name()]}
				c.LocalFlags().VisitAll(func(f *pflag.Flag) {
					def := f.DefValue
					if def == "false" || def == "" {
						def = ""
					}
					d.Flags = append(d.Flags, flagDoc{f.Name, f.Value.Type(), f.Usage, def})
				})
				cmds = append(cmds, d)
			}
			var global []flagDoc
			root.PersistentFlags().VisitAll(func(f *pflag.Flag) {
				global = append(global, flagDoc{f.Name, f.Value.Type(), f.Usage, ""})
			})
			out := map[string]any{
				"tool":         "flagtop",
				"version":      Version,
				"global_flags": global,
				"commands":     cmds,
				"exit_codes": map[string]string{
					fmt.Sprint(ExitOK): "ok", fmt.Sprint(ExitError): "error", fmt.Sprint(ExitUsage): "usage",
					fmt.Sprint(ExitAuth): "auth", fmt.Sprint(ExitNotFound): "not_found",
					fmt.Sprint(ExitNeedConfirm): "confirmation_required (re-run with --yes)",
					fmt.Sprint(ExitNetwork):     "network", fmt.Sprint(ExitUnsupported): "unsupported",
				},
				"errors": `JSON on stderr: {"error":{"code","message","hint","data"}}`,
				"safety": "writes accept --dry-run; without a TTY they require --yes, else exit 5 with the plan in error.data",
			}
			b, err := json.Marshal(out)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(b))
			return err
		},
	}
}
