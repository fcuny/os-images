// SPDX-License-Identifier: LGPL-2.1-or-later

// Command repart-var makes /var on the machine's own disk (repart.d/50-var.conf), and binds its key to this
// machine's TPM. It runs in the sealed images, as the command of systemd-repart.service.
package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"fcuny.net/os-images/internal/run"
)

func main() {
	run.Main("repart-var", func(ctx context.Context, args []string) error {
		if len(args) != 0 {
			return run.UsageError("repart-var")
		}
		return repart(ctx, run.Command, os.Stdout)
	})
}

func repart(ctx context.Context, command run.Func, stdout io.Writer) error {
	// / is a composefs mount, backed by no block device, so systemd-repart can't find the root disk by
	// itself. /sysroot is the root partition's own mount.
	partition, err := output(ctx, command, "findmnt", "-fno", "SOURCE", "/sysroot")
	if err != nil {
		return err
	}
	disk, err := output(ctx, command, "lsblk", "-no", "PKNAME", partition)
	if err != nil {
		return err
	}
	// The key unseals only when the PCRs match:
	// - PCR 7, the Secure Boot state and keys, as it is now: Secure Boot off or other keys keep /var locked.
	// - PCR 12, as it is now: only systemd's separator. An extra kernel command line from SMBIOS or an addon
	//   would change it.
	// - PCR 11, through a policy: any UKI whose PCR 11 values our PCR key signed, so a new image still
	//   unlocks /var. systemd-stub passes the key's public half from the UKI, and the initramfs copies it
	//   to /run.
	return command(ctx, stdout, "systemd-repart", "--dry-run=no", "--tpm2-device=auto", "--tpm2-pcrs=7+12",
		"--tpm2-public-key=/run/systemd/tpm2-pcr-public-key.pem", "--tpm2-public-key-pcrs=11", "/dev/"+disk)
}

// output is what the program prints, which can't be nothing.
func output(ctx context.Context, command run.Func, name string, args ...string) (string, error) {
	var out bytes.Buffer
	if err := command(ctx, &out, name, args...); err != nil {
		return "", err
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", errors.New(name + " doesn't find the root disk")
	}
	return text, nil
}
