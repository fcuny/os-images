// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"fcuny.net/os-images/internal/run"
)

// commands are the ones in cmd that run in an image, by the name of the directory with its Containerfile. The
// Containerfile copies them from the build context called commands.
var commands = map[string][]string{
	"blog":    {"blog-status", "blog-update"},
	"sealing": {"repart-var"},
}

// withCommands calls build with podman's options for the commands of the image in dir, which it compiles first.
func withCommands(ctx context.Context, command run.Func, root, dir string, build func(options []string) error) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	names := commands[filepath.Base(dir)]
	if len(names) == 0 {
		return build(nil)
	}
	bin, err := os.MkdirTemp("", "commands-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(bin)
	// What go prints is about the build, like what podman prints on its standard error.
	if err := command(ctx, os.Stderr, "env", compileArgs(root, bin, names)...); err != nil {
		return err
	}
	return build([]string{"--build-context", "commands=" + bin})
}

// compileArgs are env's arguments to compile the commands into the directory bin. They're for Linux on this
// machine's architecture, like the image, and need no C library. The caller's own Go settings don't change that.
func compileArgs(root, bin string, names []string) []string {
	args := []string{
		"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + runtime.GOARCH, "GOFLAGS=",
		// Without the version control's state: as root, git refuses to read another user's repository.
		"go", "build", "-C", root, "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", bin,
	}
	for _, name := range names {
		args = append(args, "./cmd/"+name)
	}
	return args
}
