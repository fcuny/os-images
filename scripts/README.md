# The scripts

They build images in a Linux VM, boot them on the Mac, and run them on Google Cloud. `mkosi/` and `bootc/` hold what is specific to each kind of image, and `blog/` what the blog image needs. Each script's first lines say what it does. Local state (keys, builds, VM disks) lives in `.state/`, which isn't committed.

Run them from the top of the repository. The walkthroughs are with the images: [mkosi](../examples/mkosi/README.md#walkthrough), [bootc](../images/base/README.md#walkthrough) and [sealed](../examples/sealed-demo/README.md#run-it-on-gce).

## Requirements

- macOS on Apple silicon.
- [c2vm](https://github.com/fcuny/c2vm) 0.2 or later, for builds. Set `C2VM` if the right one isn't first on your `PATH`.
- qemu 11.2 or later from Homebrew (`brew install qemu`), which ships the edk2 UEFI firmware.
- openssl, to make the demo key that signs the mkosi image's debug extension. `scripts/mkosi/build` makes it in `examples/mkosi/mkosi.key` the first time; it isn't committed.

Builds run in a c2vm VM, the workbench, since mkosi and podman need Linux. Images boot on the Mac itself with qemu and Apple's hypervisor (`-accel hvf`). Booting inside c2vm would need nested virtualization, which only M3 and later chips have.

## On Google Cloud

The `gce-*` scripts use this repository's project by default (`scripts/gce-env`):

| Variable | Default | What it is |
|---|---|---|
| `GCE_PROJECT` | `os-images-515517` | the project |
| `GCE_ZONE` | `us-west1-a` | a zone with C4A machines, or any zone for the amd64 image |
| `GCE_BUCKET` | `os-images-515517-images` | a private bucket for the image upload |
| `GCE_UPDATES_BUCKET` | none | a public bucket for the mkosi image's update files (Cloud Storage can't make one folder of a bucket public) |

`BLOG=1` switches the defaults to the blog's project, `fcuny-blog`, and its bucket, `fcuny-blog-images` (see [the blog image](../images/blog/README.md#run-it-on-gce)).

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
