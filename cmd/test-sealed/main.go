// SPDX-License-Identifier: LGPL-2.1-or-later

// Command test-sealed is the boot test: it builds the bootc image and the blog image (images/blog) on top of it,
// seals it with throwaway keys, installs it on a disk, and boots it in qemu with Secure Boot and a TPM. It runs as
// root on Linux, on an amd64 machine with KVM, from this repository, with Go, podman, skopeo and the packages that
// .github/workflows/bootc-test.yml installs.
//
//	test-sealed OUT
//
// The VM looks like an e2-micro: 1 GB of memory, a virtio-scsi disk. The test checks that
//   - Secure Boot is on with our key, /var is encrypted, and no unit failed
//   - the image does its job (checkBlog)
//   - /var unlocks again after a reboot, and after an update to a new image, through the image's own
//     os-update.service, which reboots only when there is an update
//   - firmware that trusts another key refuses to boot the disk
//   - the VM downloads the website, takes only images signed with its key, and swaps them in while Caddy keeps
//     answering
//   - the website's server runs confined, from an image with the right signature and version. A broken one is
//     rolled back, and Caddy serves the static site when the server is down
//   - Caddy takes a new configuration without a restart, goes back from one that doesn't work, and uses the OS
//     image's own if that one is more recent, or if it can't start with the other
//   - Caddy runs confined, and comes back when it dies
//   - the kernel has io_uring off, and takes no more modules once the machine is up. The updates still work
//   - the agent (cmd/blog-agent) runs confined, joins a stand-in for Tailscale, and answers its questions
//
// OUT gets the installed disk (disk.raw), from before its first boot, and the logs.
//
// Compiling bootc takes most of the time. BOOTC_FROM names an image that already has the result (image build
// images/base IMAGE --target builder), which the workflow caches. The caller decides when it's too old.
package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"fcuny.net/os-images/internal/repo"
	"fcuny.net/os-images/internal/run"
)

func main() {
	run.Main("test-sealed", func(ctx context.Context, args []string) error {
		if len(args) != 1 {
			return run.UsageError("test-sealed OUT")
		}
		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
			return errors.New("this only runs on Linux on amd64, like the blog")
		}
		return testSealed(ctx, args[0])
	})
}

// test is a run of the test. Its methods stop it with fail, so that they read like the list of checks they are.
type test struct {
	ctx   context.Context
	start time.Time
	root  string // the repository
	work  string // for temporary files
	out   string // for the disk and the logs
	blog  string // a copy of images/blog, with the test's own keys

	siteNames []string // the ones that Caddy answers to
	vm        *vm
	// The page that the site has at this point.
	expectedPage []byte
}

// failure is what fail panics with.
type failure string

func (t *test) fail(format string, args ...any) { panic(failure(fmt.Sprintf(format, args...))) }

// must stops the test when the test itself can't go on.
func (t *test) must(err error) {
	if err != nil {
		t.fail("%v", err)
	}
}

func testSealed(ctx context.Context, out string) (err error) {
	t := &test{ctx: ctx, start: time.Now()}
	if t.root, err = repo.Root(); err != nil {
		return err
	}
	if t.out, err = filepath.Abs(out); err != nil {
		return err
	}
	if err := os.MkdirAll(t.out, 0o755); err != nil {
		return err
	}
	if t.work, err = os.MkdirTemp("", "test-sealed-"); err != nil {
		return err
	}
	defer os.RemoveAll(t.work)
	defer func() {
		if t.vm != nil {
			t.vm.stop()
		}
		if reason := recover(); reason != nil {
			message, ok := reason.(failure)
			if !ok {
				panic(reason)
			}
			if t.vm != nil {
				printTail(t.vm.console, 60)
			}
			err = errors.New("FAILED: " + string(message))
		}
	}()
	t.run()
	return nil
}

func (t *test) run() {
	t.blog = filepath.Join(t.work, "images/blog")
	t.step("Building the commands")
	t.buildCommands()
	t.step("Making throwaway keys")
	t.makeKeys()
	t.makeImages()
	stopBucket := t.serveBucket()
	defer stopBucket()

	// The image that boots by itself isn't booted here. This checks that it builds and passes bootc's lints.
	t.step("Building the base, with and without its initramfs")
	for _, variant := range []string{"no-initramfs", "bootable"} {
		t.logged("build-base-"+variant+".log", "building the base", t.command("image"), "build",
			filepath.Join(t.root, "images/base"), "localhost/base-"+variant, "--build-arg", "VARIANT="+variant,
			"--build-arg", "BOOTC_FROM="+cmp.Or(os.Getenv("BOOTC_FROM"), "builder"))
	}
	t.build(1)
	t.step("Writing the SBOM of version 1")
	t.checkSBOM()
	t.step("Installing version 1")
	disk := filepath.Join(t.out, "disk.raw")
	t.logged("install.log", "bootc install", t.command("image"), "install", image+":v1", target, disk)
	t.build(2)
	t.step("Publishing version 2")
	defer t.removeRegistry()
	t.publishUpdate()

	t.step("Booting version 1")
	t.vm = t.newVM(disk)
	t.vm.boot("ours")
	t.check(1)
	t.sh("echo kept > /var/lib/marker")
	// They'd fail hours after the boot, too late for this test to see it.
	if timers := t.sh("systemctl list-timers --all --no-legend 'apt-*'"); timers != "" {
		t.fail("apt's timers are on: %s", timers)
	}

	t.step("Updating the website")
	t.checkSite()
	t.step("Updating the website's server")
	t.checkServer()
	t.step("Updating the static sites with their own images")
	t.checkStaticSites()

	t.step("Updating Caddy's configuration")
	t.checkCaddyfile()
	t.step("Checking Caddy's sandbox")
	t.checkSandbox()

	t.step("Rebooting")
	t.vm.reboot()
	t.check(1)
	t.checkMarker("a reboot")
	t.answers("/cheeseboard/", "<p>cheeseboard-6</p>")
	t.answers("/config", "configuration 11")
	t.step("Asking the agent") // Now that there is a previous boot to ask about.
	t.checkAgent()

	t.step("Updating to version 2")
	t.checkUpdate()
	// Its own configuration is more recent.
	if got := t.get("/config").body; strings.HasPrefix(got, "configuration") {
		t.fail("an old configuration hides the one of a new OS image: %s", got)
	}
	t.statusHas(`^caddyfile +in the OS image `)
	t.vm.stop()

	t.step("Booting with firmware that trusts another key")
	t.vm.checkRefused("other")
	t.vm.stop()
	t.step("All checks passed")
}

func (t *test) step(name string) {
	fmt.Printf("\n== %s (%ds)\n", name, int(time.Since(t.start).Seconds()))
}

// command is the path of a command from cmd, which buildCommands compiled.
func (t *test) command(name string) string { return filepath.Join(t.work, "bin", name) }

// cmd is a program that ends with the test. What it writes goes to the test's own output.
func (t *test) cmd(name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(t.ctx, name, args...)
	cmd.Dir = t.root // The image command looks for the repository there.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

// logged runs a program with its output in a log in OUT. If it fails, so does the test, at what.
func (t *test) logged(log, what, name string, args ...string) {
	path := filepath.Join(t.out, log)
	file, err := os.Create(path)
	t.must(err)
	defer file.Close()
	cmd := t.cmd(name, args...)
	cmd.Stdout, cmd.Stderr = file, file
	if err := cmd.Run(); err != nil {
		printTail(path, 40)
		t.fail("%s: %v", what, err)
	}
}

// output is what a program prints.
func (t *test) output(what, name string, args ...string) []byte {
	cmd := t.cmd(name, args...)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = nil, &log
	out, err := cmd.Output()
	if err != nil {
		t.fail("%s: %v\n%s", what, err, &log)
	}
	return out
}

func (t *test) write(path, content string) {
	t.must(os.MkdirAll(filepath.Dir(path), 0o755))
	t.must(os.WriteFile(path, []byte(content), 0o644))
}

func (t *test) read(path string) []byte {
	data, err := os.ReadFile(path)
	t.must(err)
	return data
}

func (t *test) copy(from, to string) { t.write(to, string(t.read(from))) }

// printTail prints the last lines of a file.
func printTail(path string, count int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.SplitAfter(string(data), "\n")
	io.WriteString(os.Stderr, strings.Join(lines[max(0, len(lines)-count-1):], ""))
}
