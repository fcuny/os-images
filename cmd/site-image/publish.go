// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"fcuny.net/os-images/internal/run"
	"fcuny.net/os-images/internal/siteimage"
)

// Where the blog's machine downloads the images from (images/blog: sysupdate.*.d).
func folder(name string) string {
	if name == "caddyfile" {
		// Its own bucket: fcuny.net's CI can write anywhere in the other, and has a key that the machine trusts.
		return "gs://fcuny-blog-caddyfile/caddyfile/"
	}
	return "gs://fcuny-blog-site/" + name + "/"
}

// publish uploads the newest image of a site in the directory out, and deletes the old ones.
func publish(ctx context.Context, command run.Func, stdout io.Writer, name, out string) error {
	if err := checkName(name); err != nil {
		return err
	}
	images, err := siteimage.List(out, name)
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return fmt.Errorf("no image of %s in %s", name, out)
	}
	image, folder := images[0], folder(name)
	sums := filepath.Join(out, "SHA256SUMS")
	if err := writeSum(filepath.Join(out, image), sums); err != nil {
		return err
	}
	// The image first, so SHA256SUMS never lists one that isn't there. Not cached, or the machine could see an
	// old list for an hour.
	if err := command(ctx, stdout, "gcloud", "storage", "cp", filepath.Join(out, image), folder+image); err != nil {
		return err
	}
	if err := command(ctx, stdout, "gcloud", "storage", "cp", "--cache-control=no-store", sums, folder+"SHA256SUMS"); err != nil {
		return err
	}
	var list bytes.Buffer
	if err := command(ctx, &list, "gcloud", "storage", "ls", folder+name+"_*.raw"); err != nil {
		return err
	}
	old := oldImages(strings.Fields(list.String()), name, image)
	if len(old) == 0 {
		return nil
	}
	return command(ctx, stdout, "gcloud", append([]string{"storage", "rm"}, old...)...)
}

// oldImages are the URLs of the images to delete, oldest first. The previous image stays, for a machine that read
// the old list a moment ago, and so does the published one, whatever its version.
func oldImages(urls []string, name, published string) []string {
	var files []string
	for _, url := range urls {
		files = append(files, path.Base(url))
	}
	siteimage.Sort(files, name)
	var old []string
	for i, file := range files {
		if i >= 2 && file != published {
			old = append(old, folder(name)+file)
		}
	}
	slices.Reverse(old)
	return old
}

// writeSum writes the checksum of a file as sha256sum does, to the file sums.
func writeSum(file, sums string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	return os.WriteFile(sums, fmt.Appendf(nil, "%x  %s\n", hash.Sum(nil), filepath.Base(file)), 0o644)
}
