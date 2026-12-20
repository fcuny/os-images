# The sealed image

`examples/sealed-demo/Containerfile` seals a published [bootc image](../../images/base/README.md), following [bootc-sealed-images(7)](https://github.com/bootc-dev/bootc/blob/v1.17.5/docs/src/building/bootc-sealed-images.7.md). One UKI holds the kernel, the initramfs and a command line with the composefs digest of the image. The initramfs mounts the root only if its EROFS image has that digest, and fs-verity checks every file as it's read. The UKI and systemd-boot are signed, and on GCE the firmware trusts only `examples/sealed-demo/secureboot.crt`, so the machine boots this image and nothing else.

The digest covers the image, not the host's state, so the image keeps no state it doesn't check:

- `/etc` is transient (`setup-root-conf.toml`): every boot starts it from the image's copy, under a tmpfs overlay. The root stays read-only (`ro`). `/etc/machine-id` is empty, so a boot isn't a first boot each time, and `systemd.machine_id=firmware` takes the machine ID from the VM's UUID.
- `/var` is a LUKS2 volume that `systemd-repart` makes on the first boot, in the disk's free space (`repart.d/50-var.conf`). Its only key is in the TPM, which releases it when PCR 7 (Secure Boot state and keys) and PCR 12 (extra kernel command lines) are as they were at the first boot, and PCR 11 matches values the PCR key signed. There's no recovery key.
- sshd accepts certificates from the demo's SSH CA (`TrustedUserCAKeys`), since root's `authorized_keys` would be on `/var`. Its host key is on `/var`, so the machine can prove who it is only when the TPM unlocks it.

How the image is built:

- The kernel arguments come from `kargs.d` alone, since the command line is inside the UKI. `bootc install` adds nothing to it.
- `systemd-tpm` measures the boot phases into PCR 11. The initramfs gets the TPM driver, the TPM libraries and `systemd-tpm2-generator` (`20-tpm.conf`): without the generator, the phase is measured before the driver loads, and silently skipped.
- ukify predicts PCR 11 at the end of the initramfs and signs the value with the PCR key. A new image gets a new signature, so it still unlocks `/var`.
- `bootc install` checks the UKI's digest against what it installs, and stops if they differ.

The **bootc sealed image** workflow seals a version of the bootc image and publishes it to `ghcr.io/fcuny/os-images/debian-bootc-sealed`. It runs in the `secureboot` environment, which holds the two keys (`SECUREBOOT_KEY`, `PCR_SIGNING_KEY`) and waits for a reviewer's approval. `base` picks the bootc image to seal, when it isn't the same version.

The tests are described with [the bootc image](../../images/base/README.md#tests).

## Run it on GCE

These steps use your own keys, in a fork of this repository. The image trusts the certificate and the SSH CA committed under `examples/sealed-demo/`, so a fork has to replace them before it can boot or log in. Run every command from the top of the repository. You need the [requirements](../../scripts/README.md#requirements), the workbench running (`scripts/bootc/workbench`, which also makes `.state/keys/id_ed25519`), and a GCP project set up as in [On Google Cloud](../../scripts/README.md#on-google-cloud). Point the scripts at your fork's registry:

```sh
export BOOTC_REGISTRY=ghcr.io/<you>/os-images
```

**1. Make the keys.** The Secure Boot key signs what the firmware runs, and the PCR key signs the PCR 11 values that unlock `/var`. Their private halves stay in `.state/`, which isn't committed. The firmware doesn't check a certificate's expiry, so the dates don't matter.

```sh
mkdir -p .state/secureboot
openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=my sealed image Secure Boot key" \
    -keyout .state/secureboot/sealed.key -out examples/sealed-demo/secureboot.crt
openssl genrsa -out .state/secureboot/pcr.key 2048
openssl rsa -in .state/secureboot/pcr.key -pubout -out examples/sealed-demo/pcr-signing.pem
chmod 600 .state/secureboot/*.key
```

Logins use an SSH certificate. Make a CA, give the login key a certificate for root, and ship the CA's public key in the image. `scripts/mkosi/build` makes the same CA for the mkosi image, and the first line keeps it if it exists:

```sh
[ -f .state/keys/ssh-user-ca ] || ssh-keygen -t ed25519 -N '' -C os-images-demo-ca -f .state/keys/ssh-user-ca
ssh-keygen -s .state/keys/ssh-user-ca -I os-images-demo -n root -V +52w .state/keys/id_ed25519.pub
cp .state/keys/ssh-user-ca.pub examples/sealed-demo/rootfs/usr/share/demo/ssh-user-ca.pub
```

Commit the three public files and push them to `main`.

**2. Make the environment.** The workflow only runs from `main`, and waits for your approval:

```sh
repo=$(gh repo view --json nameWithOwner -q .nameWithOwner)
gh api -X PUT repos/$repo/environments/secureboot --input - <<EOF
{"reviewers":[{"type":"User","id":$(gh api user -q .id)}],"prevent_self_review":false,"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}
EOF
gh api -X POST repos/$repo/environments/secureboot/deployment-branch-policies -f name=main -f type=branch
gh secret set SECUREBOOT_KEY --env secureboot < .state/secureboot/sealed.key
gh secret set PCR_SIGNING_KEY --env secureboot < .state/secureboot/pcr.key
```

**3. Build, install and boot.** A fork has no bootc image yet, so build one first. Approve the sealed run in the Actions tab when it asks.

```sh
gh workflow run bootc-image.yml -f version=1
gh workflow run bootc-sealed-image.yml -f version=1
SEALED=1 scripts/bootc/gce-image 1   # the image bootc-sealed-1, with your certificate as PK, KEK and db
SEALED=1 scripts/bootc/gce-vm 1      # a c4a-standard-1 named bootc-sealed, with Secure Boot on, on a 20G disk
```

For an x86 machine, add `ARCH=amd64`. It boots an e2-micro, which fits GCP's free tier in `us-west1`, `us-central1` and `us-east1`. The disk comes from the sealed image workflow, which keeps it for 7 days, so this needs `gh` and no workbench:

```sh
SEALED=1 ARCH=amd64 scripts/bootc/gce-image 1   # the image bootc-sealed-1-amd64
SEALED=1 ARCH=amd64 scripts/bootc/gce-vm 1      # an e2-micro named bootc-sealed-amd64
```

**4. Check it.** ssh finds the certificate next to the key:

```sh
ssh -i .state/keys/id_ed25519 root@<IP>
bootctl status | grep -E 'Secure Boot|Measured UKI'
systemd-analyze pcrs 7 11 12
/usr/lib/systemd/systemd-pcrlock log | grep phase   # enter-initrd, leave-initrd, sysinit, ready
systemd-cryptenroll /dev/disk/by-partlabel/var     # one slot: tpm2
findmnt /var                                        # /dev/mapper/var
```

**5. Break it.** Turn Secure Boot off and boot. The firmware runs the image, but the TPM refuses `/var`'s key, and the boot stops in emergency mode:

```sh
. scripts/gce-env
gcloud compute instances stop bootc-sealed --project $GCE_PROJECT --zone $GCE_ZONE
gcloud compute instances update bootc-sealed --project $GCE_PROJECT --zone $GCE_ZONE --no-shielded-secure-boot
gcloud compute instances start bootc-sealed --project $GCE_PROJECT --zone $GCE_ZONE
gcloud compute instances get-serial-port-output bootc-sealed --project $GCE_PROJECT --zone $GCE_ZONE | grep -E 'secureboot:|var.mount'
```

Turn it back on with `--shielded-secure-boot`, and `/var` unlocks again. Or boot a copy of the disk on a second VM, whose TPM can't open it:

```sh
gcloud compute disks create bootc-sealed-copy --project $GCE_PROJECT --zone $GCE_ZONE --source-disk bootc-sealed --type hyperdisk-balanced
gcloud compute instances create bootc-sealed-other --project $GCE_PROJECT --zone $GCE_ZONE --machine-type c4a-standard-1 \
    --disk name=bootc-sealed-copy,boot=yes,auto-delete=yes --network-interface nic-type=GVNIC \
    --shielded-secure-boot --shielded-vtpm --shielded-integrity-monitoring
```

A refused boot leaves nothing in the journal: it lives on the `/var` that didn't open. The serial console shows that `/var` didn't mount, but not why. To see the TPM's answer there, build a test image with `kargs = ["systemd.journald.forward_to_console=1"]` in `examples/sealed-demo/rootfs/usr/lib/bootc/kargs.d/`.

**6. Clean up.** A VM whose firmware refuses its boot program resets in a loop, and keeps running and billing until you stop it.

```sh
gcloud compute instances delete bootc-sealed bootc-sealed-other --project $GCE_PROJECT --zone $GCE_ZONE
gcloud compute images delete bootc-sealed-1 --project $GCE_PROJECT
```

The uploaded tarball expires from the bucket after 7 days.

## Not done yet

- **Old sealed images keep booting, and unlock `/var`.** Nothing revokes a signed UKI: the firmware boots every one the key ever signed, and the TPM accepts every PCR 11 value the PCR key signed, until the keys change.
- **A lost TPM loses `/var`.** It has no recovery key.
