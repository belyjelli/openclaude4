package procgroup

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestConfigure_NilCommand(t *testing.T) {
	Configure(nil, time.Second) // must not panic
}

func TestConfigure_SetsWaitDelay(t *testing.T) {
	cmd := exec.Command("echo", "hi")
	Configure(cmd, 3*time.Second)
	if cmd.WaitDelay != 3*time.Second {
		t.Fatalf("WaitDelay = %v, want 3s", cmd.WaitDelay)
	}
}

func TestConfigure_DefaultsWaitDelay(t *testing.T) {
	for _, d := range []time.Duration{0, -1} {
		cmd := exec.Command("echo", "hi")
		Configure(cmd, d)
		if cmd.WaitDelay != DefaultWaitDelay {
			t.Fatalf("WaitDelay = %v for input %v, want the default %v", cmd.WaitDelay, d, DefaultWaitDelay)
		}
	}
}

// The property that matters: cancelling a command also stops what it started,
// and Run returns promptly instead of blocking on the survivor's pipe.
func TestConfigure_CancellationStopsDescendants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "orphan")
	script := "sh -c 'sleep 3; touch " + marker + "' & sleep 30"

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	Configure(cmd, DefaultWaitDelay)

	start := time.Now()
	if err := cmd.Run(); err == nil {
		t.Fatal("expected the command to be killed")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Run blocked for %v; the descendant's pipe was still open", elapsed)
	}

	time.Sleep(5 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a descendant survived cancellation")
	}
}

// Without Configure the same command demonstrates the behaviour being fixed, so
// this test documents why the package exists. It is skipped in -short runs.
func TestUnconfigured_BlocksOnDescendant(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("slow by design")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 5")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	start := time.Now()
	_ = cmd.Run()
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Skipf("platform already terminates descendants after %v; nothing to contrast", elapsed)
	}
}
