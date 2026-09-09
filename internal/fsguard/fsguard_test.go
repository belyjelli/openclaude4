package fsguard

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tempRoot returns a symlink-resolved temporary directory. t.TempDir sits under
// /var on macOS, which is itself a symlink, so an unresolved value would not
// compare equal to what ResolveUnder returns.
func tempRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	return real
}

// mustSymlink creates a symlink, skipping the test where the platform refuses
// (unprivileged Windows).
func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
}

func TestResolveRoot(t *testing.T) {
	real := tempRoot(t)

	t.Run("already resolved is unchanged", func(t *testing.T) {
		got, err := ResolveRoot(real)
		if err != nil || got != real {
			t.Fatalf("got %q, %v; want %q", got, err, real)
		}
	})

	t.Run("resolves a symlinked root", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "link")
		mustSymlink(t, real, link)
		got, err := ResolveRoot(link)
		if err != nil {
			t.Fatal(err)
		}
		if got != real {
			t.Fatalf("got %q, want the resolved target %q", got, real)
		}
	})

	t.Run("relative becomes absolute", func(t *testing.T) {
		t.Chdir(real)
		got, err := ResolveRoot(".")
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(got) {
			t.Fatalf("got %q, want an absolute path", got)
		}
		if got != real {
			t.Fatalf("got %q, want %q", got, real)
		}
	})

	// A root that does not exist cannot be resolved, but must still come back
	// absolute so ResolveUnder has something to compare against.
	t.Run("missing root stays absolute", func(t *testing.T) {
		missing := filepath.Join(real, "no", "such", "dir")
		got, err := ResolveRoot(missing)
		if err != nil {
			t.Fatal(err)
		}
		if got != missing {
			t.Fatalf("got %q, want %q", got, missing)
		}
	})
}

func TestResolveUnder_Allows(t *testing.T) {
	root := tempRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "sub", "file.txt")
	if err := os.WriteFile(inside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"relative file", filepath.Join("sub", "file.txt"), inside},
		{"absolute file", inside, inside},
		{"the root itself", ".", root},
		{"directory", "sub", filepath.Join(root, "sub")},
		{"interior traversal", filepath.Join("sub", "deep", "..", "file.txt"), inside},
		{"missing tail", filepath.Join("sub", "new.txt"), filepath.Join(root, "sub", "new.txt")},
		{"several missing components", filepath.Join("a", "b", "c.txt"), filepath.Join(root, "a", "b", "c.txt")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveUnder(root, tc.input, tc.input)
			if err != nil {
				t.Fatalf("rejected %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveUnder_Rejects(t *testing.T) {
	root := tempRoot(t)
	outside := tempRoot(t)
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, input string }{
		{"parent", ".."},
		{"deep parent", filepath.Join("..", "..", "..")},
		{"traversal to a real file", filepath.Join("..", filepath.Base(outside), "secret.txt")},
		{"absolute outside", secret},
		{"filesystem root", string(filepath.Separator)},
		{"traversal past the filesystem root", strings.Repeat(".."+string(filepath.Separator), 40) + "etc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveUnder(root, tc.input, tc.input)
			if err == nil {
				t.Fatalf("accepted %q as %q", tc.input, got)
			}
		})
	}
}

func TestResolveUnder_Symlinks(t *testing.T) {
	root := tempRoot(t)
	outside := tempRoot(t)
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	realInside := filepath.Join(root, "real.txt")
	if err := os.WriteFile(realInside, []byte("i"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("link to a file outside is rejected", func(t *testing.T) {
		link := filepath.Join(root, "escape.txt")
		mustSymlink(t, secret, link)
		if got, err := ResolveUnder(root, "escape.txt", "escape.txt"); err == nil {
			t.Fatalf("accepted a link out of the workspace as %q", got)
		} else if !strings.Contains(err.Error(), "escapes workspace") {
			t.Fatalf("unexpected error: %v", err)
		}
		_ = link
	})

	t.Run("link to a directory outside is rejected", func(t *testing.T) {
		mustSymlink(t, outside, filepath.Join(root, "dirlink"))
		// Both an existing file through the link and a not-yet-created one.
		for _, p := range []string{
			filepath.Join("dirlink", "secret.txt"),
			filepath.Join("dirlink", "new.txt"),
		} {
			if got, err := ResolveUnder(root, p, p); err == nil {
				t.Fatalf("accepted %q as %q", p, got)
			}
		}
	})

	t.Run("link inside resolves to its target", func(t *testing.T) {
		mustSymlink(t, realInside, filepath.Join(root, "alias.txt"))
		got, err := ResolveUnder(root, "alias.txt", "alias.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got != realInside {
			t.Fatalf("got %q, want %q", got, realInside)
		}
	})

	t.Run("chain of links inside resolves", func(t *testing.T) {
		mustSymlink(t, realInside, filepath.Join(root, "one.txt"))
		mustSymlink(t, filepath.Join(root, "one.txt"), filepath.Join(root, "two.txt"))
		got, err := ResolveUnder(root, "two.txt", "two.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got != realInside {
			t.Fatalf("got %q, want %q", got, realInside)
		}
	})

	// A dangling link has no target to resolve, so the boundary check cannot see
	// where it points and ResolveUnder returns the literal path. WriteFile's
	// O_NOFOLLOW is what stops the write; this documents that division.
	t.Run("dangling link resolves literally and is refused at write", func(t *testing.T) {
		link := filepath.Join(root, "dangling.txt")
		mustSymlink(t, filepath.Join(outside, "not-yet.txt"), link)

		got, err := ResolveUnder(root, "dangling.txt", "dangling.txt")
		if err != nil {
			t.Fatalf("expected the literal path, got error %v", err)
		}
		if got != link {
			t.Fatalf("got %q, want %q", got, link)
		}
		if err := WriteFile(got, []byte("x"), 0o600); err == nil {
			t.Fatal("WriteFile followed a dangling symlink")
		}
		if _, err := os.Stat(filepath.Join(outside, "not-yet.txt")); err == nil {
			t.Fatal("a file was created outside the workspace")
		}
	})
}

// An ancestor that is a regular file cannot be walked through. The call must
// fail rather than fall back to something outside the workspace.
func TestResolveUnder_AncestorIsAFile(t *testing.T) {
	root := tempRoot(t)
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join("file.txt", "child.txt")
	if got, err := ResolveUnder(root, p, p); err == nil {
		t.Fatalf("accepted %q as %q", p, got)
	}
}

// A resolve failure that is not "does not exist" must surface, not be treated
// as a missing component and skipped over.
func TestResolveUnder_UnreadableAncestor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions differ on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	root := tempRoot(t)
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	p := filepath.Join("locked", "f.txt")
	got, err := ResolveUnder(root, p, p)
	if err == nil {
		t.Fatalf("accepted %q as %q despite an unreadable ancestor", p, got)
	}
	if strings.Contains(err.Error(), "escapes workspace") {
		t.Fatalf("permission failure reported as an escape: %v", err)
	}
}

func TestResolveUnder_DisplayNameInError(t *testing.T) {
	root := tempRoot(t)
	_, err := ResolveUnder(root, "..", "the-original-input")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "the-original-input") {
		t.Fatalf("error should name the caller's input, got %v", err)
	}

	// An empty display falls back to the path itself.
	_, err = ResolveUnder(root, "..", "")
	if err == nil || !strings.Contains(err.Error(), "..") {
		t.Fatalf("expected the path in the message, got %v", err)
	}
}

func TestWriteFile(t *testing.T) {
	root := tempRoot(t)

	t.Run("creates and truncates", func(t *testing.T) {
		p := filepath.Join(root, "out.txt")
		if err := WriteFile(p, []byte("first pass"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteFile(p, []byte("second"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "second" {
			t.Fatalf("got %q, want %q (file was not truncated)", got, "second")
		}
	})

	t.Run("applies the mode", func(t *testing.T) {
		p := filepath.Join(root, "mode.txt")
		if err := WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
		}
	})

	t.Run("refuses a symlink final component", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("O_NOFOLLOW has no Windows equivalent; ResolveUnder is the guard there")
		}
		target := filepath.Join(root, "target.txt")
		if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "link.txt")
		mustSymlink(t, target, link)

		if err := WriteFile(link, []byte("overwritten"), 0o600); err == nil {
			t.Fatal("WriteFile followed a symlink")
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "original" {
			t.Fatalf("target was modified through the link: %q", got)
		}
	})

	// The window this closes: a path is checked while it does not exist, then a
	// symlink is planted at it before the write lands.
	t.Run("refuses a symlink planted after the check", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("O_NOFOLLOW has no Windows equivalent")
		}
		outside := tempRoot(t)
		p, err := ResolveUnder(root, "toctou.txt", "toctou.txt")
		if err != nil {
			t.Fatal(err)
		}
		mustSymlink(t, filepath.Join(outside, "planted.txt"), p)

		if err := WriteFile(p, []byte("x"), 0o600); err == nil {
			t.Fatal("WriteFile followed a symlink planted after the boundary check")
		}
		if _, err := os.Stat(filepath.Join(outside, "planted.txt")); err == nil {
			t.Fatal("a file was created outside the workspace")
		}
	})
}
