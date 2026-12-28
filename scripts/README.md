# The scripts

They test the images on Linux, and run the blog on Google Cloud. `bootc/` holds what tests and runs the images, and `blog/` what the blog image needs. The commands that build the images are in `cmd`. Each script's first lines say what it does. The disks that `gce-image` downloads go in `.state/`, which isn't committed.

Run them from the top of the repository.

## Requirements

- **To build an image:** Linux with podman and Go, on a machine of the image's architecture. GitHub's runners do it for the published ones.
- **To run the boot test** (`bootc/test-sealed`): the packages that the [workflow](../.github/workflows/bootc-test.yml) installs, and KVM on an amd64 machine.
- **For Google Cloud:** `gcloud` and `gh`, logged in.

## On Google Cloud

`bootc/gce-image`, `bootc/gce-vm` and `blog/status` use the blog's project by default (`scripts/gce-env`). Set these in your shell to use another:

| Variable | Default | What it is |
|---|---|---|
| `GCE_PROJECT` | `fcuny-blog` | the project |
| `GCE_ZONE` | `us-west1-a` | the VM's zone |
| `GCE_BUCKET` | `fcuny-blog-images` | a private bucket for the image upload |

[SETUP.md](../images/blog/SETUP.md) has the commands that made the project and its bucket.
