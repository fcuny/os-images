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

## License

The scripts and the configuration are licensed under LGPL-2.1-or-later, the same license as the ParticleOS files they build on. See [LICENSE](LICENSE).

## Credits

The partition layout, the transfer files, the tmpfiles links for `/etc` and the PAM move come from [ParticleOS](https://github.com/systemd/particleos), which is licensed under LGPL-2.1-or-later.

The mkosi image's base and extensions follow mkosi's guide, [Building system extensions with mkosi](https://github.com/systemd/mkosi/blob/v27.1/docs/sysext.md).

The bootc image follows bootc's [requirements for compatible images](https://github.com/bootc-dev/bootc/blob/main/docs/src/bootc-compatible-images.7.md), and [bootcrew](https://github.com/bootcrew/mono)'s Debian image, which showed that the composefs backend works on Debian.
