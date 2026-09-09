//go:build !windows

package bashv2

import (
	"os/exec"
	"syscall"
)

// configureProcessGroup makes cmd the leader of a new process group and kills
// that whole group when the context is cancelled.
//
// exec.CommandContext's default cancel signals only the direct child. A shell
// command that leaves anything running — a sleep, a dev server, a build's own
// subprocess — keeps the inherited stdout pipe open, and Wait blocks on the
// copy until that grandchild exits on its own. The effect is that
// timeout_seconds and caller cancellation are both ignored for exactly the
// commands that need them most.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// A negative pid targets the process group, so descendants die too.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	// Backstop for anything that escapes the group (a child calling setsid):
	// stop waiting on inherited pipes rather than hanging indefinitely.
	cmd.WaitDelay = processWaitDelay
}
