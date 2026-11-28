package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrwhats-it/flagtop/internal/core"
)

// The change history is a JSON-lines file per server and project, next to
// the snapshot cache. Newest changes are appended at the end.

const historyKeep = 500

func historyPath(url, project string) string {
	p := cachePath(url, project)
	if p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "history-"+filepath.Base(p)[len("snapshot-"):len(filepath.Base(p))-len(".json")]+".jsonl")
}

// readHistory returns saved changes, newest first.
func readHistory(path string) []core.Change {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var all []core.Change
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var c core.Change
		if json.Unmarshal(sc.Bytes(), &c) == nil && c.Flag != "" {
			all = append(all, c)
		}
	}
	if len(all) > historyKeep {
		all = all[len(all)-historyKeep:]
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all
}

// appendHistory saves changes (given newest first) and trims the file.
func appendHistory(path string, ch []core.Change) {
	if path == "" || len(ch) == 0 {
		return
	}
	old := readHistory(path) // newest first
	all := append(append([]core.Change(nil), ch...), old...)
	if len(all) > historyKeep {
		all = all[:historyKeep]
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for i := len(all) - 1; i >= 0; i-- { // oldest first on disk
		b, _ := json.Marshal(all[i])
		w.Write(append(b, '\n'))
	}
	w.Flush()
	f.Close()
	_ = os.Rename(tmp, path)
}

func cmdChanges(a *app) *cobra.Command {
	var limit int
	c := &cobra.Command{
		Use:   "changes",
		Short: "Recent flag changes seen by flagtop (made anywhere), newest first",
		Long: `flagtop compares each load with the previous one and records every
difference: flips and value edits made in flagtop, on the Flagsmith website,
by an assistant or by CI. This command also records changes since the last
time flagtop ran, then prints the history.`,
		Example: "  flagtop changes --json --limit 10",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := a.load()
			if err != nil {
				return err
			}
			cache, hist := cachePath(a.resolvedURL, a.resolvedProject), ""
			hist = historyPath(a.resolvedURL, a.resolvedProject)
			if prev := readCache(cache); prev != nil {
				appendHistory(hist, core.Changes(prev, s, time.Now()))
			}
			writeCache(cache, s)
			all := readHistory(hist)
			if limit > 0 && len(all) > limit {
				all = all[:limit]
			}
			if a.jsonOut {
				if all == nil {
					all = []core.Change{}
				}
				return a.emit(all)
			}
			if len(all) == 0 {
				fmt.Fprintln(a.out, "No changes recorded yet. flagtop records changes it sees between runs.")
				return nil
			}
			tw := a.table()
			fmt.Fprintln(tw, "WHEN\tFLAG\tENV\tCHANGE")
			for _, ch := range all {
				what := ch.From + " → " + ch.To
				if ch.Kind == core.ChangeCreated || ch.Kind == core.ChangeRemoved {
					what = ch.Kind
				}
				when := core.Age(time.Now(), ch.Time) + " ago"
				if when == "now ago" {
					when = "just now"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", when, ch.Flag, ch.Env, what)
			}
			return tw.Flush()
		},
	}
	c.Flags().IntVar(&limit, "limit", 50, "show at most this many changes")
	return c
}
