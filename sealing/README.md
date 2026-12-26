# Sealing a bootc image

`sealing/Containerfile` seals a [bootc image](../images/base/README.md), following [bootc-sealed-images(7)](https://github.com/bootc-dev/bootc/blob/v1.17.5/docs/src/building/bootc-sealed-images.7.md). One UKI holds the kernel, the initramfs and a command line with the composefs digest of the image. The initramfs mounts the root only if its EROFS image has that digest, and fs-verity checks every file as it's read. The UKI and systemd-boot are signed, so a machine whose firmware trusts only that key boots this image and nothing else.

`otary build` makes the image to seal, such as `demo-unsealed`, and `scripts/bootc/seal` seals it. The directory of the image, such as [`examples/sealed-demo`](../examples/sealed-demo/README.md), holds the public halves of its two keys: `secureboot.crt`, for what the firmware boots, and `pcr-signing.pem`, for the boot measurements that unlock `/var`.

The digest covers the image, not the host's state, so a sealed image keeps no state it doesn't check:

- The root stays read-only (`ro`). The image says how `/etc` is mounted, in `setup-root-conf.toml`, and it must not keep the host's changes. `/etc/machine-id` is empty, so a boot isn't a first boot each time, and `systemd.machine_id=firmware` takes the machine ID from the VM's UUID.
- `/var` is a LUKS2 volume that `systemd-repart` makes on the first boot, in the disk's free space (`repart.d/50-var.conf`). Its only key is in the TPM, which releases it when PCR 7 (Secure Boot state and keys) and PCR 12 (extra kernel command lines) are as they were at the first boot, and PCR 11 matches values the PCR key signed. There's no recovery key.

How the image is built:

- The kernel arguments come from `kargs.d` alone, since the command line is inside the UKI. `bootc install` adds nothing to it.
- `systemd-tpm` measures the boot phases into PCR 11. The initramfs gets the TPM driver, the TPM libraries and `systemd-tpm2-generator` (`20-tpm.conf`): without the generator, the phase is measured before the driver loads, and silently skipped.
- ukify predicts PCR 11 at the end of the initramfs and signs the value with the PCR key. A new image gets a new signature, so it still unlocks `/var`.
- The kernel and the initramfs are only in the UKI. A side stage builds the initramfs, so sealing adds no layer with a second copy. The images are built on `base`, which has no initramfs, for the same reason. The base's `vmlinuz` is deleted before the digest is computed, but a host still downloads it with the base's packages.
- `bootc install` checks the UKI's digest against what it installs, and stops if they differ.

## Not done yet

- **Old sealed images keep booting, and unlock `/var`.** Nothing revokes a signed UKI: the firmware boots every one the key ever signed, and the TPM accepts every PCR 11 value the PCR key signed, until the keys change.
- **A lost TPM loses `/var`.** It has no recovery key.
