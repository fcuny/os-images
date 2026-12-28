// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"path/filepath"
	"slices"
)

// sealArgs are podman's arguments to seal image, a bootc image without an initramfs of its own, as tag
// (sealing/Containerfile). keys is the directory with the public halves of the two private keys,
// secureboot.crt and pcr-signing.pem. podman also gets the options.
func sealArgs(root, image, keys, tag, securebootKey, pcrKey string, options []string) []string {
	return buildArgs(root, filepath.Join(root, "sealing"), tag, slices.Concat(options, []string{
		"--build-arg", "BASE=" + image,
		"--build-context", "keys=" + keys,
		"--secret", "id=secureboot_key,src=" + securebootKey,
		"--secret", "id=pcr_key,src=" + pcrKey,
	}))
}
