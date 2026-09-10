package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gitlawb/openclaude4/internal/claudecli"
)

func registerClaudeWorkerIfAvailable(r *Registry) {
	if !claudecli.Available() {
		return
	}
	r.Register(ClaudeWorker{})
}

// ClaudeWorker delegates a whole sub-task to the Claude Code CLI, which runs its
// own tool loop and returns a finished result.
//
// Registered only when `claude` is on PATH. It is dangerous: the worker edits
// files and runs commands in the workspace under its own permission settings,
// not OpenClaude's, so it goes through the confirmation path like Bash.
type ClaudeWorker struct{}

func (ClaudeWorker) Name() string { return "ClaudeWorker" }

// IsDangerous is true because the delegated agent writes files and runs
// commands. OpenClaude's own gates do not apply inside it.
func (ClaudeWorker) IsDangerous() bool { return true }

func (ClaudeWorker) Description() string {
	return "Delegate a complete sub-task to the Claude Code CLI, which does its own planning, " +
		"file edits and command runs in this workspace and returns a summary of what it did. " +
		"Use it for work that would otherwise take many rounds here — it keeps its own context, " +
		"so a long task does not consume this conversation. " +
		"Pass session_id from a previous result to continue that same line of work; " +
		"that is how a long task is carried across many increments. " +
		"Prefer the ordinary tools for anything small: this starts a second agent and costs real money."
}

func (ClaudeWorker) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prompt": map[string]any{
				"type":        "string",
				"description": "The sub-task to carry out. Be specific about the goal and what 'done' means.",
			},
			"session_id": map[string]any{
				"type":        "string",
				"description": "Session id from a previous ClaudeWorker result, to continue that work with its context intact.",
			},
			"model": map[string]any{
				"type":        "string",
				"description": "Optional model id for the worker; defaults to the CLI's own default.",
			},
			"allowed_tools": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional allow-list of the worker's tools (e.g. Read, Edit, Bash). Omit for its defaults.",
			},
			"read_only": map[string]any{
				"type":        "boolean",
				"description": "When true, run the worker without its command- and code-running tools (investigation only).",
			},
			"timeout_seconds": map[string]any{
				"type":        "number",
				"description": "Maximum seconds for this increment (default 1800, max 7200).",
			},
		},
		"required": []string{"prompt"},
	}
}

const (
	claudeWorkerDefaultTimeout = 30 * time.Minute
	claudeWorkerMaxTimeout     = 2 * time.Hour
)

func (ClaudeWorker) Execute(ctx context.Context, args map[string]any) (string, error) {
	prompt, _ := args["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("prompt is required")
	}
	// The worker runs with the workspace as its root, resolved through the same
	// guard as every other tool.
	workDir, err := resolveUnderWorkdir(ctx, ".")
	if err != nil {
		return "", err
	}

	timeout := claudeWorkerDefaultTimeout
	if v, ok := args["timeout_seconds"].(float64); ok && v > 0 {
		timeout = time.Duration(v) * time.Second
	}
	if timeout > claudeWorkerMaxTimeout {
		timeout = claudeWorkerMaxTimeout
	}

	opts := claudecli.Options{
		Prompt:    prompt,
		WorkDir:   workDir,
		Timeout:   timeout,
		Resume:    strings.TrimSpace(argAsString(args, "session_id")),
		Model:     strings.TrimSpace(argAsString(args, "model")),
		ExtraArgs: []string{"--add-dir", workDir},
	}
	if ro, ok := args["read_only"].(bool); ok && ro {
		opts.Restricted = true
	}
	for _, t := range argAsStringSlice(args["allowed_tools"]) {
		opts.AllowedTools = append(opts.AllowedTools, t)
	}

	res, err := claudecli.Run(ctx, opts)
	if err != nil {
		return "", err
	}
	return formatWorkerResult(res), nil
}

// formatWorkerResult puts the session id in front of the model, since continuing
// the same worker session is the whole point of a multi-increment task.
func formatWorkerResult(res *claudecli.Result) string {
	var b strings.Builder
	if res.SessionID != "" {
		b.WriteString("session_id: " + res.SessionID + "\n")
		b.WriteString("(pass this back as session_id to continue this work)\n")
	}
	if res.NumTurns > 0 {
		fmt.Fprintf(&b, "turns: %d  ", res.NumTurns)
	}
	if res.Duration > 0 {
		fmt.Fprintf(&b, "duration: %s  ", res.Duration.Round(time.Second))
	}
	if res.CostUSD > 0 {
		fmt.Fprintf(&b, "cost: $%.4f", res.CostUSD)
	}
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	if res.IsError {
		b.WriteString("The worker reported an error:\n\n")
	}
	b.WriteString(strings.TrimSpace(res.Text))
	return b.String()
}

func argAsString(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

func argAsStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
