//go:build windows

package fsguard

// Windows has no O_NOFOLLOW; the symlink resolution in ResolveUnder is the
// boundary guard there.
const oNoFollow = 0
