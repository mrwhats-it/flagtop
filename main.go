// Command flagtop is a terminal dashboard and agent-friendly CLI for Flagsmith.
package main

import (
	"os"

	"github.com/mrwhats-it/flagtop/internal/cli"
)

func main() {
	root := cli.NewRoot()
	if err := root.Execute(); err != nil {
		json, _ := root.PersistentFlags().GetBool("json")
		os.Exit(cli.Report(err, json))
	}
}
