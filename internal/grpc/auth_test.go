package ocrpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func ctxWithAuth(values ...string) context.Context {
	if len(values) == 0 {
		return context.Background()
	}
	return metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("authorization", values[0]))
}

func TestCheckBearer(t *testing.T) {
	const token = "s3cret-token"
	cases := []struct {
		name string
		ctx  context.Context
		want codes.Code
	}{
		{"valid", ctxWithAuth("Bearer " + token), codes.OK},
		{"lowercase scheme", ctxWithAuth("bearer " + token), codes.OK},
		{"bare token", ctxWithAuth(token), codes.OK},
		{"wrong token", ctxWithAuth("Bearer nope"), codes.Unauthenticated},
		{"empty header", ctxWithAuth(""), codes.Unauthenticated},
		{"no metadata", context.Background(), codes.Unauthenticated},
		{"prefix of token", ctxWithAuth("Bearer s3cret"), codes.Unauthenticated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBearer(tc.ctx, token)
			if got := status.Code(err); got != tc.want {
				t.Fatalf("code = %v, want %v (err %v)", got, tc.want, err)
			}
		})
	}
}

// An empty configured token disables the check; serve refuses to reach this
// state on a network-reachable address.
func TestCheckBearer_NoTokenConfigured(t *testing.T) {
	if err := checkBearer(context.Background(), ""); err != nil {
		t.Fatalf("want no error with auth disabled, got %v", err)
	}
}

func TestResolveClientWorkDir(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if real, err := filepath.EvalSymlinks(outside); err == nil {
		outside = real
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	t.Run("empty means the root", func(t *testing.T) {
		got, err := resolveClientWorkDir(root, "")
		if err != nil || got != root {
			t.Fatalf("got %q, %v; want %q", got, err, root)
		}
	})
	t.Run("relative stays inside", func(t *testing.T) {
		got, err := resolveClientWorkDir(root, "sub")
		if err != nil || got != filepath.Join(root, "sub") {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	for _, bad := range []string{"/", "/etc", "..", "../..", outside, "escape"} {
		t.Run("rejects "+bad, func(t *testing.T) {
			got, err := resolveClientWorkDir(root, bad)
			if err == nil {
				t.Fatalf("working_directory %q was accepted as %q", bad, got)
			}
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("code = %v, want InvalidArgument", status.Code(err))
			}
		})
	}
}
