package bashv2

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestSandboxLabel(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.SandboxDisabled = true
		s := NewSession(SessionOpts{Config: cfg})
		if got := s.sandboxLabel(); got != "disabled" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("names the platform backend", func(t *testing.T) {
		cfg := DefaultConfig()
		s := NewSession(SessionOpts{Config: cfg})
		got := s.sandboxLabel()
		switch runtime.GOOS {
		case "darwin":
			if got != "darwin_best_effort" {
				t.Fatalf("got %q, want darwin_best_effort", got)
			}
		case "linux":
			// linux_bwrap when bwrap is installed, linux_direct otherwise.
			if got != "linux_bwrap" && got != "linux_direct" {
				t.Fatalf("got %q", got)
			}
			_, err := exec.LookPath("bwrap")
			if err == nil && got != "linux_bwrap" {
				t.Fatalf("bwrap is on PATH but label is %q", got)
			}
		default:
			if !strings.HasSuffix(got, "_direct") {
				t.Fatalf("got %q", got)
			}
		}
	})

	t.Run("reflects the configured darwin mode", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("darwin only")
		}
		cfg := DefaultConfig()
		cfg.DarwinSandbox = "OFF"
		s := NewSession(SessionOpts{Config: cfg})
		if got := s.sandboxLabel(); got != "darwin_off" {
			t.Fatalf("got %q, want the mode lowercased", got)
		}
	})
}

// darwinSandbox=required has no Seatbelt profile yet, so it must refuse to run
// rather than silently falling back to an unsandboxed shell.
func TestPrepareRunnerCommand_DarwinRequiredRefuses(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	cfg := DefaultConfig()
	cfg.DarwinSandbox = "required"
	s := NewSession(SessionOpts{Config: cfg})

	_, err := s.prepareRunnerCommand(context.Background(), "/tmp/runner.sh", t.TempDir(), t.TempDir(), nil)
	if err == nil {
		t.Fatal("darwinSandbox=required fell back to an unsandboxed command")
	}
	if !strings.Contains(err.Error(), "not yet supported") {
		t.Fatalf("error = %v", err)
	}
}

// Likewise on Linux: asking for bubblewrap strictly must fail when bwrap is
// absent instead of running the command unsandboxed.
func TestPrepareRunnerCommand_StrictLinuxRefusesWithoutBwrap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	if _, err := exec.LookPath("bwrap"); err == nil {
		t.Skip("bwrap is installed; this covers the missing-bwrap path")
	}
	cfg := DefaultConfig()
	cfg.LinuxUseBubblewrap = true
	cfg.StrictLinuxSandbox = true
	s := NewSession(SessionOpts{Config: cfg})

	_, err := s.prepareRunnerCommand(context.Background(), "/tmp/runner.sh", t.TempDir(), t.TempDir(), nil)
	if err == nil {
		t.Fatal("strictLinuxSandbox ran the command without bwrap")
	}
	if !strings.Contains(err.Error(), "bubblewrap") {
		t.Fatalf("error = %v", err)
	}
}

// SandboxDisabled short-circuits before any backend selection.
func TestPrepareRunnerCommand_DisabledRunsDirectly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell")
	}
	cfg := DefaultConfig()
	cfg.SandboxDisabled = true
	cfg.DarwinSandbox = "required" // must be ignored when the sandbox is off
	s := NewSession(SessionOpts{Config: cfg})

	ws := t.TempDir()
	cmd, err := s.prepareRunnerCommand(context.Background(), "/tmp/runner.sh", ws, ws, []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Dir != ws {
		t.Fatalf("Dir = %q, want %q", cmd.Dir, ws)
	}
	if len(cmd.Args) < 2 || !strings.Contains(cmd.Args[0], "bash") {
		t.Fatalf("args = %v, want a bash invocation", cmd.Args)
	}
	// Every runner must carry the cancellation wiring, or a timeout cannot kill
	// the command's descendants.
	if cmd.WaitDelay == 0 {
		t.Error("WaitDelay not set; Wait can block on pipes held by grandchildren")
	}
	if runtime.GOOS != "windows" && cmd.Cancel == nil {
		t.Error("Cancel not set; cancellation would not kill the process group")
	}
}
