# The mkosi image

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

- `mkosi.images/base/`: the operating system, as a directory. The disk image (`mkosi.conf`) and the extensions are built on top of it.
- `mkosi.images/debug/`, `mkosi.images/extra-modules/`: system extensions.
- `mkosi.images/demo-config/`: a configuration extension.
- `mkosi.repart/`: partitions created at build time.
- `mkosi.profiles/debian/`: the Debian variant.
- `mkosi.extra/usr/lib/repart.d/`: partitions created at first boot.
- `mkosi.extra/usr/lib/sysupdate.d/`: what an update downloads, and where it writes it.
- `mkosi.initrd.conf/`: extra configuration for mkosi's default initrd.
- `variants/broken-gate/`: an extra tree that makes the health gate fail, to test rollback.

## Walkthrough

Check the [requirements](../../scripts/README.md#requirements) first. Run every command from the top of the repository.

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

The Debian variant boots on a C4A machine (Google Axion, arm64), and updates from a public Cloud Storage bucket.

Set up a project as in [On Google Cloud](../../scripts/README.md#on-google-cloud), with a public bucket in `GCE_UPDATES_BUCKET`. Then, with the workbench running:

```sh
scripts/mkosi/gce-build 1      # the Debian image, fetching updates from the public bucket
scripts/mkosi/gce-build 2
scripts/mkosi/gce-image 1      # upload it and create the image demo-1
scripts/mkosi/gce-updates 2    # publish version 2
scripts/mkosi/gce-vm 1         # start a c4a-standard-1 named demo, and print its IP
ssh -i .state/keys/id_ed25519 root@<IP> /usr/lib/systemd/systemd-sysupdate update
```

Debian testing has no `updatectl`, so call `systemd-sysupdate` directly. Delete the VM, the image and the buckets when you're done.

## Not done yet

- **Update files aren't signed.** The transfers set `Verify=no`. Signed `SHA256SUMS` and signed verity root hashes come with the secure boot note.
- **The UKI is large.** It weighs 107 MB: the kernel (18 MB), mkosi's default initrd (34 MB), and a second initrd with the kernel's modules, which is most of the rest. The base image also pulls in dracut, which never runs.
- **Fedora builds aren't pinned.** Packages come from the current Fedora 45 mirrors. With `Snapshot=`, mkosi can only pin Fedora to the release compose, without updates. The Debian profile is pinned: with a fixed `--seed` and `--source-date-epoch`, two builds gave identical `/usr`, verity and UKI files. The tools tree isn't pinned yet (`ToolsTreeSnapshot=`).
- **The hostname on GCE stays `localhost`.** systemd-imds reads it from the metadata server, but imports it in the initrd, which has neither the imds package nor networking here, and systemd-firstboot, which applies it, is turned off.
