// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"fcuny.net/os-images/internal/run"
)

// Renovate updates it (renovate.json).
const syft = "ghcr.io/anchore/syft:v1.58.0@sha256:1be4f32a53fdf0e20751603b88a26853044648089a017cc5cad7f5778a9fda03"

// sbom writes the SBOM (software bill of materials) of an image that podman has, in SPDX. Syft runs without a
// network.
func sbom(ctx context.Context, command run.Func, stdout io.Writer, image string) error {
	dir, err := os.MkdirTemp("", "sbom-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	archive := filepath.Join(dir, "image.tar")
	if err := command(ctx, os.Stderr, "podman", "save", "-q", "--format", "oci-archive", "-o", archive, image); err != nil {
		return err
	}
	return command(ctx, stdout, "podman", syftArgs(archive, image)...)
}

// syftArgs are podman's arguments to run Syft on the archive of an image. SELinux would keep the container
// from reading it. The SBOM has the kernel, but not each of its modules: there are more than a thousand, and
// GitHub signs at most 16 MB.
func syftArgs(archive, image string) []string {
	return []string{
		"run", "--rm", "--network", "none", "--security-opt", "label=disable",
		"-v", archive + ":/image.tar:ro", "-e", "SYFT_LINUX_KERNEL_CATALOG_MODULES=false", syft,
		"scan", "oci-archive:/image.tar", "--quiet", "--output", "spdx-json@2.3", "--source-name", image,
	}
}
