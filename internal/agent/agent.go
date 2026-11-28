// Package agent pipes a question to a coding assistant that is already
// installed on the machine (Claude Code or Codex) and streams its answer
// back. flagtop adds nothing to the answer: it only relays it.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Event is one piece of an answer.
type Event struct {
	Kind    string // "text" (append to the answer), "tool" (a command it ran), "done", "error"
	Text    string
	Session string  // set on "done": pass back to Ask to continue the conversation
	Cost    float64 // USD, when the assistant reports it
	Elapsed time.Duration
}

// Runner asks one question and streams events until it closes the channel.
type Runner interface {
	Name() string
	Ask(ctx context.Context, question, context, session string) <-chan Event
}

// ModelSetter is implemented by runners that can switch model (/model).
type ModelSetter interface {
	SetModel(name string)
	Model() string
}

// Detect picks the assistant: FLAGTOP_AGENT=claude|codex|off, otherwise the
// first of claude, codex found on PATH. Returns nil when none is available.
func Detect(pref string) Runner {
	r := detect(pref)
	if os.Getenv("FLAGTOP_ASK_READONLY") == "1" {
		switch x := r.(type) {
		case *Claude:
			x.ReadOnly = true
		case *Codex:
			x.ReadOnly = true
		}
	}
	return r
}

// Access describes what the assistant may do, for the panel title.
func Access(r Runner) string {
	switch x := r.(type) {
	case *Claude:
		if x.ReadOnly {
			return "read-only"
		}
	case *Codex:
		if x.ReadOnly {
			return "read-only"
		}
	}
	return "full access"
}

func detect(pref string) Runner {
	if pref == "" {
		pref = os.Getenv("FLAGTOP_AGENT")
	}
	switch pref {
	case "off", "none":
		return nil
	case "claude":
		if p, err := exec.LookPath("claude"); err == nil {
			return &Claude{Bin: p}
		}
		return nil
	case "codex":
		if p, err := exec.LookPath("codex"); err == nil {
			return &Codex{Bin: p}
		}
		return nil
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return &Claude{Bin: p}
	}
	if p, err := exec.LookPath("codex"); err == nil {
		return &Codex{Bin: p}
	}
	return nil
}

// Claude runs `claude -p` with streaming JSON output and full access, like
// running Claude Code yourself. ReadOnly limits it to flagtop commands.
type Claude struct {
	Bin      string
	ReadOnly bool
	model    string
}

// SetModel implements ModelSetter ("" = Claude Code's default).
func (c *Claude) SetModel(name string) { c.model = name }

// Model implements ModelSetter.
func (c *Claude) Model() string { return c.model }

// Name implements Runner.
func (c *Claude) Name() string { return "claude" }

// Ask implements Runner.
func (c *Claude) Ask(ctx context.Context, q, ctxt, session string) <-chan Event {
	args := []string{"-p", q, "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
	if c.ReadOnly {
		args = append(args, "--allowedTools", "Bash(flagtop:*)")
	} else {
		args = append(args, "--permission-mode", "bypassPermissions")
	}
	if ctxt != "" {
		args = append(args, "--append-system-prompt", ctxt)
	}
	if session != "" {
		args = append(args, "--resume", session)
	}
	if c.model != "" {
		args = append(args, "--model", c.model)
	}
	return run(ctx, c.Bin, args, parseClaude)
}

// Codex runs `codex exec --json` (NOT TESTED: Codex was not available on
// the build machine; event names follow the Codex non-interactive docs).
// Full access by default; ReadOnly uses Codex's read-only sandbox.
type Codex struct {
	Bin      string
	ReadOnly bool
	model    string
}

// SetModel implements ModelSetter ("" = Codex's default).
func (c *Codex) SetModel(name string) { c.model = name }

// Model implements ModelSetter.
func (c *Codex) Model() string { return c.model }

// Name implements Runner.
func (c *Codex) Name() string { return "codex" }

// Ask implements Runner.
func (c *Codex) Ask(ctx context.Context, q, ctxt, session string) <-chan Event {
	args := codexArgs(q, ctxt, session, c.ReadOnly)
	if c.model != "" {
		args = append(args[:len(args)-1], "-m", c.model, args[len(args)-1])
	}
	return run(ctx, c.Bin, args, parseCodex)
}

func codexArgs(q, ctxt, session string, readOnly bool) []string {
	prompt := q
	if ctxt != "" {
		prompt = ctxt + "\n\nQuestion: " + q
	}
	args := []string{"exec"}
	if session != "" {
		args = append(args, "resume", session) // follow-up in the same thread
	}
	args = append(args, "--json", "--skip-git-repo-check")
	if readOnly {
		args = append(args, "--sandbox", "read-only")
	} else {
		args = append(args, "--sandbox", "danger-full-access")
	}
	return append(args, prompt)
}

type parser func(line []byte, st *state) []Event

type state struct {
	session  string
	cost     float64
	gotDelta bool
	final    string
	isErr    bool
	seen     map[string]bool
}

func run(ctx context.Context, bin string, args []string, parse parser) <-chan Event {
	out := make(chan Event, 64)
	go func() {
		defer close(out)
		start := time.Now()
		cmd := exec.CommandContext(ctx, bin, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			out <- Event{Kind: "error", Text: err.Error()}
			return
		}
		if err := cmd.Start(); err != nil {
			msg := err.Error()
			if ctx.Err() != nil {
				msg = "stopped"
			}
			out <- Event{Kind: "error", Text: msg}
			return
		}
		st := &state{}
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 256*1024), 16<<20)
		for sc.Scan() {
			for _, e := range parse(sc.Bytes(), st) {
				select {
				case out <- e:
				case <-ctx.Done():
				}
			}
		}
		werr := cmd.Wait()
		switch {
		case ctx.Err() != nil:
			out <- Event{Kind: "error", Text: "stopped"}
		case st.isErr:
			out <- Event{Kind: "error", Text: firstLine(st.final)}
		case werr != nil && !st.gotDelta && st.final == "":
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = werr.Error()
			}
			out <- Event{Kind: "error", Text: firstLine(msg)}
		default:
			if !st.gotDelta && st.final != "" {
				out <- Event{Kind: "text", Text: st.final}
			}
			out <- Event{Kind: "done", Session: st.session, Cost: st.cost, Elapsed: time.Since(start)}
		}
	}()
	return out
}

// parseClaude reads Claude Code's stream-json events.
func parseClaude(line []byte, st *state) []Event {
	var ev struct {
		Type      string  `json:"type"`
		SessionID string  `json:"session_id"`
		IsError   bool    `json:"is_error"`
		Result    string  `json:"result"`
		Cost      float64 `json:"total_cost_usd"`
		Event     struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Message struct {
			Content []struct {
				Type  string          `json:"type"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return nil
	}
	if ev.SessionID != "" {
		st.session = ev.SessionID
	}
	switch ev.Type {
	case "stream_event":
		if ev.Event.Type == "content_block_delta" && ev.Event.Delta.Type == "text_delta" && ev.Event.Delta.Text != "" {
			st.gotDelta = true
			return []Event{{Kind: "text", Text: ev.Event.Delta.Text}}
		}
	case "assistant":
		var evs []Event
		for _, c := range ev.Message.Content {
			if c.Type != "tool_use" {
				continue
			}
			var in struct {
				Command string `json:"command"`
				Skill   string `json:"skill"`
			}
			_ = json.Unmarshal(c.Input, &in)
			switch {
			case in.Command != "":
				evs = append(evs, Event{Kind: "tool", Text: in.Command})
			case in.Skill != "":
				evs = append(evs, Event{Kind: "tool", Text: "skill: " + in.Skill})
			default:
				evs = append(evs, Event{Kind: "tool", Text: c.Name})
			}
		}
		if len(evs) > 0 && st.gotDelta {
			// text before a tool call is a separate paragraph
			evs = append([]Event{{Kind: "text", Text: "\n"}}, evs...)
		}
		return evs
	case "result":
		st.cost = ev.Cost
		st.final = ev.Result
		st.isErr = ev.IsError
	}
	return nil
}

// parseCodex reads `codex exec --json` events: thread.started carries the
// thread id, item.* events carry agent messages and command runs.
func parseCodex(line []byte, st *state) []Event {
	var ev struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
		Message  string `json:"message"`
		Item     struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Text    string `json:"text"`
			Command string `json:"command"`
		} `json:"item"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return nil
	}
	if ev.ThreadID != "" {
		st.session = ev.ThreadID
	}
	if st.seen == nil {
		st.seen = map[string]bool{}
	}
	switch ev.Type {
	case "item.started", "item.completed":
		switch ev.Item.Type {
		case "command_execution":
			if ev.Item.Command != "" && !st.seen[ev.Item.ID+ev.Item.Command] {
				st.seen[ev.Item.ID+ev.Item.Command] = true
				return []Event{{Kind: "tool", Text: ev.Item.Command}}
			}
		case "agent_message":
			if ev.Type == "item.completed" && ev.Item.Text != "" {
				st.gotDelta = true
				return []Event{{Kind: "text", Text: ev.Item.Text + "\n"}}
			}
		}
	case "turn.failed", "error":
		st.isErr = true
		st.final = firstNonEmpty(ev.Error.Message, ev.Message, "codex failed")
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// ErrNone is returned when no assistant is installed.
var ErrNone = errors.New("no Claude Code or Codex found on PATH")

// Describe returns a short label like "claude" for the panel title.
func Describe(r Runner) string {
	if r == nil {
		return ""
	}
	return fmt.Sprint(r.Name())
}
