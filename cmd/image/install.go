// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"fcuny.net/os-images/internal/run"
)

const diskSize = 10 << 30

// install installs a bootc image, from root's podman storage, on a new disk image. The host tracks target. It
// needs root.
func install(ctx context.Context, command run.Func, stdout io.Writer, image, target, disk string) error {
	disk, err := filepath.Abs(disk)
	if err != nil {
		return err
	}
	if err := os.Remove(disk); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(disk, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := errors.Join(file.Truncate(diskSize), file.Close()); err != nil {
		return err
	}
	return command(ctx, stdout, "podman", installArgs(image, target, disk)...)
}

// installArgs are podman's arguments to run the image's own bootc. It needs the host's devices, udev and
// container storage, and runs some steps in PID 1's mount namespace.
func installArgs(image, target, disk string) []string {
	return []string{
		"run", "--rm", "--privileged", "--pid=host", "--ipc=host", "--security-opt", "label=disable",
		"-v", "/dev:/dev", "-v", "/run/udev:/run/udev", "-v", "/var/lib/containers:/var/lib/containers",
		"-v", filepath.Dir(disk) + ":/data",
		image, "bootc", "install", "to-disk", "--via-loopback", "/data/" + filepath.Base(disk), "--wipe",
		"--bootloader", "systemd", "--generic-image", "--target-imgref", target,
	}
}
