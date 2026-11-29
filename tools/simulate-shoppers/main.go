// Command simulate-shoppers is a demo helper, not part of flagtop. It sends
// simulated shoppers through a running Flagsmith experiment so the demo has
// traffic (the hackathon rules allow simulated traffic).
//
// Each shopper is put in the group Flagsmith's rules give (checked against
// Flagsmith first), and every visit and purchase is sent to Flagsmith as a
// real event, so Flagsmith computes the results. Only the decision to buy is
// made up. It uses the same settings and key as flagtop.
//
//	go run ./tools/simulate-shoppers checkout_cta --for 2m
package main

import (
	"os"

	"github.com/mrwhats-it/flagtop/internal/cli"
)

func main() {
	root := cli.NewSimulator()
	if err := root.Execute(); err != nil {
		json, _ := root.PersistentFlags().GetBool("json")
		os.Exit(cli.Report(err, json))
	}
}
