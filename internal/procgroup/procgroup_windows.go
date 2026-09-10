//go:build windows

package procgroup

import (
	"os/exec"
	"time"
)

// Windows has no process-group kill equivalent here, so the WaitDelay backstop
// is what keeps a cancelled command from hanging on inherited pipes.
func configure(cmd *exec.Cmd, waitDelay time.Duration) {
	cmd.WaitDelay = waitDelay
}
