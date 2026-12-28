# The boot test

`bootc/test-sealed` builds, seals and installs the blog image with throwaway keys, and boots it in qemu. Its first lines say what it checks. `blog/test-server` stands in for the website's server.

It needs Linux on an amd64 machine with KVM, podman, Go, and the packages that the [workflow](../.github/workflows/bootc-test.yml) installs. Run it as root:

```sh
sudo scripts/bootc/test-sealed OUT
```
