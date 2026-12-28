// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"fcuny.net/os-images/internal/repo"
	"fcuny.net/os-images/internal/run"
)

// image makes the GCE image blog-VERSION, for amd64, from the disk that the bootc sealed image workflow
// installed for the blog image. Its firmware trusts only images/blog/secureboot.crt (as its PK, KEK and db).
// DISK_TAR and CERT use another disk and certificate, such as the ones the bootc test workflow keeps.
func image(ctx context.Context, command run.Func, stdout io.Writer, c config, version string) error {
	root, err := repo.Root()
	if err != nil {
		return err
	}
	out := filepath.Join(root, ".state/out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	name := "blog-" + version

	// GCE takes the firmware's keys from the image, as DER certificates.
	der := filepath.Join(out, "secureboot.der")
	if err := writeDER(cmp.Or(os.Getenv("CERT"), filepath.Join(root, "images/blog/secureboot.crt")), der); err != nil {
		return err
	}

	tar := os.Getenv("DISK_TAR")
	if tar == "" {
		dir := filepath.Join(out, name+"-amd64")
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		registry := cmp.Or(os.Getenv("BOOTC_REGISTRY"), "ghcr.io/fcuny/os-images")
		if err := command(ctx, stdout, "gh", "run", "download",
			"--repo", strings.TrimPrefix(registry, "ghcr.io/"), "--name", name+"-amd64", "--dir", dir); err != nil {
			return err
		}
		tar = filepath.Join(dir, "disk.tar.gz")
	}

	upload := fmt.Sprintf("gs://%s/images/%s.gce.tar.gz", c.bucket, name)
	if err := command(ctx, stdout, "gcloud", "storage", "cp", tar, upload, "--project", c.project); err != nil {
		return err
	}
	return command(ctx, stdout, "gcloud", "compute", "images", "create", name, "--project", c.project,
		"--source-uri", upload, "--architecture", "X86_64", "--guest-os-features", "UEFI_COMPATIBLE,GVNIC",
		"--storage-location", c.region(),
		"--platform-key-file", der, "--key-exchange-key-file", der, "--signature-database-file", der)
}

// writeDER writes the certificate in the PEM file from as DER, to the file to.
func writeDER(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return fmt.Errorf("%s: no PEM certificate", from)
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	return os.WriteFile(to, block.Bytes, 0o644)
}
