// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"fcuny.net/os-images/internal/run"
)

// Renovate updates it (renovate.json).
const debian = "docker.io/library/debian:forky-slim@sha256:bb5ddb306e3f22778718ecf5a431d5238d01301ff307429a3f0ca9f3fbd0015c"

// packInContainer runs in Debian, which has the versions of the tools that the blog's machine has.
const packInContainer = `set -e
apt-get update -q
apt-get install -y -q --no-install-recommends systemd-repart erofs-utils libcryptsetup12
site-image pack /tree /key /crt "/out/$1"`

type site struct {
	repository string // a checkout of os-images
	name       string
	directory  string // the site's files
	key        string // the private key, in PEM
	version    string
}

// build makes the image NAME_VERSION.raw in the directory out.
func build(ctx context.Context, command run.Func, stdout io.Writer, s site, out string) error {
	if err := checkName(s.name); err != nil {
		return err
	}
	if err := checkFiles(s.directory); err != nil {
		return err
	}
	return s.pack(ctx, command, stdout, out, func(tree string) error {
		return os.CopyFS(filepath.Join(tree, s.name), os.DirFS(s.directory))
	})
}

var versionPattern = regexp.MustCompile(`^[0-9]{14}$`)

// buildCaddyfile makes the image of the blog's Caddy configuration, which has the files of /etc/caddy. The version is
// the time of the commit, as in the OS image, so that the machine knows which configuration is the most recent.
func buildCaddyfile(ctx context.Context, command run.Func, stdout io.Writer, s site, out string) error {
	if !versionPattern.MatchString(s.version) {
		return fmt.Errorf("not the time of a commit, as YYYYMMDDhhmmss: %q", s.version)
	}
	data, err := os.ReadFile(filepath.Join(s.repository, "images/blog/rootfs/etc/caddy/Caddyfile"))
	if err != nil {
		return err
	}
	return s.pack(ctx, command, stdout, out, func(tree string) error {
		return os.WriteFile(filepath.Join(tree, "Caddyfile"), data, 0o644)
	})
}

// pack makes the image with what fill puts in its directory.
func (s site) pack(ctx context.Context, command run.Func, stdout io.Writer, out string, fill func(tree string) error) error {
	if s.key == "" {
		return errors.New("no $SIGNING_KEY")
	}
	// docker takes only whole paths, and makes a directory of a file that isn't there.
	repository, err := filepath.Abs(s.repository)
	if err != nil {
		return err
	}
	certificate := filepath.Join(repository, "images/blog", s.name+"-signing.crt")
	if _, err := os.Stat(certificate); err != nil {
		return err
	}
	if out, err = filepath.Abs(out); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}

	work, err := os.MkdirTemp("", "site-image-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work) // The key is in it.
	// The blog's machine checks that the image is what its name says, and has the version in its file name.
	tree := filepath.Join(work, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return err
	}
	if err := fill(tree); err != nil {
		return err
	}
	release := fmt.Sprintf("IMAGE_ID=%s\nIMAGE_VERSION=%s\n", s.name, s.version)
	if err := os.WriteFile(filepath.Join(tree, "image-release"), []byte(release), 0o644); err != nil {
		return err
	}
	key := filepath.Join(work, "key")
	if err := os.WriteFile(key, []byte(s.key+"\n"), 0o600); err != nil {
		return err
	}
	return command(ctx, stdout, "docker", "run", "--rm",
		"-v", program+":/usr/local/bin/site-image:ro",
		"-v", certificate+":/crt:ro", "-v", tree+":/tree:ro", "-v", key+":/key:ro", "-v", out+":/out",
		// The container has no certificates: apt takes the host's.
		"-v", "/etc/ssl/certs/ca-certificates.crt:/run/ca-certificates.crt:ro",
		"-v", filepath.Join(repository, "images/apt")+":/run/apt:ro", "-e", "APT_CONFIG=/run/apt/mounted-ca.conf",
		debian, "sh", "-c", packInContainer, "sh", s.name+"_"+s.version+".raw")
}

var namePattern = regexp.MustCompile(`^[a-z0-9-]+$`)

func checkName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("not a site's name: %q", name)
	}
	return nil
}

// checkFiles refuses what the blog's machine would refuse. Caddy follows links there.
func checkFiles(directory string) error {
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && !entry.Type().IsRegular() {
			err = fmt.Errorf("%s is neither a file nor a directory", path)
		}
		return err
	})
	if err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(directory, "index.html"))
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("index.html isn't a file")
	}
	return err
}
