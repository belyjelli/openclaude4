package claudecli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeClaude installs a stand-in for the CLI that records its argv and prints
// body on stdout. Tests never invoke the real `claude`: that would cost money,
// need credentials, and make the suite depend on a machine having it installed.
func fakeClaude(t *testing.T, body string) (argvFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script")
	}
	dir := t.TempDir()
	argvFile = filepath.Join(dir, "argv")
	script := "#!/bin/sh\n" +
		": > " + argvFile + "\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\" >> " + argvFile + "; done\n" +
		"cat <<'CLAUDE_EOF'\n" + body + "\nCLAUDE_EOF\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinEnv, bin)
	return argvFile
}

func readArgv(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestArgs(t *testing.T) {
	t.Run("defaults to print plus json", func(t *testing.T) {
		got := Args(Options{Prompt: "do it"})
		want := []string{"--print", "--output-format", "json", "--", "do it"}
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("prompt is last and after a separator", func(t *testing.T) {
		// Without "--", a prompt beginning with a dash would be parsed as a flag.
		got := Args(Options{Prompt: "--version"})
		if got[len(got)-2] != "--" || got[len(got)-1] != "--version" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("carries every option", func(t *testing.T) {
		got := strings.Join(Args(Options{
			Prompt:             "p",
			Resume:             "sess-1",
			Model:              "some-model",
			AppendSystemPrompt: "extra",
			AllowedTools:       []string{"Read", "Edit"},
			DisallowedTools:    []string{"Bash"},
			PermissionMode:     "acceptEdits",
			Restricted:         true,
			ExtraArgs:          []string{"--add-dir", "/w"},
		}), " ")
		for _, want := range []string{
			"--resume sess-1", "--model some-model", "--append-system-prompt extra",
			"--allowedTools Read Edit", "--disallowedTools Bash",
			"--permission-mode acceptEdits", "--restricted", "--add-dir /w",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("argv %q missing %q", got, want)
			}
		}
	})

	t.Run("omits flags that were not set", func(t *testing.T) {
		got := strings.Join(Args(Options{Prompt: "p"}), " ")
		for _, absent := range []string{"--resume", "--model", "--restricted", "--permission-mode"} {
			if strings.Contains(got, absent) {
				t.Errorf("argv %q should not contain %q", got, absent)
			}
		}
	})
}

func TestRun_ParsesResult(t *testing.T) {
	argv := fakeClaude(t, `{"type":"result","subtype":"success","is_error":false,
		"result":"Refactored the parser and added tests.",
		"session_id":"abc-123","num_turns":7,"duration_ms":4200,"total_cost_usd":0.0431}`)

	res, err := Run(context.Background(), Options{Prompt: "refactor", WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Refactored the parser and added tests." {
		t.Errorf("Text = %q", res.Text)
	}
	if res.SessionID != "abc-123" {
		t.Errorf("SessionID = %q", res.SessionID)
	}
	if res.NumTurns != 7 {
		t.Errorf("NumTurns = %d", res.NumTurns)
	}
	if res.CostUSD != 0.0431 {
		t.Errorf("CostUSD = %v", res.CostUSD)
	}
	if res.Duration != 4200*time.Millisecond {
		t.Errorf("Duration = %v", res.Duration)
	}
	if res.IsError {
		t.Error("IsError should be false")
	}
	if got := readArgv(t, argv); len(got) == 0 || got[0] != "--print" {
		t.Errorf("argv = %v", got)
	}
}

func TestRun_PassesResumeThrough(t *testing.T) {
	argv := fakeClaude(t, `{"result":"ok","session_id":"sess-9"}`)
	if _, err := Run(context.Background(), Options{
		Prompt: "continue", Resume: "sess-9", WorkDir: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(readArgv(t, argv), " ")
	if !strings.Contains(got, "--resume sess-9") {
		t.Fatalf("argv %q did not carry the session", got)
	}
}

func TestRun_RunsInTheGivenWorkspace(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	out := filepath.Join(dir, "cwd.txt")
	// A fake that records where it was started.
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\npwd > "+out+"\necho '{\"result\":\"ok\"}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinEnv, bin)

	if _, err := Run(context.Background(), Options{Prompt: "p", WorkDir: dir}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != dir {
		t.Fatalf("worker ran in %q, want %q", strings.TrimSpace(string(got)), dir)
	}
}

func TestRun_Validation(t *testing.T) {
	fakeClaude(t, `{"result":"ok"}`)
	if _, err := Run(context.Background(), Options{WorkDir: t.TempDir()}); err == nil {
		t.Error("empty prompt should be rejected")
	}
	if _, err := Run(context.Background(), Options{Prompt: "p"}); err == nil {
		t.Error("missing workdir should be rejected")
	}
}

func TestRun_NotInstalled(t *testing.T) {
	// A path that does not exist stands in for "no claude anywhere".
	t.Setenv(BinEnv, filepath.Join(t.TempDir(), "definitely-not-here"))
	_, err := Run(context.Background(), Options{Prompt: "p", WorkDir: t.TempDir()})
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestRun_NonZeroExitCarriesStderr(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'boom: bad credentials' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinEnv, bin)

	_, err := Run(context.Background(), Options{Prompt: "p", WorkDir: t.TempDir()})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "bad credentials") {
		t.Fatalf("error should carry the CLI's message, got %v", err)
	}
}

// A worker increment that hangs must not hang the caller, and must not leave the
// agent's own subprocesses running.
func TestRun_TimeoutKillsWorkerTree(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "orphan")
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\nsh -c 'sleep 3; touch " + marker + "' &\nsleep 30\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinEnv, bin)

	start := time.Now()
	_, err := Run(context.Background(), Options{Prompt: "p", WorkDir: dir, Timeout: 500 * time.Millisecond})
	if err == nil {
		t.Fatal("expected a timeout")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Run blocked for %v", elapsed)
	}

	time.Sleep(5 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a worker subprocess survived the timeout")
	}
}

func TestParseResult_Fallbacks(t *testing.T) {
	t.Run("plain text output", func(t *testing.T) {
		res, err := parseResult("just some text\n")
		if err != nil || res.Text != "just some text" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
	t.Run("json without a result key keeps the payload", func(t *testing.T) {
		res, err := parseResult(`{"unexpected":"envelope"}`)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "unexpected") {
			t.Fatalf("Text = %q, want the raw payload as a fallback", res.Text)
		}
		if res.Raw["unexpected"] != "envelope" {
			t.Errorf("Raw should keep the decoded payload, got %v", res.Raw)
		}
	})
	t.Run("camelCase keys", func(t *testing.T) {
		res, err := parseResult(`{"result":"x","sessionId":"s1","numTurns":3,"durationMs":1000}`)
		if err != nil {
			t.Fatal(err)
		}
		if res.SessionID != "s1" || res.NumTurns != 3 || res.Duration != time.Second {
			t.Fatalf("res = %+v", res)
		}
	})
	t.Run("error subtype sets IsError", func(t *testing.T) {
		res, err := parseResult(`{"result":"nope","subtype":"error_max_turns"}`)
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError {
			t.Error("IsError should be true")
		}
	})
	t.Run("empty output is an error", func(t *testing.T) {
		if _, err := parseResult("   "); err == nil {
			t.Error("expected an error")
		}
	})
}
