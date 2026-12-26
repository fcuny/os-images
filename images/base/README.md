# The bootc image

The image is Debian testing (forky) for arm64 and amd64, built as a container image with podman, and installed and updated with bootc on its composefs backend.

- Debian doesn't publish a bootc base image, so the `Containerfile` builds one from `debian:forky-slim`. Debian doesn't package bootc either: the first stages build it from its git tag, with the compiler of the official Rust image. The versions of all three are [pins](../../README.md#dependencies).
- The image has no docs, man pages or translations, only each package's copyright file: the slim image comes without them, and its dpkg settings skip them in every package installed later. apt doesn't install recommended packages (`90-no-recommends`), and dpkg leaves out podman's 36 MB test helper (`90-no-podman-testing`). Images built `FROM` this one inherit all three.
- An empty `/usr/lib/composefs/setup-root-conf.toml` marks the image for the composefs backend, and dracut adds bootc's module to the initramfs. The kernel and the initramfs live in `/usr/lib/modules/<version>/`, where bootc looks for them.
- `otary.toml` has two images of it. `base-bootable` is the one to install. `base` has no initramfs (`VARIANT=no-initramfs`) and doesn't boot by itself. It's only for [sealing](../../sealing/README.md), which builds its own initramfs: a sealed host would download the base's for nothing.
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

## Walkthrough

Check the [requirements](../../scripts/README.md#requirements) first. Run every command from the top of the repository.

Start the build VM in one terminal and leave it running:

```sh
scripts/bootc/workbench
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

## On Google Cloud

The **bootc image** workflow builds a version on GitHub's arm64 and amd64 runners and publishes it to `ghcr.io/fcuny/os-images/debian-bootc` as `:vN` and `:latest`. Both cover the two architectures, and a host pulls its own. Run it from the Actions tab, or:

```sh
gh workflow run bootc-image.yml -f version=1
```

The package takes its visibility from this public repository, so hosts pull it without credentials. Set up a project as in [On Google Cloud](../../scripts/README.md#on-google-cloud). Then, with the workbench running:

```sh
scripts/bootc/gce-image 1   # install it on a disk, upload it and create the image bootc-demo-1
scripts/bootc/gce-vm 1      # start a c4a-standard-1 named bootc-demo, and print its IP
ssh -i .state/keys/id_ed25519 root@<IP> bootc upgrade
```

The host tracks `ghcr.io`'s `:latest`. GCE has no SMBIOS credentials, and the image runs no guest agent, so `bootc install` writes root's `authorized_keys` (`--root-ssh-authorized-keys`). Debian's cloud kernel has the driver for Google's virtual network card (gVNIC). Delete the VM and the image when you're done.

## Tests

The **bootc test** workflow runs on pull requests and on `main` (`scripts/bootc/test-sealed`), for the images that a change affects: `otary plan` decides. It builds this image, then [seals](../../sealing/README.md) and installs the [demo](../../examples/sealed-demo/README.md) and the [blog image](../blog/README.md) built on it, with throwaway keys. On amd64 it then boots the disk in qemu with Secure Boot and a TPM, in 1 GB of memory, and checks that `/var` unlocks after a reboot and after an update, and that firmware with another key refuses the image. GitHub's arm64 runners have no KVM, so arm64 stops after the install. The compiled bootc is cached between runs, until its build steps or its pins change. The workflows that publish images always compile it.

## Not done yet

- **bootc images aren't signed.** The host pulls with `ostree-unverified-image:`, so nothing checks who built an update.
