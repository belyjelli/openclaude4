// Package claudecli drives the Claude Code CLI (`claude`) as a worker process.
//
// `claude` is an agent, not a model endpoint: in --print mode it runs its own
// tool loop and returns a finished result rather than tool calls for someone
// else to execute. So it is wired in as a worker that a whole sub-task is
// delegated to, not as a chat provider.
//
// That shape is what makes very long runs practical. `claude` compacts its own
// context and --resume keeps one session alive across hours, so the caller
// drives increments and tracks the goal without ever holding a giant transcript.
package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/gitlawb/openclaude4/internal/procgroup"
)

// BinEnv overrides which executable is used, for tests and non-standard installs.
const BinEnv = "OPENCLAUDE_CLAUDE_BIN"

// DefaultTimeout bounds one worker increment.
const DefaultTimeout = 30 * time.Minute

// Binary returns the claude executable to run and whether it was found.
func Binary() (string, bool) {
	if p := strings.TrimSpace(os.Getenv(BinEnv)); p != "" {
		return p, true
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", false
	}
	return p, true
}

// Available reports whether the CLI can be run.
func Available() bool {
	_, ok := Binary()
	return ok
}

// Options configures one `claude --print` invocation.
type Options struct {
	// Prompt is the instruction for this increment. Required.
	Prompt string
	// Resume continues an existing claude session by id. Empty starts a new one.
	Resume string
	// Model overrides the CLI's default model.
	Model string
	// AppendSystemPrompt is added to claude's own system prompt.
	AppendSystemPrompt string
	// AllowedTools restricts which of claude's tools may run (--allowedTools).
	AllowedTools []string
	// DisallowedTools blocks specific tools (--disallowedTools).
	DisallowedTools []string
	// PermissionMode maps to --permission-mode. Empty leaves the CLI default.
	PermissionMode string
	// Restricted removes claude's command- and code-running tools.
	Restricted bool
	// WorkDir is the working directory for the child process. Required: the
	// worker inherits it as its own workspace.
	WorkDir string
	// Timeout bounds this increment; DefaultTimeout when zero.
	Timeout time.Duration
	// ExtraArgs are appended verbatim, for flags this struct does not model.
	ExtraArgs []string
}

// Result is one completed increment.
type Result struct {
	// Text is claude's final answer.
	Text string
	// SessionID identifies the claude session; pass it back as Options.Resume to
	// continue this line of work.
	SessionID string
	// IsError reports that claude itself signalled failure (distinct from the
	// process failing to run).
	IsError  bool
	NumTurns int
	CostUSD  float64
	Duration time.Duration
	// Raw is the decoded JSON, so callers can read fields this struct omits and
	// so an envelope change does not silently drop information.
	Raw map[string]any
}

// ErrNotInstalled is returned when the CLI is not on PATH.
var ErrNotInstalled = errors.New("claudecli: `claude` not found on PATH (set " + BinEnv + " to override)")

// Args builds the argv for opts, excluding the executable itself. Exported so
// callers and tests can see exactly what would run.
func Args(opts Options) []string {
	args := []string{"--print", "--output-format", "json"}
	if r := strings.TrimSpace(opts.Resume); r != "" {
		args = append(args, "--resume", r)
	}
	if m := strings.TrimSpace(opts.Model); m != "" {
		args = append(args, "--model", m)
	}
	if s := strings.TrimSpace(opts.AppendSystemPrompt); s != "" {
		args = append(args, "--append-system-prompt", s)
	}
	if len(opts.AllowedTools) > 0 {
		args = append(args, "--allowedTools")
		args = append(args, opts.AllowedTools...)
	}
	if len(opts.DisallowedTools) > 0 {
		args = append(args, "--disallowedTools")
		args = append(args, opts.DisallowedTools...)
	}
	if p := strings.TrimSpace(opts.PermissionMode); p != "" {
		args = append(args, "--permission-mode", p)
	}
	if opts.Restricted {
		args = append(args, "--restricted")
	}
	args = append(args, opts.ExtraArgs...)
	// The prompt goes last and after "--" so a prompt starting with a dash is
	// never read as a flag.
	args = append(args, "--", opts.Prompt)
	return args
}

// Run executes one increment and waits for it to finish.
func Run(ctx context.Context, opts Options) (*Result, error) {
	bin, ok := Binary()
	if !ok {
		return nil, ErrNotInstalled
	}
	if strings.TrimSpace(opts.Prompt) == "" {
		return nil, errors.New("claudecli: prompt is required")
	}
	if strings.TrimSpace(opts.WorkDir) == "" {
		return nil, errors.New("claudecli: workdir is required")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, Args(opts)...)
	cmd.Dir = opts.WorkDir
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// claude spawns its own tool subprocesses; without this a timeout would kill
	// claude but leave those running, holding the pipe open (see internal/procgroup).
	procgroup.Configure(cmd, procgroup.DefaultWaitDelay)

	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start)

	if runErr != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("claudecli: increment timed out after %s", timeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("claudecli: %w: %s", runErr, truncate(msg, 2000))
	}

	res, err := parseResult(stdout.String())
	if err != nil {
		return nil, err
	}
	if res.Duration == 0 {
		res.Duration = elapsed
	}
	return res, nil
}

// parseResult decodes the --output-format=json envelope. Field names are read
// defensively: anything unrecognised stays available in Raw, and a payload with
// no "result" key falls back to the whole document rather than returning empty.
func parseResult(stdout string) (*Result, error) {
	out := strings.TrimSpace(stdout)
	if out == "" {
		return nil, errors.New("claudecli: no output from claude --print")
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		// Not JSON: treat the output as the answer so a format change degrades
		// to plain text instead of failing outright.
		return &Result{Text: out}, nil
	}

	res := &Result{Raw: raw}
	res.Text = firstString(raw, "result", "text", "content", "response")
	if res.Text == "" {
		res.Text = out
	}
	res.SessionID = firstString(raw, "session_id", "sessionId")
	if v, ok := raw["is_error"].(bool); ok {
		res.IsError = v
	}
	if v, ok := raw["subtype"].(string); ok && strings.Contains(strings.ToLower(v), "error") {
		res.IsError = true
	}
	res.NumTurns = int(firstFloat(raw, "num_turns", "numTurns"))
	res.CostUSD = firstFloat(raw, "total_cost_usd", "cost_usd", "totalCostUsd")
	if ms := firstFloat(raw, "duration_ms", "durationMs"); ms > 0 {
		res.Duration = time.Duration(ms) * time.Millisecond
	}
	return res, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k].(float64); ok {
			return v
		}
	}
	return 0
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "… (truncated)"
}
