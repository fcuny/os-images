// SPDX-License-Identifier: LGPL-2.1-or-later

// Command blog-update downloads the newest image of a part of the blog, checks it, and switches to it. It runs
// on the blog's machine, from a service that gives it a directory for the images ($STATE_DIRECTORY) and one to
// mount them in ($RUNTIME_DIRECTORY).
//
//	blog-update site          the website (site-update.service)
//	blog-update server        the website's server (server-update.service)
//	blog-update static NAME   a static site with its own image (image-update@NAME.service)
//	blog-update caddyfile     Caddy's configuration (caddyfile-update.service)
//
//	blog-update caddyfile check   not an update: checks the configuration before Caddy starts (caddyfile-check.service)
//
// A refused image is deleted, and the part keeps the one it has. The file refused then says why, for the status
// page (cmd/blog-status).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fcuny.net/os-images/internal/run"
)

const usage = run.UsageError(`blog-update PART
  site          update the website
  server        update the website's server
  static NAME   update the static site NAME
  caddyfile     update Caddy's configuration
  caddyfile check   check that Caddy can start with the configuration it has`)

func main() {
	run.Main("blog-update", func(ctx context.Context, args []string) error {
		u := updater{
			command: run.Command, stdout: os.Stdout, stderr: os.Stderr,
			dir: os.Getenv("STATE_DIRECTORY"), runtime: os.Getenv("RUNTIME_DIRECTORY"), socket: "/run/blog-server.sock",
			osRelease: "/usr/lib/os-release", caddyAddress: localCaddy, pause: time.Second,
		}
		return u.update(ctx, args)
	})
}

type updater struct {
	command        run.Func
	stdout, stderr io.Writer
	dir            string // where the images are
	runtime        string // where they're mounted to be checked
	socket         string // the server's
	osRelease      string
	caddyAddress   func(address string) (network, local string) // where to find Caddy for an address
	pause          time.Duration                                // between two questions to Caddy
}

func (u updater) update(ctx context.Context, args []string) error {
	var part string
	if len(args) > 0 {
		part = args[0]
	}
	switch {
	case part == "site" && len(args) == 1, part == "server" && len(args) == 1, part == "static" && len(args) == 2,
		part == caddyfileName && (len(args) == 1 || len(args) == 2 && args[1] == "check"):
	default:
		return usage
	}
	if u.dir == "" || u.runtime == "" {
		return errors.New("no $STATE_DIRECTORY or $RUNTIME_DIRECTORY: run this from its service")
	}
	switch part {
	case "server":
		return u.server(ctx)
	case caddyfileName:
		if len(args) == 2 {
			return u.checkCaddyfile(ctx)
		}
		return u.caddyfile(ctx)
	case "static":
		name := args[1]
		return u.site(ctx, name, "/usr/share/blog-sites/"+name, func(mounted, version string) (string, error) {
			return inspectStatic(mounted, name, version)
		})
	}
	return u.site(ctx, "site", "/usr/share/blog", nil)
}

// path is a file in the directory of the images.
func (u updater) path(name string) string { return filepath.Join(u.dir, name) }

// download gets the newest image, if there is a new one. systemd-sysupdate doesn't check it.
func (u updater) download(ctx context.Context, component string) error {
	if err := u.command(ctx, u.stdout, "/usr/lib/systemd/systemd-sysupdate", "--component="+component, "update"); err != nil {
		return err
	}
	return remove(u.path("refused"))
}

// check says what's wrong with an image, if anything: its signature, or what inspect finds in it.
func (u updater) check(ctx context.Context, image string, inspect func(mounted string) (string, error)) (problem string, err error) {
	mounted := filepath.Join(u.runtime, "check")
	// Only mounting checks the signature: systemd-dissect --validate doesn't.
	if err := u.command(ctx, u.stdout, "systemd-dissect", "--image-policy=root=signed", "--read-only", "--mkdir",
		"--mount", u.path(image), mounted); err != nil {
		if ctx.Err() != nil {
			return "", err // Told to stop. The image may be fine.
		}
		return "its signature doesn't check out", nil
	}
	if inspect != nil {
		problem, err = inspect(mounted)
	}
	// Also when told to stop, so that nothing stays mounted.
	return problem, errors.Join(err,
		u.command(context.WithoutCancel(ctx), u.stdout, "systemd-dissect", "--umount", "--rmdir", mounted))
}

// refuse deletes an image, and says why.
func (u updater) refuse(image, problem string) error {
	fmt.Fprintf(u.stderr, "Refusing %s: %s.\n", image, problem)
	return errors.Join(
		os.WriteFile(u.path("refused"), []byte(image+": "+problem+"\n"), 0o644),
		os.Remove(u.path(image)))
}

// identity is the IMAGE_ID and IMAGE_VERSION in a file like os-release, separated by a space. The signature
// covers them, but not the name of the image's file.
func identity(file string) (string, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var values []string
	for line := range strings.Lines(string(data)) {
		if key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key == "IMAGE_ID" || key == "IMAGE_VERSION" {
			values = append(values, strings.Trim(value, `"'`))
		}
	}
	return strings.Join(values, " "), nil
}

// remove deletes a file that may not exist.
func remove(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
