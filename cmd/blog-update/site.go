// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"fcuny.net/os-images/internal/siteimage"
)

// site updates a static site, whose images are called name. Caddy has it mounted at target. inspect, if there is
// one, says what's wrong with a mounted image whose signature is good.
func (u updater) site(ctx context.Context, name, target string, inspect func(mounted, version string) (string, error)) error {
	if err := u.download(ctx, name); err != nil {
		return err
	}
	images, err := siteimage.List(u.dir, name)
	if err != nil {
		return err
	}
	current, _ := os.Readlink(u.path(siteimage.Current)) // There is none at first.
	for _, image := range images {
		if image == filepath.Base(current) {
			return nil
		}
		problem, err := u.check(ctx, image, func(mounted string) (string, error) {
			if inspect == nil {
				return "", nil
			}
			return inspect(mounted, siteimage.Version(image, name))
		})
		if err != nil {
			return err
		}
		if problem == "" {
			return u.serve(ctx, image, target)
		}
		if err := u.refuse(image, problem); err != nil {
			return err
		}
	}
	return nil
}

// serve switches Caddy to an image.
func (u updater) serve(ctx context.Context, image, target string) error {
	// A stopped Caddy picks it up when it starts. A running one gets it in place of the old one, without a
	// restart: requests keep being answered.
	if u.command(ctx, u.stdout, "systemctl", "-q", "is-active", "caddy.service") == nil {
		if err := u.command(ctx, u.stdout, "systemctl", "mount-image", "--read-only", "caddy.service",
			u.path(image), target); err != nil {
			return err
		}
	}
	// After the swap, so that one that fails is tried again.
	link := u.path(siteimage.Current)
	if err := remove(link + ".new"); err != nil {
		return err
	}
	if err := os.Symlink(image, link+".new"); err != nil {
		return err
	}
	if err := os.Rename(link+".new", link); err != nil {
		return err
	}
	fmt.Fprintf(u.stdout, "Serving %s.\n", image)
	return nil
}

// inspectStatic says what's wrong with the mounted image of the static site name. It has the site in a directory
// called name, and a file image-release with IMAGE_ID=name and IMAGE_VERSION=version. systemd accepts any image
// signed with any key in /usr/lib/verity.d, so this file keeps one site's key from replacing another site, and
// an old image from coming back under a newer name.
func inspectStatic(mounted, name, version string) (string, error) {
	// First, so that what follows doesn't follow a link either.
	if problem, err := onlyFiles(mounted); err != nil || problem != "" {
		return problem, err
	}
	inside, err := identity(filepath.Join(mounted, "image-release"))
	if err != nil {
		return "", err
	}
	if inside != name+" "+version {
		return fmt.Sprintf("it says it is '%s'", inside), nil
	}
	if info, err := os.Stat(filepath.Join(mounted, name, "index.html")); err != nil || !info.Mode().IsRegular() {
		return fmt.Sprintf("it has no %s/index.html", name), nil
	}
	return "", nil
}

// onlyFiles says if a mounted image has something else than files and directories. Caddy follows links, which could
// lead to its own private keys.
func onlyFiles(mounted string) (problem string, err error) {
	err = filepath.WalkDir(mounted, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			problem = "it has more than files and directories"
			return fs.SkipAll
		}
		return nil
	})
	return problem, err
}
