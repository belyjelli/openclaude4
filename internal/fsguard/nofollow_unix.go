//go:build !windows

package fsguard

import "syscall"

// oNoFollow makes the final open fail if the last path component is a symlink.
const oNoFollow = syscall.O_NOFOLLOW
