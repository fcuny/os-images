# The bootc image

The image is Debian testing (forky) for arm64 and amd64, built as a container image with podman, and installed and updated with bootc on its composefs backend.

- Debian doesn't publish a bootc base image, so the `Containerfile` builds one from `debian:forky-slim`. Debian doesn't package bootc either: the first stages build it from its git tag, with the compiler of the official Rust image. The versions of all three are [pins](../../README.md#dependencies).
- The image has no docs, man pages or translations, only each package's copyright file: the slim image comes without them, and its dpkg settings skip them in every package installed later. apt doesn't install recommended packages (`90-no-recommends`), and dpkg leaves out podman's 36 MB test helper (`90-no-podman-testing`). Images built `FROM` this one inherit all three.
- An empty `/usr/lib/composefs/setup-root-conf.toml` marks the image for the composefs backend, and dracut adds bootc's module to the initramfs. The kernel and the initramfs live in `/usr/lib/modules/<version>/`, where bootc looks for them.
- There are two variants of it. The default is the one to install. `VARIANT=no-initramfs` has no initramfs and doesn't boot by itself. It's only for [sealing](../../sealing/README.md), which builds its own initramfs: a sealed host would download the base's for nothing.
- `bootc install to-disk` makes a GPT disk with an ESP and an ext4 root with fs-verity. The root holds the composefs object store, and a writable `/etc` and `/var` for each deployment. The boot entry has no `root=`: the initramfs finds the root by its partition type.
- `/` is a read-only composefs mount, checked by fs-verity. `/root`, `/home`, `/srv`, `/mnt` and `/opt` are links into `/var`, since the image can't be written.
- An update pulls the changed layers from a registry, and stages a new deployment, which bootc writes to the ESP at shutdown. `/etc` is merged: local changes carry over to the new version.
- bootc needs podman on the host, to manage its image storage, even if nothing else runs containers.
- dpkg's database lives in the image, at `/usr/lib/sysimage/dpkg`, with a link from `/var/lib/dpkg`. In `/var`, which bootc only unpacks at install, it would describe the installed version after an update. In the image, `dpkg -l` lists what the booted version ships, read-only, and images built `FROM` this one can use `apt`.
- Automatic updates are off. bootc's preset enables `bootc-fetch-apply-updates.timer`, systemd applies presets on a host's first boot, and the image's own preset (`80-demo.preset`) disables it. It also disables `apt-daily.timer` and `apt-daily-upgrade.timer`, since packages only change with the image.
- Each host makes its own machine ID and SSH host keys on its first boot. Installing the packages made both in the image, so the build removes them and leaves `/etc/machine-id` as `uninitialized`.
- The same files build both architectures. The kernel package, the boot loader's name and the TPM libraries' directory follow the machine that builds, and `kargs.d` has one serial console file per architecture.
- There's no automatic rollback. The composefs backend doesn't set up boot counting, so `bootc rollback` is the only way back.

## Publishing

The **bootc image** workflow builds a version on GitHub's arm64 and amd64 runners and publishes it to `ghcr.io/fcuny/os-images/debian-bootc` as `:vN` and `:latest`. Both cover the two architectures, and a host pulls its own. Run it from the Actions tab, or:

```sh
gh workflow run bootc-image.yml -f version=1
```

The package takes its visibility from this public repository, so hosts pull it without credentials.

## Tests

The **bootc test** workflow runs on pull requests and on `main` ([`cmd/test-sealed`](../../cmd/test-sealed/main.go)), when a file that the images or their tests use changes. It builds this image, then [seals](../../sealing/README.md) and installs the [blog image](../blog/README.md) built on it, with throwaway keys. It then boots the disk in qemu with Secure Boot and a TPM, in 1 GB of memory, and checks that `/var` unlocks after a reboot and after an update, and that firmware with another key refuses the image. GitHub's arm64 runners have no KVM, so on arm64 it only builds this image, which runs bootc's lints: nothing boots the arm64 image. The compiled bootc is cached between runs, until its build steps or their versions change. The workflows that publish images always compile it.

To run the test yourself, use Linux on an amd64 machine with KVM, podman, Go, and the packages that the [workflow](../../.github/workflows/bootc-test.yml) installs:

```sh
go build -o /tmp/test-sealed ./cmd/test-sealed
sudo env PATH="$PATH" /tmp/test-sealed OUT
```

## Not done yet

- **bootc images aren't signed.** The host pulls with `ostree-unverified-image:`, so nothing checks who built an update.
