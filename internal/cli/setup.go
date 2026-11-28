package cli

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/mrwhats-it/flagtop/internal/backend"
	"github.com/mrwhats-it/flagtop/internal/core"
)

const cloudURL = "https://api.flagsmith.com"

// hasCredentials reports whether an API key is available from any source.
func (a *app) hasCredentials() bool {
	return a.apiKey != "" || os.Getenv("FLAGSMITH_API_KEY") != "" || loadConfig().APIKey != ""
}

func saveConfig(c Config) error {
	p := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, append(b, '\n'), 0o600) // holds the API key
}

// readEnvFile reads `export KEY=value` lines (the quickstart's .flagtop.env).
func readEnvFile(path string) map[string]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export "))
		k, v, ok := strings.Cut(l, "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		out[k] = strings.Trim(v, `"'`)
	}
	return out
}

func reachable(url string) bool {
	c := &http.Client{Timeout: 3 * time.Second}
	for _, p := range []string{"/health/liveness/", "/api/v1/"} {
		if resp, err := c.Get(strings.TrimRight(url, "/") + p); err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return true
			}
		}
	}
	return false
}

type prompter struct {
	in  *bufio.Reader
	out io.Writer
	tty bool
}

var (
	pTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#7C5CF0")).Padding(0, 1)
	pOK    = lipgloss.NewStyle().Foreground(lipgloss.Color("#4ADE80"))
	pBad   = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171"))
	pDim   = lipgloss.NewStyle().Foreground(lipgloss.Color("#9AA3AE"))
	pKey   = lipgloss.NewStyle().Foreground(lipgloss.Color("#9D85FF")).Bold(true)
)

func (p *prompter) say(s string) { lipgloss.Fprintln(p.out, s) }
func (p *prompter) ask(q, def string) string {
	d := ""
	if def != "" {
		d = pDim.Render(" [" + def + "]")
	}
	lipgloss.Fprint(p.out, pKey.Render("? ")+q+d+": ")
	line, _ := p.in.ReadString('\n')
	if line = strings.TrimSpace(line); line == "" {
		return def
	}
	return line
}

func (p *prompter) secret(q string) string {
	lipgloss.Fprint(p.out, pKey.Render("? ")+q+": ")
	if p.tty {
		b, err := term.ReadPassword(os.Stdin.Fd())
		fmt.Fprintln(p.out)
		if err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	line, _ := p.in.ReadString('\n')
	return strings.TrimSpace(line)
}

// runSetup connects flagtop to a Flagsmith server and saves the result.
func runSetup(a *app) error {
	p := &prompter{in: bufio.NewReader(a.in), out: a.out, tty: a.isTTY()}
	p.say(pTitle.Render("flagtop setup") + " connect to your Flagsmith\n")

	// 1. a quickstart .flagtop.env in this folder: offer it
	if env := readEnvFile(".flagtop.env"); env["FLAGSMITH_API_KEY"] != "" {
		ans := p.ask("Found .flagtop.env here ("+env["FLAGSMITH_API_URL"]+"). Use it?", "Y")
		if strings.HasPrefix(strings.ToLower(ans), "y") {
			return finishSetup(a, p, Config{APIURL: env["FLAGSMITH_API_URL"], APIKey: env["FLAGSMITH_API_KEY"], Project: env["FLAGSMITH_PROJECT"]})
		}
	}

	// 2. server: default to a local self-hosted one if it answers. Look on
	// 8000 and on the port the quickstart saved (FLAGTOP_PORT in ./.env).
	def := cloudURL
	for _, port := range localPorts() {
		u := "http://localhost:" + port
		if reachable(u) {
			def = u
			p.say(pOK.Render("✓") + " found a Flagsmith server on localhost:" + port)
			break
		}
	}
	url := p.ask("Flagsmith URL (self-hosted, or "+cloudURL+" for Cloud)", def)
	if !reachable(url) {
		p.say(pBad.Render("✕") + " can't reach " + url)
		p.say(pDim.Render("  self-hosted: start it with `docker compose up -d` (or ./scripts/quickstart.sh), then run `flagtop init`"))
		return &CodedError{"network", ExitNetwork, "Flagsmith not reachable at " + url, "start Flagsmith, then run `flagtop init`", nil}
	}

	// 3. key
	p.say(pDim.Render("  Create an Organisation API key in Flagsmith: Organisation Settings → API Keys"))
	for tries := 0; tries < 3; tries++ {
		key := p.secret("API key")
		if key == "" {
			continue
		}
		err := finishSetup(a, p, Config{APIURL: url, APIKey: key})
		if err == nil || !errors.Is(err, backend.ErrAuth) {
			return err
		}
		p.say(pBad.Render("✕") + " that key was rejected, try again")
	}
	return &CodedError{"auth", ExitAuth, "no valid API key", "run `flagtop init` to try again", nil}
}

// finishSetup checks the credentials, picks a project and saves the config.
func finishSetup(a *app, p *prompter, cfg Config) error {
	fs := backend.NewFlagsmith(cfg.APIURL, cfg.APIKey, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	projects, err := fs.Projects(ctx)
	if err != nil {
		return err
	}
	p.say(pOK.Render("✓") + fmt.Sprintf(" key works · %d project(s)", len(projects)))
	if len(projects) == 0 {
		return &CodedError{"not_found", ExitNotFound, "this key sees no projects", "create a project in Flagsmith first", nil}
	}
	pick := -1
	for i, pr := range projects {
		if cfg.Project != "" && (strings.EqualFold(pr.Name, cfg.Project) || strconv.Itoa(pr.ID) == cfg.Project) {
			pick = i
		}
	}
	if pick < 0 && len(projects) == 1 {
		pick = 0
	}
	if pick < 0 {
		for i, pr := range projects {
			p.say(fmt.Sprintf("  %s %s", pKey.Render(strconv.Itoa(i+1)+")"), pr.Name))
		}
		n, _ := strconv.Atoi(p.ask("Which project?", "1"))
		pick = clampInt(n-1, 0, len(projects)-1)
	}
	cfg.Project = projects[pick].Name
	if err := saveConfig(cfg); err != nil {
		return err
	}
	p.say(pOK.Render("✓") + " using " + pKey.Render(cfg.Project) + pDim.Render(" · saved to "+ConfigPath()))
	p.say(pDim.Render("  switch projects any time with P in the dashboard · rerun this with `flagtop init`\n"))
	a.apiURL, a.apiKey, a.project, a.be = cfg.APIURL, cfg.APIKey, cfg.Project, nil
	return nil
}

// localPorts lists where a local Flagsmith may be: FLAGTOP_PORT, the
// quickstart's ./.env, then the default 8000.
func localPorts() []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if _, err := strconv.Atoi(p); err != nil {
			return
		}
		for _, x := range out {
			if x == p {
				return
			}
		}
		out = append(out, p)
	}
	add(os.Getenv("FLAGTOP_PORT"))
	add(readEnvFile(".env")["FLAGTOP_PORT"])
	add("8000")
	return out
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(v, hi))
}

func cmdInit(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Connect flagtop to Flagsmith: URL, API key, project (saved to the config file)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !a.isTTY() {
				return &CodedError{"usage", ExitUsage, "flagtop init is interactive",
					"in scripts set FLAGSMITH_API_URL, FLAGSMITH_API_KEY and FLAGSMITH_PROJECT instead", nil}
			}
			return runSetup(a)
		},
	}
}

// ---------- snapshot cache: instant start ----------

func cachePath(url, project string) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	h := sha1.Sum([]byte(strings.TrimRight(url, "/") + "\x00" + project))
	return filepath.Join(dir, "flagtop", "snapshot-"+hex.EncodeToString(h[:8])+".json")
}

func readCache(path string) *core.Snapshot {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var s core.Snapshot
	if json.Unmarshal(b, &s) != nil || len(s.Envs) == 0 {
		return nil
	}
	return &s
}

func writeCache(path string, s *core.Snapshot) {
	if path == "" || s == nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if b, err := json.Marshal(s); err == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
}
