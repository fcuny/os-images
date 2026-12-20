# os-images

Working examples of image-based Linux systems: a read-only operating system checked by verity, atomic updates, and rollback. They go with the notes on [fcuny.net](https://fcuny.net/notes/).

There are two examples of the same idea: one built with [mkosi](https://github.com/systemd/mkosi), and one with [bootc](https://github.com/bootc-dev/bootc).

## What the mkosi image does

The image is Fedora 45 for arm64, built with mkosi v27.1.

- mkosi builds the operating system once, as a plain directory that keeps the package database (`mkosi.images/base`). The disk image and the extensions are built from it. The disk image drops the database, so a host has neither dnf nor rpm.
- The disk ships with an ESP, one `/usr` partition (erofs) and its verity hash partition. It has no root partition.
- The UKI's command line carries `usrhash=`, which mkosi adds. Its two halves are the partition UUIDs of `/usr` and of its verity data, so the UKI picks its own `/usr`.
- On first boot, systemd-repart in the initrd adds an empty second `/usr` slot and creates a btrfs root, which holds `/etc` and `/var`.
- `/etc` starts empty. systemd-tmpfiles links most of it back to a copy of the build's `/etc` inside `/usr/share/factory/etc`.
- `systemd-sysupdate` downloads a new `/usr` into the empty slot and a new UKI with 3 boot tries.
- A health gate (`demo-gate.service`) must pass before `boot-complete.target`. If it fails, the machine reboots. After 3 failed tries, systemd-boot goes back to the previous version.
- A boot that gets stuck also reboots. If the initrd or the system lands in emergency mode, `demo-stuck-boot-reboot.service` reboots after 30 seconds. It only runs while a version is being assessed (the boot entry has a counter), so a version already marked good can't reboot in a loop. systemd-boot already counted the try when it booted the version. Rebooting is what gives it the next one.
- System extensions add to the read-only `/usr` without a new image: `debug` (strace and tcpdump, signed) and `extra-modules` (Fedora's kernel-modules-extra). `demo-config` is a configuration extension for `/etc`. The image only merges signed system extensions at boot (`/usr/lib/systemd/sysext.conf.d/10-signed.conf`), and trusts the certificate mkosi installs in `/usr/lib/verity.d/`.
- A kernel panic reboots after 10 seconds (`panic=10`). A hardware watchdog (`RuntimeWatchdogSec=30s`) reboots a hung kernel or PID 1. The watchdog doesn't help with emergency mode, since PID 1 is still running there and keeps the watchdog fed.

Logins use SSH certificates: the image trusts a CA whose public key ships in `/usr/share/demo/` (`TrustedUserCAKeys`), so a machine needs no keys of its own. `scripts/mkosi/build` makes the CA and signs the demo key.

The `debian` profile builds the same image on Debian testing (forky), for the GCE example. It pins every package to one snapshot of snapshot.debian.org.

The layout follows systemd's [ParticleOS](https://github.com/systemd/particleos), without image signing.

## Layout

- `images/base/`: the bootc image, a `Containerfile` and the files it copies in (`rootfs/`).
- `examples/sealed-demo/`: the sealed bootc image, built on top of a published bootc image, with the public halves of the keys that sign it.
- `examples/mkosi/`: the mkosi configuration.
  - `mkosi.images/base/`: the operating system, as a directory. The disk image (`mkosi.conf`) and the extensions are built on top of it.
  - `mkosi.images/debug/`, `mkosi.images/extra-modules/`: system extensions.
  - `mkosi.images/demo-config/`: a configuration extension.
  - `mkosi.repart/`: partitions created at build time.
  - `mkosi.profiles/debian/`: the Debian variant.
  - `mkosi.extra/usr/lib/repart.d/`: partitions created at first boot.
  - `mkosi.extra/usr/lib/sysupdate.d/`: what an update downloads, and where it writes it.
  - `mkosi.initrd.conf/`: extra configuration for mkosi's default initrd.
  - `variants/broken-gate/`: an extra tree that makes the health gate fail, to test rollback.
- `scripts/`: build in a Linux VM, boot on the Mac, serve updates. `scripts/mkosi/` and `scripts/bootc/` hold what is specific to each kind of image.

## Requirements

- macOS on Apple silicon.
- [c2vm](https://github.com/fcuny/c2vm) 0.2 or later, for builds. Set `C2VM` if the right one isn't first on your `PATH`.
- qemu from Homebrew (`brew install qemu`), which ships the edk2 UEFI firmware.
- openssl, to make the demo key that signs the debug extension. `scripts/mkosi/build` makes it in `examples/mkosi/mkosi.key` the first time; it isn't committed.

The build runs in a c2vm VM, since mkosi needs Linux. The image boots on the Mac itself with qemu and Apple's hypervisor (`-accel hvf`). Booting inside c2vm would need nested virtualization, which only M3 and later chips have.

## Walkthrough

Start the build VM in one terminal and leave it running:

```sh
scripts/mkosi/workbench
```

Build two versions. The first build also builds mkosi's tools tree, which takes several minutes. Later builds take under a minute.

```sh
scripts/mkosi/build 1
scripts/mkosi/build 2
```

Serve updates in a second terminal, and publish version 2:

```sh
scripts/mkosi/serve
scripts/mkosi/publish 2
```

Boot version 1 from a fresh disk in a third terminal:

```sh
scripts/mkosi/vm-reset 1
scripts/vm-start
```

`scripts/vm-stop` powers off the VM, and `scripts/workbench-stop` stops the build VM.

Then update and reboot:

```sh
scripts/vm-wait
scripts/vm-ssh updatectl update
scripts/vm-ssh systemctl reboot
scripts/vm-wait
scripts/vm-ssh 'grep IMAGE_VERSION /usr/lib/os-release; bootctl list'
```

To watch a rollback, build a version whose health gate fails, publish it, and update to it:

```sh
scripts/mkosi/build 3 --extra-tree=/work/src/variants/broken-gate
scripts/mkosi/publish 3
scripts/vm-ssh updatectl update
scripts/vm-ssh systemctl reboot
```

The VM reboots three times by itself, marks version 3 bad (`demo_3+0-3.efi`), and comes back on version 2. The console is in `.state/vm/console.log`.

To try an extension, copy it into the VM and merge it:

```sh
scripts/vm-ssh 'mkdir -p /var/lib/extensions && cat > /var/lib/extensions/debug.raw' < .state/out/v1/debug.raw
scripts/vm-ssh 'systemd-sysext merge && strace -V'
```

The `extra-modules` extension merges, but `modprobe` doesn't find its modules: the module index comes from the base image, and merging doesn't rebuild it. `insmod` with the full path works. It's also unsigned, so with the image's policy it stops every extension from merging at boot.

To watch a stuck boot, publish an update whose UKI can't find its `/usr`. Renaming the `/usr` file gives the partition a UUID that doesn't match the UKI's `usrhash=`:

```sh
scripts/mkosi/publish 2
cd .state/updates
mv demo_2.usr-arm64.*.raw demo_2.usr-arm64.00000000000000000000000000000bad.raw
shasum -a 256 demo_* > SHA256SUMS
```

Then update and reboot as above. Each try waits for `/usr`, lands in emergency mode, and reboots 30 seconds later. After the third try, systemd-boot boots the previous version. It took about 4.5 minutes in our tests.

## On Google Cloud

The Debian variant boots on a C4A machine (Google Axion, arm64), and updates from a public Cloud Storage bucket. The scripts use this repository's project by default (`scripts/gce-env`):

| Variable | Default | What it is |
|---|---|---|
| `GCE_PROJECT` | `os-images-515517` | the project |
| `GCE_ZONE` | `us-west1-a` | a zone with C4A machines, or any zone for the amd64 image |
| `GCE_BUCKET` | `os-images-515517-images` | a private bucket for the image upload |
| `GCE_UPDATES_BUCKET` | none | a public bucket for the mkosi image's update files (Cloud Storage can't make one folder of a bucket public) |

Set them in your shell to use your own project:

```sh
export GCE_PROJECT=my-project GCE_ZONE=us-central1-b GCE_BUCKET=my-images GCE_UPDATES_BUCKET=my-updates
```

The image bucket is private, and deletes uploads after 7 days: a GCE image keeps its own copy once imported. To make one in another project:

```sh
gcloud storage buckets create gs://$GCE_BUCKET --project $GCE_PROJECT --location ${GCE_ZONE%-*} --uniform-bucket-level-access --public-access-prevention
echo '{"rule":[{"action":{"type":"Delete"},"condition":{"age":7}}]}' > lifecycle.json
gcloud storage buckets update gs://$GCE_BUCKET --lifecycle-file lifecycle.json
```

Then, with the workbench running:

```sh
scripts/mkosi/gce-build 1      # the Debian image, fetching updates from the public bucket
scripts/mkosi/gce-build 2
scripts/mkosi/gce-image 1      # upload it and create the image demo-1
scripts/mkosi/gce-updates 2    # publish version 2
scripts/mkosi/gce-vm 1         # start a c4a-standard-1 named demo, and print its IP
ssh -i .state/keys/id_ed25519 root@<IP> /usr/lib/systemd/systemd-sysupdate update
```

Debian testing has no `updatectl`, so call `systemd-sysupdate` directly. Delete the VM, the image and the buckets when you're done.

## The bootc image

The image is Debian testing (forky) for arm64 and amd64, built as a container image with podman, and installed and updated with bootc v1.17.5 on its composefs backend.

- Nobody publishes a Debian bootc base image, so the `Containerfile` builds one from `debian:forky`. Debian doesn't package bootc either: the first stage builds it from its git tag.
- An empty `/usr/lib/composefs/setup-root-conf.toml` marks the image for the composefs backend, and dracut adds bootc's module to the initramfs. The kernel and the initramfs live in `/usr/lib/modules/<version>/`, where bootc looks for them.
- `bootc install to-disk` makes a GPT disk with an ESP and an ext4 root with fs-verity. The root holds the composefs object store, and a writable `/etc` and `/var` for each deployment. The boot entry has no `root=`: the initramfs finds the root by its partition type.
- `/` is a read-only composefs mount, checked by fs-verity. `/root`, `/home`, `/srv`, `/mnt` and `/opt` are links into `/var`, since the image can't be written.
- An update pulls the changed layers from a registry, and stages a new deployment, which bootc writes to the ESP at shutdown. `/etc` is merged: local changes carry over to the new version.
- bootc needs podman on the host, to manage its image storage, even if nothing else runs containers.
- dpkg's database lives in the image, at `/usr/lib/sysimage/dpkg`, with a link from `/var/lib/dpkg`. In `/var`, which bootc only unpacks at install, it would describe the installed version after an update. In the image, `dpkg -l` lists what the booted version ships, read-only, and images built `FROM` this one can use `apt`.
- Automatic updates are off. bootc's preset enables `bootc-fetch-apply-updates.timer`, systemd applies presets on a host's first boot, and the image's own preset (`80-demo.preset`) disables it.
- Each host makes its own machine ID and SSH host keys on its first boot. Installing the packages made both in the image, so the build removes them and leaves `/etc/machine-id` as `uninitialized`.
- The same files build both architectures. The kernel package, the boot loader's name and the TPM libraries' directory follow the machine that builds, and `kargs.d` has one serial console file per architecture. The workbench only builds arm64, so amd64 images come from GitHub's runners.
- There's no automatic rollback. The composefs backend doesn't set up boot counting, so `bootc rollback` is the only way back.

The registry runs in the workbench and serves over plain HTTP. Its address is the workbench's IP, which is built into the image (`/etc/containers/registries.conf.d/50-demo-registry.conf`) and into the image name the host tracks. If the workbench comes back with another IP, rebuild and reinstall.

### bootc walkthrough

The workbench needs a kernel with fs-verity, EROFS, VFAT and GPT support. c2vm's default kernel doesn't have them yet ([fcuny/c2vm#116](https://github.com/fcuny/c2vm/pull/116)). Until it does, pass a kernel built by that PR's CI in `KERNEL` (the directory with `boot/kernel`):

```sh
KERNEL=path/to/arm64 scripts/bootc/workbench
```

Build version 1, install it on a fresh disk, and boot it. The first build compiles bootc, which takes about 6 minutes. A rebuild takes seconds.

```sh
scripts/bootc/build 1
scripts/bootc/install 1
scripts/bootc/vm-start
```

Each build is pushed as `:vN` and as `:latest`, and the installed host tracks `:latest`. Build version 2, then update and reboot:

```sh
scripts/vm-wait
scripts/bootc/build 2
scripts/vm-ssh bootc upgrade
scripts/vm-ssh systemctl reboot
scripts/vm-wait
scripts/vm-ssh 'cat /usr/lib/demo-version; bootc status'
```

Version 2 changes one layer of 170 bytes, and the update downloads about 15 KiB. To go back:

```sh
scripts/vm-ssh bootc rollback
scripts/vm-ssh systemctl reboot
```

`scripts/bootc/vm-stop` powers off the VM and keeps its disk. `scripts/workbench-stop` stops the workbench, and its registry goes with it.

### bootc on Google Cloud

The **bootc image** workflow builds a version on GitHub's arm64 and amd64 runners and publishes it to `ghcr.io/fcuny/os-images/debian-bootc` as `:vN` and `:latest`. Both names cover the two architectures, and a host pulls its own. Run it from the Actions tab, or:

```sh
gh workflow run bootc-image.yml -f version=1
```

The package takes its visibility from this public repository, so hosts pull it without credentials. With the workbench running:

```sh
scripts/bootc/gce-image 1   # install it on a disk, upload it and create the image bootc-demo-1
scripts/bootc/gce-vm 1      # start a c4a-standard-1 named bootc-demo, and print its IP
ssh -i .state/keys/id_ed25519 root@<IP> bootc upgrade
```

The host tracks `ghcr.io`'s `:latest`. GCE has no SMBIOS credentials, and the image runs no guest agent, so `bootc install` writes root's `authorized_keys` (`--root-ssh-authorized-keys`). Debian's cloud kernel has the driver for Google's virtual network card (gVNIC). Delete the VM and the image when you're done.

### The sealed image

`examples/sealed-demo/Containerfile` seals a published bootc image, following [bootc-sealed-images(7)](https://github.com/bootc-dev/bootc/blob/v1.17.5/docs/src/building/bootc-sealed-images.7.md). One UKI holds the kernel, the initramfs and a command line with the composefs digest of the image. The initramfs mounts the root only if its EROFS image has that digest, and fs-verity checks every file as it's read. The UKI and systemd-boot are signed, and on GCE the firmware trusts only `examples/sealed-demo/secureboot.crt`, so the machine boots this image and nothing else.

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

The **bootc test** workflow runs on pull requests (`scripts/bootc/test-sealed`). It builds, seals and installs the image on both architectures, with throwaway keys. On amd64 it then boots the disk in qemu with Secure Boot and a TPM, in 1 GB of memory, and checks that `/var` unlocks after a reboot and after an update, and that firmware with another key refuses the image. GitHub's arm64 runners have no KVM, so arm64 stops after the install. The compiled bootc is cached between runs, until its build steps or the Debian image change. The workflows that publish images always compile it.

#### Run it on GCE

These steps use your own keys, in a fork of this repository. The image trusts the certificate and the SSH CA committed under `examples/sealed-demo/`, so a fork has to replace them before it can boot or log in. You need the requirements above, the workbench running (`scripts/bootc/workbench`, which also makes `.state/keys/id_ed25519`), and a GCP project set up as in [On Google Cloud](#on-google-cloud). Point the scripts at your fork's registry:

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

- **Update files aren't signed.** The transfers set `Verify=no`. Signed `SHA256SUMS` and signed verity root hashes come with the secure boot note.
- **The UKI is large.** It weighs 107 MB: the kernel (18 MB), mkosi's default initrd (34 MB), and a second initrd with the kernel's modules, which is most of the rest. The base image also pulls in dracut, which never runs.
- **Fedora builds aren't pinned.** Packages come from the current Fedora 45 mirrors. With `Snapshot=`, mkosi can only pin Fedora to the release compose, without updates. The Debian profile is pinned: with a fixed `--seed` and `--source-date-epoch`, two builds gave identical `/usr`, verity and UKI files. The tools tree isn't pinned yet (`ToolsTreeSnapshot=`).
- **bootc images aren't signed.** The host pulls with `ostree-unverified-image:`, so nothing checks who built an update.
- **Old sealed images keep booting, and unlock `/var`.** Nothing revokes a signed UKI: the firmware boots every one the key ever signed, and the TPM accepts every PCR 11 value the PCR key signed, until the keys change.
- **A lost TPM loses `/var`.** It has no recovery key.
- **The hostname on GCE stays `localhost`.** systemd-imds reads it from the metadata server, but imports it in the initrd, which has neither the imds package nor networking here, and systemd-firstboot, which applies it, is turned off.

## License

The scripts and the configuration are licensed under LGPL-2.1-or-later, the same license as the ParticleOS files they build on. See [LICENSE](LICENSE).

## Credits

The partition layout, the transfer files, the tmpfiles links for `/etc` and the PAM move come from [ParticleOS](https://github.com/systemd/particleos), which is licensed under LGPL-2.1-or-later.

The base image and the extensions follow mkosi's guide, [Building system extensions with mkosi](https://github.com/systemd/mkosi/blob/v27.1/docs/sysext.md).

The bootc image follows bootc's [requirements for compatible images](https://github.com/bootc-dev/bootc/blob/main/docs/src/bootc-compatible-images.7.md), and [bootcrew](https://github.com/bootcrew/mono)'s Debian image, which showed that the composefs backend works on Debian.
