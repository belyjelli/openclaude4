// Package fsguard confines filesystem paths to a workspace root, resolving
// symlinks so that a link inside the workspace cannot be used to read or write
// outside it. A purely lexical check (filepath.Rel on cleaned strings) accepts
// "link.txt" -> /etc/passwd, so every boundary check goes through here.
package fsguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ResolveRoot returns root as an absolute, symlink-resolved directory suitable
// for [ResolveUnder]. A root that does not exist yet is returned cleaned and
// absolute, without resolution.
func ResolveRoot(root string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", err
	}
	// macOS reaches /tmp and /var through symlinks, so an unresolved root would
	// not match the resolved paths ResolveUnder compares against.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	return abs, nil
}

// ResolveUnder resolves relOrAbs against root (already passed through
// [ResolveRoot]) and returns its symlink-resolved absolute path, or an error if
// it lands outside root. Trailing components that do not exist yet are kept
// literally, so callers that create files still get a confined path.
//
// display names the path in error messages; pass the caller's original input.
func ResolveUnder(root, relOrAbs, display string) (string, error) {
	if display == "" {
		display = relOrAbs
	}

	var p string
	if filepath.IsAbs(relOrAbs) {
		p = filepath.Clean(relOrAbs)
	} else {
		p = filepath.Clean(filepath.Join(root, relOrAbs))
	}
	// The boundary check runs only on the resolved path: root is resolved, and an
	// absolute path may still be spelled through an unresolved prefix
	// (/var/... vs /private/var/... on macOS), which a lexical check would
	// reject even though it is inside the workspace.
	real, err := realPathAllowingMissing(p)
	if err != nil {
		return "", err
	}
	if err := checkUnder(root, real, display); err != nil {
		return "", err
	}
	return real, nil
}

func checkUnder(root, p, display string) error {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return fmt.Errorf("path %q: %w", display, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %q escapes workspace %q", display, root)
	}
	return nil
}

// realPathAllowingMissing resolves symlinks in p, walking up to the deepest
// ancestor that exists and re-appending the missing tail. A dangling symlink in
// the final component stays unresolved, so O_NOFOLLOW at open time refuses to
// write through it rather than following it out of the workspace.
func realPathAllowingMissing(p string) (string, error) {
	missing := ""
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if missing == "" {
				return real, nil
			}
			return filepath.Join(real, missing), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// Walked to the filesystem root without finding anything real.
			return "", err
		}
		missing = filepath.Join(filepath.Base(cur), missing)
		cur = parent
	}
}

// WriteFile writes data to path, refusing to follow a symlink in the final
// component. Callers pass a path already returned by [ResolveUnder]; this
// closes the window between that check and the open, and refuses to write
// through a dangling symlink pointing outside the workspace.
func WriteFile(path string, data []byte, perm fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|oNoFollow, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
