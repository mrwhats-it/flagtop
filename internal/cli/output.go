package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/mrwhats-it/flagtop/internal/backend"
)

// Exit codes are part of the agent contract. Keep them stable.
const (
	ExitOK          = 0
	ExitError       = 1
	ExitUsage       = 2
	ExitAuth        = 3
	ExitNotFound    = 4
	ExitNeedConfirm = 5
	ExitNetwork     = 6
	ExitUnsupported = 7
)

// CodedError carries a stable machine code, an exit code and a next step.
type CodedError struct {
	Code string
	Exit int
	Msg  string
	Hint string
	Data any // optional payload, e.g. the plan that needs confirmation
}

func (e *CodedError) Error() string { return e.Msg }

func classify(err error) *CodedError {
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce
	}
	switch {
	case errors.Is(err, backend.ErrAuth):
		return &CodedError{"auth", ExitAuth, err.Error(), "check FLAGSMITH_API_KEY: it must be an organisation API key (Organisation Settings → API Keys)", nil}
	case errors.Is(err, backend.ErrNetwork), errors.Is(err, context.DeadlineExceeded):
		return &CodedError{"network", ExitNetwork, err.Error(), "is Flagsmith running? check FLAGSMITH_API_URL (default http://localhost:8000)", nil}
	case errors.Is(err, backend.ErrNotFound):
		return &CodedError{"not_found", ExitNotFound, err.Error(), "run `flagtop flags --json --fields flag` or `flagtop envs` to list valid names", nil}
	case errors.Is(err, backend.ErrUnsupported):
		return &CodedError{"unsupported", ExitUnsupported, err.Error(), "this Flagsmith version does not offer the feature", nil}
	}
	return &CodedError{"error", ExitError, err.Error(), "", nil}
}

// Report writes an error to stderr (JSON when asked or when stderr is not a
// terminal) and returns the exit code.
func Report(err error, jsonMode bool) int {
	ce := classify(err)
	if jsonMode || !term.IsTerminal(os.Stderr.Fd()) {
		out := map[string]any{"code": ce.Code, "message": ce.Msg}
		if ce.Hint != "" {
			out["hint"] = ce.Hint
		}
		if ce.Data != nil {
			out["data"] = ce.Data
		}
		b, _ := json.Marshal(map[string]any{"error": out})
		fmt.Fprintln(os.Stderr, string(b))
	} else {
		fmt.Fprintln(os.Stderr, "flagtop: "+ce.Msg)
		if ce.Hint != "" {
			fmt.Fprintln(os.Stderr, "  hint: "+ce.Hint)
		}
	}
	return ce.Exit
}

// emitJSON prints v compactly, keeping only the requested fields of
// objects (top level, or each element of a top-level array / "rows").
func emitJSON(w io.Writer, v any, fields []string) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(fields) > 0 {
		var x any
		if err := json.Unmarshal(b, &x); err != nil {
			return err
		}
		x = project(x, fields)
		if b, err = json.Marshal(x); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func project(x any, fields []string) any {
	keep := map[string]bool{}
	for _, f := range fields {
		keep[strings.TrimSpace(f)] = true
	}
	pick := func(o map[string]any) map[string]any {
		r := map[string]any{}
		for k, v := range o {
			if keep[k] {
				r[k] = v
			}
		}
		return r
	}
	switch t := x.(type) {
	case []any:
		for i, e := range t {
			if o, ok := e.(map[string]any); ok {
				t[i] = pick(o)
			}
		}
		return t
	case map[string]any:
		if rows, ok := t["rows"].([]any); ok {
			t["rows"] = project(rows, fields)
			return t
		}
		return pick(t)
	}
	return x
}
