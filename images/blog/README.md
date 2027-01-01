# The blog's web server

A [sealed](../../sealing/README.md) image that serves a website with Caddy. It's the [Debian bootc image](../base/README.md) with these changes:

- **No sshd.** Nobody logs in to the machine: a change is a new image.
- **A read-only `/etc`** (`setup-root-conf.toml`). It's the image's own directory, checked like the rest of the image. Signed configuration extensions can be merged over it, which a transient `/etc` doesn't allow.
- **Caddy**, serving `fcuny.net` and `vm.fcuny.net` over HTTPS, with certificates from Let's Encrypt and a placeholder page. Port 80 redirects to HTTPS. Its user has a fixed number (`sysusers.d/blog.conf`), so its files in `/var` stay its own after an update. The package is [Caddy's own](https://github.com/caddyserver/caddy/releases), because Debian's lags behind on security fixes. It runs confined (`caddy.service.d/40-sandbox.conf`): it can only write its certificates, has no privilege but to listen on ports 80 and 443, and systemd starts it again when it dies.
- **Only Caddy and root can reach Caddy's API**, which can replace its configuration. It's on a socket, `/run/caddy/admin.sock`, instead of port 2019, which any program on the machine with a network could reach. A `Caddyfile` with its own `admin` option is refused, because the update asks for the API on that socket.
- **No program gains privileges by running another.** The image has no setuid or setgid programs, and `NoNewPrivileges=` is on for the whole machine (`system.conf.d/50-blog.conf`), so one that a package adds later does nothing. The base image keeps Debian's.
- **Less of the kernel within reach.** `io_uring` is off (`sysctl.d/50-blog.conf`), and once the machine is up, the kernel takes no more modules until the next boot (`lock-modules.service`). A new feature that needs a module has to add it to that service, or it only works in the first seconds after a boot.
- **The website comes as a signed image**, separate from the OS. See below.
- **An agent** answers questions about the machine over Tailscale, for its owner. See [Looking into the machine](#looking-into-the-machine).

## The website

The website ships as a disk image, signed with its own key: an erofs partition with the files, its dm-verity hashes, and a signature of their root hash. `site-image pack` ([`cmd/site-image`](../../cmd/site-image/main.go)) builds one. The image puts the key's certificate, `site-signing.crt`, in `/usr/lib/verity.d`. The key itself is a secret of fcuny.net's CI, which builds, signs and uploads the site to the `fcuny-blog-site` bucket. The test replaces the certificate with a throwaway one.

- **Download:** `site-update.timer` runs `site-update.service` every five minutes. It runs `blog-update site` ([`cmd/blog-update`](../../cmd/blog-update/main.go)), which calls `systemd-sysupdate`. That downloads the newest `site_VERSION.raw` listed in the bucket's `SHA256SUMS` into `/var/lib/blog/site` (`sysupdate.site.d/10-site.transfer`).
- **Check:** `blog-update` mounts the new image with an image policy that requires a signature. If systemd refuses it, the image is deleted and Caddy keeps the one it has.
- **Swap:** `systemctl mount-image` replaces the site in Caddy's own mount namespace, without a restart. `current.raw` points to the image Caddy mounts when it starts. Without an image, Caddy serves the placeholder page.

Only Caddy sees the site, in `/usr/share/blog`. The rest of the machine sees the placeholder, so the site can't change its programs or configuration.

### The server

The website can also come as a program that serves it, in an image signed with the same key. `blog-server.service` runs `/usr/bin/site` from `/var/lib/blog/server/current.raw`, and Caddy sends it every request through a socket that systemd holds (`blog-server.socket`).

- **Without a server that answers**, Caddy serves the static site.
- **The site key can now run code**, so the service is confined: the program sees only its own image, and has no network, no privileges and 128 MB of memory. It can still answer anything to the site's visitors.
- **Download:** `server-update.timer` runs `server-update.service` every five minutes. It takes the newest `server_VERSION.raw` from the bucket's `server/` directory, which has its own `SHA256SUMS`.
- **Check:** the image must be signed, and hold its own version: `IMAGE_ID=blog-server` and `IMAGE_VERSION=VERSION` in `/usr/lib/os-release`. An old image can't come back under a newer name. A new machine has nothing to compare with, so it takes an old image under its own name.
- **Swap:** the server restarts from the new image. Requests wait in the socket meanwhile.
- **Rollback:** if the server doesn't answer, the previous image comes back, and the bad one isn't tried again. For a server that answers but is wrong, publish a newer image.

### The static sites with their own images

`fcuny.net/cheeseboard/` and `fcuny.net/cpuids/` come from their own repositories. Each one builds, signs and uploads an image when something is merged there, with the action [`publish-site`](../../.github/actions/publish-site/action.yml), which runs `site-image build` and `site-image publish`. Nothing else has to run for the site to change.

- **Download:** `image-update@NAME.timer` runs `image-update@NAME.service` every five minutes. It takes the newest `NAME_VERSION.raw` from the bucket's `NAME/` directory, which has its own `SHA256SUMS`.
- **Check:** the image must be signed, and its file `image-release` must name the site and the version. It can only have files and directories: Caddy follows links, so one could publish Caddy's own private keys. A refused image is deleted, and Caddy keeps the one it has.
- **Swap:** Caddy gets the new image in place of the old one, without a restart.
- **What the image doesn't have** goes to the website's server, and so does the go command (`?go-get=1`), because cpuids is also a Go module. These sites stay up when the server is down.

A new site needs a key ([SETUP.md](SETUP.md)), its certificate here, `sysupdate.NAME.d`, a link to the timer, a mount in `caddy.service.d/20-site.conf`, its directory in the `Containerfile`, and a line in the `Caddyfile`. The mount and the directory need a new OS image.

Known limits:
- **Any trusted key opens any image.** systemd trusts every certificate in `verity.d`, for any image. A key matters only where its repository can write: cheeseboard and cpuids can each write only to their own directory of the bucket, and `blog-update` checks which site an image is for. fcuny.net can write to all of it. The kernel also trusts the Secure Boot key for these signatures.
- **The manifest isn't signed** (`Verify=no`). Whoever can write to the bucket can list an older signed image under a newer version, and the machine serves it.
- **A bad image is downloaded again** at each check, as long as the bucket lists it as the newest.

### Caddy's configuration

The OS image has a [`Caddyfile`](rootfs/etc/caddy/Caddyfile). A change to it on `main` also reaches the machine by itself, without a new OS image: the **caddyfile** workflow waits for a reviewer's approval, then signs and uploads an image of it.

- **Download:** `caddyfile-update.timer` runs `caddyfile-update.service` every five minutes. It takes the newest `caddyfile_VERSION.raw` from its own bucket, `fcuny-blog-caddyfile`.
- **The most recent commit wins.** The version is the time of the commit that the image was made from. The OS image has its own (`BLOG_COMMIT_TIME` in `os-release`), so a separate configuration never hides a newer one that came with an update of the OS.
- **Check:** the image must be signed, name itself `caddyfile` and its version in `image-release`, and only have files and directories.
- **Swap:** the image goes over `/etc/caddy`, for Caddy's service alone, and `systemctl reload` makes Caddy load it. Caddy doesn't restart. At that moment it can close a connection that it has just accepted, without an answer: browsers ask again.
- **Going back:** Caddy keeps the configuration it has if it can't use the new one. If `https://fcuny.net/` answered before and doesn't any more, or Caddy's own API doesn't answer, the previous configuration comes back. The bad one isn't tried again: merge a fix. This only looks at the first page, so a configuration can still break the others.
- **At each start of Caddy**, `caddyfile-check.service` checks the separate configuration first, and drops it if Caddy can't use it. A new version of Caddy could refuse what the old one took.

It has its own bucket because fcuny.net's CI can write anywhere in the website's, and holds a key that the machine trusts. From the same bucket, the machine would take a configuration that nobody approved.

## Publishing

The **bootc sealed image** workflow publishes it to `ghcr.io/fcuny/os-images/blog`, for amd64 only. It runs the boot test first, then waits for a reviewer's approval in the `blog-secureboot` environment. That environment holds the blog's own keys, whose public halves are in this directory: `secureboot.crt` and `pcr-signing.pem`. The workflow builds the bootc image from the same commit.

```sh
gh workflow run bootc-sealed-image.yml -f version=4
```

## What runs on the machine

Nobody can log in, so the machine says what runs on it on a public page:

```sh
curl https://fcuny.net/status
```

It has the OS version, what failed, the [Secure Boot mode](#the-secure-boot-mode), and for Caddy's configuration, the site, the server and each static site: the version, the last update check and its result, and the image that this check refused, if any. A refused image is a sign that something is wrong with what a repository publishes, or that somebody else published it.

- **Anyone can read it**, so nothing secret goes in it: no logs, and no addresses of visitors. The versions are no secret, because this repository and the images are public.
- **A request starts nothing:** `status.timer` runs `status.service` every minute, which writes the page to a file ([`cmd/blog-status`](../../cmd/blog-status/main.go)). Caddy serves that file. The service runs as its own user, which can read what systemd knows but can't change anything, and has no network.
- **Look at the time on its first line.** If the service stops working, Caddy keeps serving the last page. If Caddy doesn't work, there is no page.

### The Secure Boot mode

The page says `enabled (user)` or `enabled (deployed)` on a machine that is set up right. The two parts come from the firmware's variables ([`internal/secureboot`](../../internal/secureboot/secureboot.go)), and the page says `unknown` if the status service can't read them:

- **`enabled` or `disabled`** is whether the firmware checks signatures during this boot.
- **The mode** is `user` or `deployed` with a platform key, and `setup` or `audit` without one. It changes as soon as the keys do, but the first part only at the next boot. So `enabled (setup)` means that somebody removed the platform key, and the next boot checks nothing.

This finds a machine that was set up wrong, not one that somebody took over: the OS reports on itself.

## Looking into the machine

The status page is for everyone, so it has no logs. `blog-agent.service` ([`cmd/blog-agent`](../../cmd/blog-agent/main.go)) has them, over Tailscale:

```sh
curl http://blog/                                    # the questions
curl http://blog/failed                              # what failed, with its last lines, and the status page
curl http://blog/counters                            # memory, disks, network, and what each service uses
curl 'http://blog/kernel?boot=previous'              # the kernel's messages, here from before the last reboot
curl 'http://blog/logs/caddy?lines=1000'             # what a service logged
curl http://blog/caddy/config/                       # the configuration that Caddy runs, as JSON
curl http://blog/caddy/metrics                       # Caddy's counters: requests, errors, response times
curl http://blog/caddy/reverse_proxy/upstreams       # requests in progress and failures, for the server
```

- **It can only read.** A caller chooses a service from a list, a number of lines, and this boot or the one before. Nothing else that they write reaches a program, but a path for Caddy.
- **Caddy decides what it answers.** Its API also takes changes, so the agent can't open it. The [`Caddyfile`](rootfs/etc/caddy/Caddyfile) lets a few reads through, on a second socket that only the agent can open (`/run/caddy-read/api.sock`). Another read only needs a change there, without a new OS image. Never put a secret in the `Caddyfile`: these reads would show it.
- **The tailnet's policy says who can ask.** The agent answers the devices that the policy gives the capability `fcuny.net/cap/blog-agent`, and nobody else. No name is in this image. [SETUP.md](SETUP.md#7-the-agents-tailnet) has the policy.
- **Only the agent is on the tailnet**, not the machine: `tsnet` runs Tailscale inside the program, without a network interface. The machine listens on no other TCP port for it (`SocketBindDeny=`).
- **It joins as `tag:blog`**, which the policy must keep from connecting to other devices. Otherwise, whoever takes over the agent can reach them.
- **It's confined** like Caddy, and has no privileges. It can read all the logs, which can have addresses of visitors.
- **It doesn't need Caddy**, except for `/caddy/`, and Caddy doesn't need it. It does need the network. When that is down, look at the serial console.
- **Each question is in its own log**, with who asked.
- It sends no logs to Tailscale, which `tsnet` does by default.

A new machine isn't on the tailnet yet. The agent prints a link on the serial console, and joins when you open it.

## OS updates

`os-update.timer` starts `os-update.service` every day at 04:00 UTC. It runs `bootc upgrade --apply`, which downloads the newest image of the OS and reboots into it, only if there is one. The site is down for as long as the reboot takes. bootc's own `bootc-fetch-apply-updates.timer` never runs on the composefs backend ([bootc#2578](https://github.com/bootc-dev/bootc/issues/2578)).

A bad update isn't rolled back: the machine is recreated from a good image.

## Run it on GCE

[SETUP.md](SETUP.md) has the commands that created the project, network, buckets, registry, CI access and keys.

The blog runs on an e2-micro in its own project, `fcuny-blog`. It has two reserved external addresses, `blog-ipv4` and `blog-ipv6`, in the subnet `blog-dual` of the network `blog`, whose firewall rules let in ports 80 and 443, and ICMP, from anywhere. It has no service account, so a program on it can't use Google Cloud's API. Its names, `fcuny.net` and `vm.fcuny.net`, have A and AAAA records on Cloudflare, without Cloudflare's proxy: TLS ends on the machine. The publishing workflow also pushes the image to Artifact Registry (`us-west1-docker.pkg.dev/fcuny-blog/os/blog`), and the disk it installs tracks that copy: ghcr.io has no IPv6 address, and the VM once had nothing else.

`gce` ([`cmd/gce`](../../cmd/gce/main.go)) does the rest. It needs Go, and `gcloud` and `gh`, logged in. Run it from this repository. It takes the version of a published blog image, whose disk the workflow keeps for 7 days:

```sh
go tool gce image 2   # the image blog-2, with images/blog/secureboot.crt as PK, KEK and db
go tool gce vm 2      # the VM blog, with Secure Boot on; prints its addresses
```

To recover from a bad update, delete the VM and run `gce vm` again with a good version. It keeps its addresses. `/var` starts empty, sealed to a new vTPM, so Caddy serves the placeholder until `site-update` downloads the site, about a minute after boot.

`gce` uses the blog's project by default. Set these in your shell to use another:

| Variable | Default | What it is |
|---|---|---|
| `GCE_PROJECT` | `fcuny-blog` | the project |
| `GCE_ZONE` | `us-west1-a` | the VM's zone |
| `GCE_BUCKET` | `fcuny-blog-images` | a private bucket for the image upload |

To try the disk that the **bootc test** workflow keeps, set `DISK_TAR` to its `disk.tar.gz`, and `CERT` to its `secureboot.crt`.

## Updating Caddy

The `Containerfile` has Caddy's version and the checksum of its package. The checksum only proves that every build gets the same package. Before you merge an update, check that Caddy's release workflow signed it:

```sh
version=$(sed -n 's/^ARG CADDY_VERSION=v//p' images/blog/Containerfile)
deb=caddy_${version}_linux_amd64.deb
curl -fsSL --remote-name-all "https://github.com/caddyserver/caddy/releases/download/v$version/$deb"{,.sig,.pem}
base64 -d < "$deb.pem" > caddy.pem
cosign verify-blob --certificate caddy.pem --signature "$deb.sig" \
    --certificate-identity "https://github.com/caddyserver/caddy/.github/workflows/release.yml@refs/tags/v$version" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com "$deb"
echo "$(sed -n 's/^ARG CADDY_SHA256=//p' images/blog/Containerfile)  $deb" | shasum -a 256 -c
```

## Tests

The **bootc test** workflow builds the image, seals it with throwaway keys and boots it in qemu, as described with [the bootc image](../base/README.md#tests). It also checks that Caddy is the pinned version, that the page is served over HTTPS and port 80 redirects to it, that nothing but ports 80 and 443 are open, even to the machine itself, except the resolver's, that only Caddy's user and root can open Caddy's API, that there are no setuid programs and that systemd would ignore them, that the status page is there after a boot and has the right versions and Secure Boot mode, that names resolve, and that `/etc` can't be written but takes a configuration extension. In the test, Caddy signs its own certificate (`local_certs`, set through a credential): asking Let's Encrypt would check the real machine, and fail. For the website, it publishes test sites to a local stand-in for the bucket, and checks that the machine serves a signed one, refuses an unsigned one and one signed with another key, and keeps answering during a swap. It also runs a small stand-in for the website's server (`cmd/test-sealed/server`), checks that it's confined, that a refused or broken image doesn't replace it, that no request fails while a good one does, and that Caddy serves the static site when it's down. For the static sites with their own images, it checks that a bad one is refused: signed with an unknown key, made for another site, with a link, or with an old version. It also checks that a good one replaces the site without a failed request or a restart of Caddy. For Caddy's configuration, it checks that a good one is loaded without a restart, that a request whose connection is closed at that moment gets its answer when it asks again, that Caddy goes back from one that it can't use and from one that forgets the site, that it still starts with a bad one, and that the OS image's own wins when it's more recent. It also checks that Caddy is confined, by systemd's own score, and that it comes back when it's killed. For the agent, it runs a stand-in for Tailscale in the machine, joins it with the link in the journal, and checks each question from another device. It checks that Caddy refuses anything but the reads on the agent's socket. It also checks that the agent is confined, and opens no port on the machine. The agent's own tests check that it refuses a device without the capability.
