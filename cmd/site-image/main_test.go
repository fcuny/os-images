// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fcuny.net/os-images/internal/run"
)

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"pack"}, {"pack", "tree", "key", "cert"}, {"pack", "a", "b", "c", "d", "e"}, {"tree", "key", "cert", "out", "more"},
		{"build", "repo", "name", "dir"}, {"caddyfile", "repo", "version"}, {"publish", "name"}, {"publish", "name", "out", "more"}} {
		err := siteImage(t.Context(), func(context.Context, io.Writer, string, ...string) error {
			t.Errorf("%q: ran a program", args)
			return nil
		}, io.Discard, args)
		if want := run.UsageError(""); !errors.As(err, &want) {
			t.Errorf("%q: got %v, want the usage", args, err)
		}
	}
}

func TestPack(t *testing.T) {
	for _, failure := range []error{nil, errors.New("no space left")} {
		t.Setenv("TMPDIR", t.TempDir())
		out := filepath.Join(t.TempDir(), "site.raw")
		if err := os.WriteFile(out, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		calls := 0
		err := siteImage(t.Context(), func(_ context.Context, _ io.Writer, name string, args ...string) error {
			calls++
			i := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--definitions=") })
			if name != "systemd-repart" || i < 0 {
				t.Fatalf("ran %s %q", name, args)
			}
			dir := strings.TrimPrefix(args[i], "--definitions=")
			want := []string{
				"--no-pager", "--empty=create", "--size=auto", "--dry-run=no", "--definitions=" + dir,
				"--root=tree", "--private-key=key", "--certificate=cert", out,
			}
			if !slices.Equal(args, want) {
				t.Errorf("got  %q\nwant %q", args, want)
			}
			// The data, its hashes, and their signature. Without the last one, the image isn't signed.
			files, err := filepath.Glob(filepath.Join(dir, "*.conf"))
			if err != nil || len(files) != 3 {
				t.Errorf("got the definitions %q, %v", files, err)
			}
			if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the old image is still there: %v", err)
			}
			return failure
		}, io.Discard, []string{"pack", "tree", "key", "cert", out})
		if !errors.Is(err, failure) || calls != 1 {
			t.Errorf("got %v after %d calls, want %v", err, calls, failure)
		}
		if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) != 0 {
			t.Errorf("left %v behind, %v", left, err)
		}
	}
}
