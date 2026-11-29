package tui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mrwhats-it/flagtop/internal/agent"
	"github.com/mrwhats-it/flagtop/internal/core"
	"github.com/mrwhats-it/flagtop/internal/scan"
)

// Remove a stale flag from the code (R on the Stale screen):
//  1. flagtop prepares an instruction and shows it above the ask box;
//     nothing runs until the user presses enter (or edits it with e);
//  2. the assistant edits the code in the --code folder;
//  3. flagtop shows `git diff` in the panel and asks whether to archive
//     the flag in Flagsmith; the code change can be undone with git.

const maxDiffLines = 400

type diffMsg struct {
	flag  string
	lines []string
	err   error
	scan  *scan.Result
}

// cleanupRoot is the absolute code folder, or "" when flagtop has none.
func (m Model) cleanupRoot() string {
	if m.opt.ScanRoot == "" {
		return ""
	}
	if abs, err := filepath.Abs(m.opt.ScanRoot); err == nil {
		return abs
	}
	return m.opt.ScanRoot
}

// planRemove fills the suggested instruction for the selected stale flag.
func (m Model) planRemove() (tea.Model, tea.Cmd) {
	if len(m.staleRows) == 0 || m.snap == nil {
		return m, nil
	}
	switch {
	case m.opt.Agent == nil:
		return m, m.setToast("install Claude Code or Codex to remove flags from code", true)
	case agent.Access(m.opt.Agent) == "read-only":
		return m, m.setToast("the ask panel is read-only (FLAGTOP_ASK_READONLY): it can't edit code", true)
	case m.cleanupRoot() == "":
		return m, m.setToast("start flagtop with --code <folder> so it knows which code to change", true)
	case m.chat.busy:
		return m, m.setToast("the assistant is still answering: wait or press esc in the panel", true)
	}
	r := m.staleRows[m.cursor[tabStale]]
	m.chat.suggest = m.removePrompt(r)
	m.chat.suggestFlag = r.Flag
	m.chat.archiveAsk = ""
	m.chat.scroll = 0
	if !m.wide() {
		m.detail = true
	}
	m.chat.focus = true
	m.chat.input.Blur()
	return m, nil
}

// removePrompt is the instruction sent to the assistant.
func (m Model) removePrompt(r core.StaleRow) string {
	root := m.cleanupRoot()
	var b strings.Builder
	fmt.Fprintf(&b, "Remove the feature flag %q from the code in %s. ", r.Flag, root)
	keep := m.keepPath(r)
	switch keep {
	case "on":
		b.WriteString("It is on everywhere, so keep the code that runs when the flag is on and delete the code for off. ")
	case "off":
		b.WriteString("It is off everywhere, so delete the code that only runs when the flag is on and keep the off path. ")
	default:
		b.WriteString("Keep the code path that production uses today. ")
	}
	if m.opt.Scan != nil {
		refs := m.opt.Scan.RefsFor(r.Flag)
		if len(refs) > 0 {
			var at []string
			for i, x := range refs {
				if i == 8 {
					at = append(at, fmt.Sprintf("and %d more", len(refs)-8))
					break
				}
				at = append(at, fmt.Sprintf("%s:%d", x.File, x.Line))
			}
			b.WriteString("It is used at " + strings.Join(at, ", ") + ". ")
		} else {
			b.WriteString("flagtop found no references, so search for it before changing anything. ")
		}
	}
	b.WriteString("Remove the flag check, tidy up anything that becomes unused, and change nothing else. ")
	b.WriteString("Do not change or archive the flag in Flagsmith: flagtop asks about that next. ")
	b.WriteString("End with a one-line summary.")
	return b.String()
}

// keepPath: which branch survives. "on", "off" or "" (look at production).
func (m Model) keepPath(r core.StaleRow) string {
	for _, why := range r.Reasons {
		switch {
		case strings.HasPrefix(why, "fully_rolled_out"):
			return "on"
		case strings.HasPrefix(why, "off_everywhere"):
			return "off"
		}
	}
	if f, ok := m.snap.Flag(r.Flag); ok {
		for _, e := range m.snap.Envs {
			if e.IsProd() {
				return onOff(f.States[e.Key].Enabled)
			}
		}
	}
	return ""
}

// runSuggest sends the prepared instruction.
func (m Model) runSuggest(q string) (Model, tea.Cmd) {
	flag := m.chat.suggestFlag
	m.chat.suggest, m.chat.suggestFlag = "", ""
	mm, cmd := m.ask(q)
	if mm.chat.busy {
		mm.chat.cleanup = flag
	}
	return mm, tea.Batch(cmd, mm.chat.input.Focus())
}

// gitDiff collects the code change and rescans the folder.
func (m Model) gitDiff(flag string) tea.Cmd {
	root := m.cleanupRoot()
	var names []string
	if m.snap != nil {
		for _, f := range m.snap.Flags {
			names = append(names, f.Name)
		}
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "git", "-C", root, "diff", "--no-color", "--no-ext-diff").Output()
		msg := diffMsg{flag: flag, err: err}
		if err == nil {
			s := strings.TrimRight(string(out), "\n")
			if s != "" {
				msg.lines = strings.Split(s, "\n")
			}
		}
		msg.scan, _ = scan.Scan(root, names)
		return msg
	}
}

func (m Model) onDiff(msg diffMsg) (Model, tea.Cmd) {
	if msg.scan != nil {
		m.opt.Scan = msg.scan
		m.cache.snap = nil // stale scores use the code references
		m.rebuild()
	}
	add := func(role, text string) { m.chat.lines = append(m.chat.lines, chatLine{role, text}) }
	switch {
	case msg.err != nil:
		add("info", "couldn't run git diff in "+m.cleanupRoot()+" (is it a git repo?)")
	case len(msg.lines) == 0:
		add("info", "git diff: no code changes")
	default:
		add("info", "── code changes (git diff) ──")
		lines := msg.lines
		if len(lines) > maxDiffLines {
			lines = lines[:maxDiffLines]
		}
		for _, l := range lines {
			if strings.HasPrefix(l, "index ") || strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") {
				continue
			}
			add("diff", ansi.Strip(l))
		}
		if len(msg.lines) > maxDiffLines {
			add("info", fmt.Sprintf("… %d more lines (git diff)", len(msg.lines)-maxDiffLines))
		}
	}
	if m.snap != nil {
		if _, ok := m.snap.Flag(msg.flag); ok {
			m.chat.archiveAsk = msg.flag
			m.chat.focus = true
		}
	}
	m.chat.scroll = 0
	return m, nil
}

// archiveKey answers "Archive X in Flagsmith? y/n".
func (m Model) archiveKey(s string) (Model, tea.Cmd) {
	flag := m.chat.archiveAsk
	switch s {
	case "y", "Y":
		m.chat.archiveAsk = ""
		m.chat.lines = append(m.chat.lines, chatLine{"info", "archiving " + flag + " in Flagsmith…"})
		m.pend = &pending{title: "Archive " + flag, prod: true, archive: flag}
		mm, cmd := m.confirm()
		return mm.(Model), cmd
	case "n", "N", "esc":
		m.chat.archiveAsk = ""
		m.chat.lines = append(m.chat.lines, chatLine{"info", "kept " + flag + " in Flagsmith. Archive it later with x."})
		return m, nil
	}
	return m, nil
}
