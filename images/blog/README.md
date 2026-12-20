# The blog's web server

A [sealed](../../sealing/README.md) image that serves a website with Caddy. It's the [Debian bootc image](../base/README.md) with three changes:

- **No sshd.** Nobody logs in to the machine: a change is a new image.
- **A read-only `/etc`** (`setup-root-conf.toml`). It's the image's own directory, checked like the rest of the image. Signed configuration extensions can be merged over it, which a transient `/etc` like [the demo's](../../examples/sealed-demo/README.md) doesn't allow.
- **Caddy**, on port 80, with a placeholder page. Its user has a fixed number (`sysusers.d/blog.conf`), so its files in `/var` stay its own after an update.

## Tests

The **bootc test** workflow builds the image, seals it with throwaway keys and boots it in qemu, as [it does for the demo](../base/README.md#tests). It also checks that the page is served, that nothing but port 80 is open, that names resolve, and that `/etc` can't be written but takes a configuration extension.

## Not done yet

- **It isn't published.** It needs its own signing keys (`secureboot.crt` and `pcr-signing.pem` in this directory) and a workflow that uses them.
- **The site and Caddy's configuration are in the image.** They will come as signed extensions, so a new post doesn't need a new image.
- **No HTTPS**, until the machine has a name.
- **Updates are by hand**, and nobody can log in to start one. It needs a timer.
