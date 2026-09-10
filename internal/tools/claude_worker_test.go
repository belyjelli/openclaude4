package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gitlawb/openclaude4/internal/claudecli"
	"github.com/gitlawb/openclaude4/internal/skills"
)

func fakeClaudeBin(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(claudecli.BinEnv, bin)
}

// The worker starts a second agent that edits files and runs commands under its
// own settings, so it must never bypass confirmation.
func TestClaudeWorker_IsDangerous(t *testing.T) {
	if !ClaudeWorker.IsDangerous(ClaudeWorker{}) {
		t.Fatal("ClaudeWorker must be gated like Bash")
	}
}

func TestClaudeWorker_RegisteredOnlyWhenAvailable(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		t.Setenv(claudecli.BinEnv, filepath.Join(t.TempDir(), "nope"))
		// Binary() reports the override as present, so this only checks that a
		// registry built without any claude on PATH omits the tool.
		if _, ok := NewDefaultRegistry(skills.EmptyCatalog()).Get("ClaudeWorker"); ok != claudecli.Available() {
			t.Fatalf("registration disagrees with availability")
		}
	})
	t.Run("present", func(t *testing.T) {
		fakeClaudeBin(t, "echo '{\"result\":\"ok\"}'\n")
		if _, ok := NewDefaultRegistry(skills.EmptyCatalog()).Get("ClaudeWorker"); !ok {
			t.Fatal("ClaudeWorker should be registered when claude is available")
		}
	})
}

func TestClaudeWorker_RequiresPrompt(t *testing.T) {
	fakeClaudeBin(t, "echo '{\"result\":\"ok\"}'\n")
	if _, err := (ClaudeWorker{}).Execute(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected an error for a missing prompt")
	}
}

// The worker inherits the workspace root, resolved through the same guard as
// every other tool.
func TestClaudeWorker_RunsInWorkspace(t *testing.T) {
	ws := t.TempDir()
	if real, err := filepath.EvalSymlinks(ws); err == nil {
		ws = real
	}
	out := filepath.Join(ws, "cwd.txt")
	fakeClaudeBin(t, "pwd > "+out+"\necho '{\"result\":\"done\",\"session_id\":\"s-1\"}'\n")

	got, err := (ClaudeWorker{}).Execute(WithWorkDir(context.Background(), ws), map[string]any{
		"prompt": "do the thing",
	})
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cwd)) != ws {
		t.Fatalf("worker ran in %q, want the workspace %q", strings.TrimSpace(string(cwd)), ws)
	}
	// The session id has to reach the model, or a multi-increment task cannot
	// continue where it left off.
	if !strings.Contains(got, "s-1") {
		t.Fatalf("result did not surface the session id: %q", got)
	}
	if !strings.Contains(got, "done") {
		t.Fatalf("result did not carry the worker's answer: %q", got)
	}
}

func TestClaudeWorker_ForwardsOptions(t *testing.T) {
	ws := t.TempDir()
	argv := filepath.Join(ws, "argv")
	fakeClaudeBin(t, "for a in \"$@\"; do printf '%s\\n' \"$a\" >> "+argv+"; done\necho '{\"result\":\"ok\"}'\n")

	if _, err := (ClaudeWorker{}).Execute(WithWorkDir(context.Background(), ws), map[string]any{
		"prompt":        "p",
		"session_id":    "prev-session",
		"model":         "a-model",
		"read_only":     true,
		"allowed_tools": []any{"Read", "Grep"},
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", " ")
	for _, want := range []string{"--resume prev-session", "--model a-model", "--restricted", "--allowedTools Read Grep"} {
		if !strings.Contains(got, want) {
			t.Errorf("argv %q missing %q", got, want)
		}
	}
}

func TestClaudeWorker_ReportsWorkerError(t *testing.T) {
	ws := t.TempDir()
	fakeClaudeBin(t, "echo '{\"result\":\"hit the turn limit\",\"subtype\":\"error_max_turns\"}'\n")
	got, err := (ClaudeWorker{}).Execute(WithWorkDir(context.Background(), ws), map[string]any{"prompt": "p"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "reported an error") {
		t.Fatalf("a worker-side error should be visible to the model: %q", got)
	}
}
