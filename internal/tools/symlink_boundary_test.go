package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// symlinkWorkspace returns a workspace root and an outside directory holding
// secret.txt, with the workspace root already symlink-resolved so tests can
// compare returned paths directly.
func symlinkWorkspace(t *testing.T) (root, outside, secret string) {
	t.Helper()
	root = t.TempDir()
	outside = t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if real, err := filepath.EvalSymlinks(outside); err == nil {
		outside = real
	}
	secret = filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, outside, secret
}

func TestResolveUnderWorkdir_rejectsSymlinkToFileOutside(t *testing.T) {
	root, _, secret := symlinkWorkspace(t)
	if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkDir(context.Background(), root)

	if _, err := resolveUnderWorkdir(ctx, "link.txt"); err == nil {
		t.Fatal("expected symlink out of the workspace to be rejected")
	} else if !strings.Contains(err.Error(), "escapes workspace") {
		t.Fatalf("expected escape error, got %v", err)
	}

	got, err := ReadWorkspaceText(ctx, "link.txt")
	if err == nil {
		t.Fatalf("FileRead followed a symlink out of the workspace: %q", got)
	}
}

func TestResolveUnderWorkdir_rejectsSymlinkedDirOutside(t *testing.T) {
	root, outside, _ := symlinkWorkspace(t)
	if err := os.Symlink(outside, filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkDir(context.Background(), root)

	if _, err := FileWrite.Execute(FileWrite{}, ctx, map[string]any{
		"file_path": filepath.Join("dirlink", "pwned.txt"),
		"content":   "x",
	}); err == nil {
		t.Fatal("expected write through a symlinked directory to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outside, "pwned.txt")); err == nil {
		t.Fatal("FileWrite created a file outside the workspace")
	}
}

// A dangling symlink has no resolvable target, so the boundary check cannot see
// where it points; the write must not follow it.
func TestFileWrite_refusesDanglingSymlink(t *testing.T) {
	root, outside, _ := symlinkWorkspace(t)
	target := filepath.Join(outside, "not-yet.txt")
	if err := os.Symlink(target, filepath.Join(root, "dangling.txt")); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkDir(context.Background(), root)

	if _, err := FileWrite.Execute(FileWrite{}, ctx, map[string]any{
		"file_path": "dangling.txt",
		"content":   "x",
	}); err == nil {
		t.Fatal("expected write through a dangling symlink to be rejected")
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("FileWrite created a file outside the workspace via a dangling symlink")
	}
}

// Symlinks that stay inside the workspace keep working.
func TestResolveUnderWorkdir_allowsSymlinkInsideWorkspace(t *testing.T) {
	root, _, _ := symlinkWorkspace(t)
	real := filepath.Join(root, "real.txt")
	if err := os.WriteFile(real, []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkDir(context.Background(), root)

	got, err := resolveUnderWorkdir(ctx, "alias.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != real {
		t.Fatalf("got %q, want the resolved target %q", got, real)
	}
	text, err := ReadWorkspaceText(ctx, "alias.txt")
	if err != nil {
		t.Fatal(err)
	}
	if text != "inside" {
		t.Fatalf("got %q, want %q", text, "inside")
	}
}

// FileWrite creates parent directories, so a path whose tail does not exist yet
// must still resolve.
func TestResolveUnderWorkdir_allowsMissingTail(t *testing.T) {
	root, _, _ := symlinkWorkspace(t)
	ctx := WithWorkDir(context.Background(), root)

	got, err := resolveUnderWorkdir(ctx, filepath.Join("a", "b", "c.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "a", "b", "c.txt"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
