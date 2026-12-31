// SPDX-License-Identifier: LGPL-2.1-or-later

// Command blog-status writes a page with what runs on the blog's machine, as text: the OS, what failed, the
// Secure Boot mode, and for each part its version, its last update check, and the image that check refused.
// status.service runs it every minute, as a user that can only read, and Caddy serves the page at
// https://fcuny.net/status.
//
// Anyone can read the page, so nothing secret goes in it: no logs, and no addresses of visitors.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"fcuny.net/os-images/internal/run"
	"fcuny.net/os-images/internal/secureboot"
)

func main() {
	run.Main("blog-status", func(ctx context.Context, args []string) error {
		if len(args) != 0 {
			return run.UsageError("blog-status")
		}
		dir := os.Getenv("RUNTIME_DIRECTORY")
		if dir == "" {
			return errors.New("no $RUNTIME_DIRECTORY: run this from its service")
		}
		m := machine{
			command: run.Command, osRelease: "/usr/lib/os-release", blog: "/var/lib/blog", efivars: secureboot.Efivars,
		}
		report := m.report(ctx, time.Now())
		if err := ctx.Err(); err != nil {
			return err // Told to stop, so the report misses what it couldn't ask for.
		}
		return replace(filepath.Join(dir, "status.txt"), report)
	})
}

// replace writes a file in one step: Caddy reads the old text or the new one, never a part of it.
func replace(path, text string) error {
	if err := os.WriteFile(path+".new", []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
