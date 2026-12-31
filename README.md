# os-images

Image-based Linux systems: a read-only operating system checked by verity, atomic updates, and rollback. They go with the notes on [fcuny.net](https://fcuny.net/notes/).

| Directory | What it is | Runs on |
| --- | --- | --- |
| [`images/base`](images/base/README.md) | Debian testing as a [bootc](https://github.com/bootc-dev/bootc) image, which the blog builds on | arm64, amd64 |
| [`images/blog`](images/blog/README.md) | A sealed web server with Caddy, a read-only `/etc` and no sshd | amd64 |
| [`sealing`](sealing/README.md) | What turns a bootc image into a sealed one: Secure Boot with its own keys, a signed UKI, and a `/var` only the machine's TPM can open | |
| `cmd` | The commands that build the images (`image`, `site-image`), list their known vulnerabilities (`image-vuln`), run the blog on Google Cloud (`gce`), run in the images (`blog-update`, `blog-status`, `repart-var`), and test them (`test-sealed`), in Go. Each one's `main.go` says what it does | Linux; `gce` and `image-vuln` also macOS |

The blog [runs on Google Cloud](images/blog/README.md#run-it-on-gce).

GitHub Actions publishes both images:

- `ghcr.io/fcuny/os-images/debian-bootc`, for arm64 and amd64
- `ghcr.io/fcuny/os-images/blog`, for amd64

## Dependencies

The Containerfiles, the commands and the scripts pin what they use to an exact version: a digest, a commit, a checksum or a date. Build the images with the `image` command, on Linux with podman and Go:

```sh
go tool image build images/base localhost/debian-bootc
```

[Renovate](https://docs.renovatebot.com) updates the pins every Saturday, in the **renovate** workflow (`renovate.json`). It needs a GitHub App, [set up once](.github/renovate.md). Each update is a pull request, which runs the tests. For an urgent fix, change the pin yourself, or run the workflow: `gh workflow run renovate.yml`. What you tick in Renovate's dashboard issue, or in a pull request, waits for the next run too.

**Debian's packages** in the bootc images come from [snapshot.debian.org](https://snapshot.debian.org), as they were on the date in `images/apt/snapshot.sources`. So an image gets its security updates only with a new date. Renovate proposes one together with the newest `debian:forky-slim`. It changes every image, and compiles bootc again. The machines keep Debian's normal apt sources.

Not pinned yet:

- **What the tests run on.** qemu, its firmware and podman are GitHub's and Ubuntu's current ones.

## What is in an image

The workflows that publish images also write the SBOM (software bill of materials) of each one, and sign it. It has Debian's packages, and the Rust crates that bootc is made of (`cargo auditable`).

GitHub keeps the signed copy. This checks the signature, and writes the SBOM:

```sh
gh attestation verify oci://ghcr.io/fcuny/os-images/debian-bootc:vN-arm64 --repo fcuny/os-images \
    --signer-workflow fcuny/os-images/.github/workflows/bootc-sbom.yml \
    --predicate-type https://spdx.dev/Document/v2.3 --format json |
    jq '.[0].verificationResult.statement.predicate' > sbom.spdx.json
```

- **Use the name of one architecture,** such as `:vN-arm64`. `:vN` and `:latest` name both, and have no SBOM of their own.
- **The signature is on the SBOM,** and says which image it describes. The hosts don't check it.
- **An image from before this has none.**

To write one yourself, use `go tool image sbom IMAGE`, on Linux.

### Known vulnerabilities

`image-vuln` checks the signature of an image's SBOM, scans it with [grype](https://github.com/anchore/grype), and says which program or Debian package has each vulnerability. It needs `gh`, logged in, and `grype`:

```sh
go tool image-vuln blog:v13
```

- **It lists the ones that have a fix.** `-all` adds the others.
- **It reads the amd64 image.** `-arch arm64` is for the other one of `debian-bootc`.
- **Some Go findings may not apply.** The SBOM has the version of each Go module, but not which of its functions are in the program. grype warns about it.

## License

The scripts and the configuration are licensed under LGPL-2.1-or-later, the same license as the ParticleOS files they build on. See [LICENSE](LICENSE).

## Credits

The first image here, since removed, took its partition layout and transfer files from [ParticleOS](https://github.com/systemd/particleos), which is licensed under LGPL-2.1-or-later.

The bootc image follows bootc's [requirements for compatible images](https://github.com/bootc-dev/bootc/blob/main/docs/src/bootc-compatible-images.7.md), and [bootcrew](https://github.com/bootcrew/mono)'s Debian image, which showed that the composefs backend works on Debian.
