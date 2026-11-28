package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/mrwhats-it/flagtop/skills"
)

// Where each assistant looks for skills (Agent Skills format, SKILL.md):
//
//	Claude Code: ~/.claude/skills/<name>/   repo: ./.claude/skills/<name>/
//	Codex:       ~/.agents/skills/<name>/   repo: ./.agents/skills/<name>/
var skillDirs = map[string]string{"claude": ".claude", "codex": ".agents"}

var agentOrder = []string{"claude", "codex"}

func skillPath(agent string, project bool) (string, error) {
	base, err := os.UserHomeDir()
	if project {
		base, err = os.Getwd()
	}
	if err != nil {
		return "", err
	}
	return filepath.Join(base, skillDirs[agent], "skills", "flagtop", "SKILL.md"), nil
}

func agentsFor(flag string) ([]string, error) {
	switch flag {
	case "", "all":
		return agentOrder, nil
	case "claude", "codex":
		return []string{flag}, nil
	}
	return nil, &CodedError{"usage", ExitUsage, fmt.Sprintf("unknown --agent %q", flag), "use claude, codex or all", nil}
}

type skillResult struct {
	Agent  string `json:"agent"`
	Status string `json:"status"`
	Path   string `json:"path"`
}

func cmdSkill(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "skill",
		Short: "Install the Agent Skill that teaches Claude Code and Codex to use flagtop",
		Long: `The flagtop Agent Skill is a short instruction file. Once installed, Claude Code
and Codex load it automatically when you ask about feature flags, and use
flagtop's commands with the dry-run-then-confirm safety flow.

  flagtop skill install                 Claude Code + Codex (Codex not tested), for every project
  flagtop skill install --agent codex   only one assistant (claude | codex | all)
  flagtop skill install --project       only this repo, so teammates get it too
  flagtop skill status                  installed and up to date?
  flagtop skill print                   print it (for AGENTS.md or other tools)`,
	}
	var agent string
	var project, force bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Install the skill for Claude Code and/or Codex",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			agents, err := agentsFor(agent)
			if err != nil {
				return err
			}
			// check everything first so a conflict changes nothing
			var res []skillResult
			for _, ag := range agents {
				p, err := skillPath(ag, project)
				if err != nil {
					return err
				}
				st := "installed"
				if old, err := os.ReadFile(p); err == nil {
					switch {
					case bytes.Equal(old, skills.FlagtopSkill):
						st = "already up to date"
					case !force:
						return &CodedError{"exists", ExitError, "a different flagtop skill already exists at " + p,
							"re-run with --force to replace it (edits in that file will be lost)", nil}
					default:
						st = "updated"
					}
				}
				res = append(res, skillResult{ag, st, p})
			}
			for _, r := range res {
				if r.Status == "already up to date" {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(r.Path, skills.FlagtopSkill, 0o644); err != nil {
					return err
				}
			}
			if a.jsonOut {
				return a.emit(res)
			}
			for _, r := range res {
				fmt.Fprintf(a.out, "%-7s %s: %s\n", r.Agent, r.Status, r.Path)
			}
			fmt.Fprintln(a.out, "New sessions will pick it up. Try asking: \"which feature flags can we clean up?\"")
			return nil
		},
	}
	install.Flags().StringVar(&agent, "agent", "all", "which assistant: claude, codex or all")
	install.Flags().BoolVar(&project, "project", false, "install into this repo instead of your home folder")
	install.Flags().BoolVar(&force, "force", false, "replace an existing, different copy")

	var sAgent string
	var sProject bool
	status := &cobra.Command{
		Use:   "status",
		Short: "Show whether the skill is installed and current",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			agents, err := agentsFor(sAgent)
			if err != nil {
				return err
			}
			var res []skillResult
			for _, ag := range agents {
				p, err := skillPath(ag, sProject)
				if err != nil {
					return err
				}
				st := "not installed"
				if old, err := os.ReadFile(p); err == nil {
					st = "outdated (run: flagtop skill install --force)"
					if bytes.Equal(old, skills.FlagtopSkill) {
						st = "installed, up to date"
					}
				}
				res = append(res, skillResult{ag, st, p})
			}
			if a.jsonOut {
				return a.emit(res)
			}
			for _, r := range res {
				fmt.Fprintf(a.out, "%-7s %s: %s\n", r.Agent, r.Status, r.Path)
			}
			return nil
		},
	}
	status.Flags().StringVar(&sAgent, "agent", "all", "which assistant: claude, codex or all")
	status.Flags().BoolVar(&sProject, "project", false, "check this repo instead of your home folder")

	print := &cobra.Command{
		Use:   "print",
		Short: "Print the skill (for AGENTS.md, Cursor rules or other assistants)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := a.out.Write(skills.FlagtopSkill)
			return err
		},
	}
	c.AddCommand(install, status, print)
	return c
}
