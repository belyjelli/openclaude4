package tools

import (
	"context"
	"os"

	"github.com/gitlawb/openclaude4/internal/fsguard"
)

const maxReadFileBytes = 512 * 1024

// ResolveUnderWorkdir resolves relOrAbs to an absolute path confined under [WorkDir](ctx).
// Symlinks are resolved before the boundary check, so a link inside the
// workspace cannot point outside it; the returned path is the resolved one.
func ResolveUnderWorkdir(ctx context.Context, relOrAbs string) (string, error) {
	return resolveUnderWorkdir(ctx, relOrAbs)
}

func resolveUnderWorkdir(ctx context.Context, relOrAbs string) (string, error) {
	root, err := workspaceRoot(ctx)
	if err != nil {
		return "", err
	}
	return fsguard.ResolveUnder(root, relOrAbs, relOrAbs)
}

// workspaceRoot returns the absolute, symlink-resolved workspace root for ctx,
// falling back to the process working directory when none is set.
func workspaceRoot(ctx context.Context) (string, error) {
	root := WorkDir(ctx)
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		root = wd
	}
	return fsguard.ResolveRoot(root)
}
