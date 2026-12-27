# os-images

Image-based Linux systems: a read-only operating system checked by verity, atomic updates, and rollback. They go with the notes on [fcuny.net](https://fcuny.net/notes/).

`images/` holds the images in use, and `examples/` the ones that show how something works.

| Directory | What it is | Runs on |
| --- | --- | --- |
| [`images/base`](images/base/README.md) | Debian testing as a [bootc](https://github.com/bootc-dev/bootc) image, which the sealed ones build on | arm64, amd64 |
| [`images/blog`](images/blog/README.md) | A sealed web server with Caddy, a read-only `/etc` and no sshd (not published yet) | amd64 |
| [`examples/sealed-demo`](examples/sealed-demo/README.md) | The bootc image, sealed: Secure Boot with its own keys, a signed UKI, and a `/var` only the machine's TPM can open | arm64, amd64 |
| [`examples/mkosi`](examples/mkosi/README.md) | Fedora or Debian built with [mkosi](https://github.com/systemd/mkosi): two `/usr` slots, automatic rollback, and system extensions | arm64 |
| [`sealing`](sealing/README.md) | What turns a bootc image into a sealed one | |
| [`scripts`](scripts/README.md) | The scripts that build and boot them, and what they need | macOS on Apple silicon |

To try one on a Mac, check the [requirements](scripts/README.md#requirements), then follow the walkthrough for [bootc](images/base/README.md#walkthrough) or [mkosi](examples/mkosi/README.md#walkthrough). The sealed image [runs on Google Cloud](examples/sealed-demo/README.md#run-it-on-gce).

GitHub Actions publishes the bootc images, for both architectures:

- `ghcr.io/fcuny/os-images/debian-bootc`
- `ghcr.io/fcuny/os-images/debian-bootc-sealed`

## Dependencies

Each file in `pins/` names one dependency and its exact version: a commit, a digest, a checksum or a date. [otary](https://github.com/fcuny/otary) gives those values to the builds, as `otary.toml` says, and builds only the images that changed. The Containerfiles have no versions of their own, so build them with `otary build`, on Linux:

```sh
otary pin list               # the pins, and what uses them
otary plan --since main      # what your change means for the images and their tests
otary build base-bootable    # build an image, and the ones below it
```

[Renovate](https://docs.renovatebot.com) can update the pins (`renovate.json`), once its GitHub app is installed on this repository. Each update is a pull request, which runs the tests that it affects.

**Debian's packages** in the bootc images come from [snapshot.debian.org](https://snapshot.debian.org), as they were on the date in `pins/debian-packages.json` (`scripts/bootc/apt-install`). So an image gets its security updates only with a new date. Renovate proposes one every Monday, together with the newest `debian:forky-slim`. It changes every image, and compiles bootc again. For an urgent fix, change the date yourself. The machines keep Debian's normal apt sources.

Not pinned yet:

- **What the tests run on.** qemu, its firmware and podman are GitHub's and Ubuntu's current ones.
- **The mkosi example.** The date of its Debian packages is in its own config, and nothing updates it. Its Fedora packages are the current ones.
- **The workbench.** Its Fedora image and packages are the current ones.
- **otary itself** is pinned to a commit in `.github/actions/otary`, but nothing updates it.

## What is in an image

The workflows that publish images also write the SBOM (software bill of materials) of each one, and sign it. It has:

- Debian's packages, and the Rust crates that bootc is made of (`cargo auditable`)
- the pins of the build, such as the commit of bootc

GitHub keeps the signed copy. This checks the signature, and writes the SBOM:

```sh
gh attestation verify oci://ghcr.io/fcuny/os-images/debian-bootc:vN-arm64 --repo fcuny/os-images \
    --signer-workflow fcuny/os-images/.github/workflows/bootc-sbom.yml \
    --predicate-type https://spdx.dev/Document/v2.3 --format json |
    jq '.[0].verificationResult.statement.predicate' > sbom.spdx.json
```

- **Use the name of one architecture,** such as `:vN-arm64`. `:vN` and `:latest` name both, and have no SBOM of their own.
- **The signature is on the SBOM,** and says which image it describes. The hosts don't check it.
- **For known vulnerabilities,** use `grype sbom:sbom.spdx.json --distro debian:14`. Without `--distro`, it reports the ones of every Debian release.
- **An image from before this has none.**

To write one yourself, use `otary sbom base-bootable --image IMAGE`, on the commit that the image comes from.

## License

The scripts and the configuration are licensed under LGPL-2.1-or-later, the same license as the ParticleOS files they build on. See [LICENSE](LICENSE).

## Credits

The partition layout, the transfer files, the tmpfiles links for `/etc` and the PAM move come from [ParticleOS](https://github.com/systemd/particleos), which is licensed under LGPL-2.1-or-later.

The mkosi image's base and extensions follow mkosi's guide, [Building system extensions with mkosi](https://github.com/systemd/mkosi/blob/v27.1/docs/sysext.md).

The bootc image follows bootc's [requirements for compatible images](https://github.com/bootc-dev/bootc/blob/main/docs/src/bootc-compatible-images.7.md), and [bootcrew](https://github.com/bootcrew/mono)'s Debian image, which showed that the composefs backend works on Debian.
