// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"path/filepath"
	"slices"
)

// The key of CI's cache of the compiled bootc has this file in it (.github/workflows/bootc-test.yml), so a
// change here compiles it again.

// buildArgs are podman's arguments to build the image in dir as tag. The Containerfiles remove /etc/hostname,
// which podman bind-mounts into RUN steps unless told not to.
func buildArgs(root, dir, tag string, options []string) []string {
	return slices.Concat(
		[]string{"build", "--no-hostname", "--no-hosts", "--build-context", "apt=" + filepath.Join(root, "images/apt")},
		options,
		[]string{"-t", tag, dir},
	)
}
