// SPDX-License-Identifier: LGPL-2.1-or-later

// Command site-image makes the disk images that the blog's machine downloads (images/blog).
//
//	site-image build REPOSITORY NAME DIRECTORY OUT
//	site-image caddyfile REPOSITORY VERSION OUT
//	site-image publish NAME OUT
//	site-image pack TREE KEY CERT OUT
//
// build and publish are for the static sites with their own images. The action publish-site runs them, in the
// repositories of these sites. They need docker, and gcloud with access to the site's folder of the bucket.
//
// caddyfile is build for the blog's Caddy configuration, whose NAME is caddyfile. The caddyfile workflow runs it, and
// publish.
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
	"time"

	"fcuny.net/os-images/internal/run"
)

const usage = run.UsageError(`site-image COMMAND
  build REPOSITORY NAME DIRECTORY OUT   make the signed image of the site NAME, from its files in DIRECTORY, in
                                        the directory OUT; REPOSITORY is a checkout of os-images, and
                                        $SIGNING_KEY the site's private key
  caddyfile REPOSITORY VERSION OUT      the same for Caddy's configuration in REPOSITORY; VERSION is the time of
                                        its commit
  publish NAME OUT                      upload that image to where the blog's machine downloads it
  pack TREE KEY CERT OUT                pack a directory in a signed image, with this machine's systemd-repart`)

//go:embed site.repart.d
var definitions embed.FS

func main() {
	run.Main("site-image", func(ctx context.Context, args []string) error {
		return siteImage(ctx, run.Command, os.Stdout, args)
	})
}

func siteImage(ctx context.Context, command run.Func, stdout io.Writer, args []string) error {
	if len(args) == 0 {
		return usage
	}
	name, args := args[0], args[1:]
	switch {
	case name == "build" && len(args) == 4:
		key := os.Getenv("SIGNING_KEY")
		// The programs that this runs don't need it.
		if err := os.Unsetenv("SIGNING_KEY"); err != nil {
			return err
		}
		return build(ctx, command, stdout, site{
			repository: args[0], name: args[1], directory: args[2], key: key,
			version: time.Now().UTC().Format("20060102150405"),
		}, args[3])
	case name == "caddyfile" && len(args) == 3:
		key := os.Getenv("SIGNING_KEY")
		if err := os.Unsetenv("SIGNING_KEY"); err != nil {
			return err
		}
		return buildCaddyfile(ctx, command, stdout, site{
			repository: args[0], name: "caddyfile", key: key, version: args[1],
		}, args[2])
	case name == "publish" && len(args) == 2:
		return publish(ctx, command, stdout, args[0], args[1])
	case name == "pack" && len(args) == 4:
		return pack(ctx, command, args[0], args[1], args[2], args[3])
	}
	return usage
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
