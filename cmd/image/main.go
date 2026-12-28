// SPDX-License-Identifier: LGPL-2.1-or-later

// Command image builds, seals and installs the bootc images, and writes their SBOMs. It runs podman on Linux,
// on a machine of the image's architecture. The ones that run in an image (commands.go) are compiled with Go. Run
// it from this repository.
//
//	image build DIR TAG [OPTION...]
//	image seal IMAGE DIR TAG SECUREBOOT_KEY PCR_KEY
//	image install IMAGE TARGET DISK
//	image sbom IMAGE
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"fcuny.net/os-images/internal/repo"
	"fcuny.net/os-images/internal/run"
)

const usage = run.UsageError(`image COMMAND
  build DIR TAG [OPTION...]                       build the image in DIR as TAG; podman build gets each OPTION
  seal IMAGE DIR TAG SECUREBOOT_KEY PCR_KEY       seal IMAGE as TAG; DIR has the public halves of the keys
  install IMAGE TARGET DISK                       install IMAGE on a new disk image; the host tracks TARGET
  sbom IMAGE                                      write the SBOM of IMAGE, in SPDX`)

func main() {
	run.Main("image", func(ctx context.Context, args []string) error {
		// podman's client for other systems ignores --no-hostname, so the builds fail, and it leaves
		// copies of the signing keys in the current directory.
		if runtime.GOOS != "linux" {
			return errors.New("this only runs on Linux")
		}
		return image(ctx, run.Command, os.Stdout, args)
	})
}

func image(ctx context.Context, command run.Func, stdout io.Writer, args []string) error {
	if len(args) == 0 {
		return usage
	}
	name, args := args[0], args[1:]
	switch {
	case name == "build" && len(args) >= 2:
		root, err := repo.Root()
		if err != nil {
			return err
		}
		return withCommands(ctx, command, root, args[0], func(options []string) error {
			return command(ctx, stdout, "podman", buildArgs(root, args[0], args[1], append(options, args[2:]...))...)
		})
	case name == "seal" && len(args) == 5:
		root, err := repo.Root()
		if err != nil {
			return err
		}
		return withCommands(ctx, command, root, filepath.Join(root, "sealing"), func(options []string) error {
			return command(ctx, stdout, "podman", sealArgs(root, args[0], args[1], args[2], args[3], args[4], options)...)
		})
	case name == "install" && len(args) == 3:
		return install(ctx, command, stdout, args[0], args[1], args[2])
	case name == "sbom" && len(args) == 1:
		return sbom(ctx, command, stdout, args[0])
	}
	return usage
}
