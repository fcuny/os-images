// SPDX-License-Identifier: LGPL-2.1-or-later

// Command site-image makes the disk images that the blog's machine downloads (images/blog).
//
//	site-image pack TREE KEY CERT OUT
//
// pack packs the directory TREE into a disk image at OUT, signed with KEY: its files in an erofs partition,
// their dm-verity hashes, and a signature of the root hash. The blog's machine accepts the image if CERT is in
// its /usr/lib/verity.d.
//
// It needs systemd-repart, with libcryptsetup, and mkfs.erofs (on Debian: systemd-repart, libcryptsetup12,
// erofs-utils). The partition types name the build machine's architecture, so run it on an amd64 machine, like
// the blog's VM.
package main

import (
	"context"
	"embed"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"fcuny.net/os-images/internal/run"
)

const usage = run.UsageError("site-image pack TREE KEY CERT OUT")

//go:embed site.repart.d
var definitions embed.FS

func main() {
	run.Main("site-image", func(ctx context.Context, args []string) error {
		return siteImage(ctx, run.Command, args)
	})
}

func siteImage(ctx context.Context, command run.Func, args []string) error {
	if len(args) != 5 || args[0] != "pack" {
		return usage
	}
	return pack(ctx, command, args[1], args[2], args[3], args[4])
}

func pack(ctx context.Context, command run.Func, tree, key, cert, out string) error {
	dir, err := os.MkdirTemp("", "site-image-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.CopyFS(dir, definitions); err != nil {
		return err
	}
	if err := os.Remove(out); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// It writes a table of the partitions.
	return command(ctx, io.Discard, "systemd-repart",
		"--no-pager", "--empty=create", "--size=auto", "--dry-run=no",
		"--definitions="+filepath.Join(dir, "site.repart.d"),
		"--root="+tree, "--private-key="+key, "--certificate="+cert, out)
}
