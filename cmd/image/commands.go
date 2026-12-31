// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"fcuny.net/os-images/internal/run"
)

// module is the directory of a Go module in this repository, and the packages in it that are commands.
type module struct {
	dir      string
	packages []string
}

// commands are the ones in cmd that run in an image, by the name of the directory with its Containerfile. The
// Containerfile copies them from the build context called commands.
var commands = map[string][]module{
	"blog":    {{".", []string{"./cmd/blog-status", "./cmd/blog-update"}}, {"cmd/blog-agent", []string{"."}}},
	"sealing": {{".", []string{"./cmd/repart-var"}}},
}

// withCommands calls build with podman's options for the commands of the image in dir, which it compiles first.
func withCommands(ctx context.Context, command run.Func, root, dir string, build func(options []string) error) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	modules := commands[filepath.Base(dir)]
	if len(modules) == 0 {
		return build(nil)
	}
	bin, err := os.MkdirTemp("", "commands-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(bin)
	// What go prints is about the build, like what podman prints on its standard error.
	for _, m := range modules {
		if err := command(ctx, os.Stderr, "env", compileArgs(root, bin, m)...); err != nil {
			return err
		}
	}
	return build([]string{"--build-context", "commands=" + bin})
}

// compileArgs are env's arguments to compile the commands into the directory bin. They're for Linux on this
// machine's architecture, like the image, and need no C library. The caller's own Go settings don't change that.
func compileArgs(root, bin string, m module) []string {
	return append([]string{
		"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + runtime.GOARCH, "GOFLAGS=",
		// Without the version control's state: as root, git refuses to read another user's repository.
		"go", "build", "-C", filepath.Join(root, m.dir), "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", bin,
	}, m.packages...)
}
