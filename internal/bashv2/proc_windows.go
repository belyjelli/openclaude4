//go:build windows

package bashv2

import "os/exec"

// configureProcessGroup bounds how long Wait blocks on pipes inherited by
// grandchildren. Windows has no process-group kill equivalent here, so the
// WaitDelay backstop is what keeps a cancelled command from hanging.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = processWaitDelay
}
