// Package procgroup runs child processes so that cancelling them also stops
// whatever they started.
//
// exec.CommandContext's default cancellation signals only the direct child. A
// shell command that leaves anything running — a sleep, a dev server, a build's
// own subprocess — keeps the inherited stdout pipe open, and Wait blocks on the
// copy until that grandchild exits by itself. The visible effect is a timeout
// that does not time out.
package procgroup

import (
	"os/exec"
	"time"
)

// DefaultWaitDelay bounds how long Wait blocks on output pipes still held by
// grandchildren after the command itself has been killed.
const DefaultWaitDelay = 2 * time.Second

// Configure puts cmd in its own process group and arranges for cancellation to
// kill that whole group, with waitDelay as a backstop for anything that escapes
// it (a child calling setsid). Call it before starting cmd.
func Configure(cmd *exec.Cmd, waitDelay time.Duration) {
	if cmd == nil {
		return
	}
	if waitDelay <= 0 {
		waitDelay = DefaultWaitDelay
	}
	configure(cmd, waitDelay)
}
