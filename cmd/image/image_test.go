// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fcuny.net/os-images/internal/repo"
	"fcuny.net/os-images/internal/run"
)

// recorder stands in for podman. It writes "output of ACTION" for each call.
type recorder struct {
	calls [][]string
	fail  string // the action that fails
	check func(args []string)
}

func (r *recorder) run(_ context.Context, stdout io.Writer, name string, args ...string) error {
	r.calls = append(r.calls, append([]string{name}, args...))
	if r.check != nil {
		r.check(args)
	}
	if args[0] == r.fail {
		return errors.New(args[0] + " failed")
	}
	fmt.Fprintln(stdout, "output of", args[0])
	return nil
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{
		nil, {"help"}, {"build"}, {"build", "images/base"}, {"seal", "image", "dir", "tag", "key"},
		{"install", "image", "target"}, {"install", "image", "target", "disk", "more"}, {"sbom"}, {"sbom", "a", "b"},
	} {
		var podman recorder
		err := image(t.Context(), podman.run, io.Discard, args)
		if want := run.UsageError(""); !errors.As(err, &want) {
			t.Errorf("%q: got %v, want the usage", args, err)
		}
		if len(podman.calls) != 0 {
			t.Errorf("%q: ran %q", args, podman.calls)
		}
	}
}

func TestBuild(t *testing.T) {
	root, err := repo.Root()
	if err != nil {
		t.Fatal(err)
	}
	var podman recorder
	args := []string{"build", "images/base", "localhost/base:v1", "--build-arg", "IMAGE_VERSION=1", "--target", "builder"}
	if err := image(t.Context(), podman.run, io.Discard, args); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"podman", "build", "--no-hostname", "--no-hosts", "--build-context", "apt=" + root + "/images/apt",
		"--build-arg", "IMAGE_VERSION=1", "--target", "builder", "-t", "localhost/base:v1", "images/base",
	}
	if len(podman.calls) != 1 || !slices.Equal(podman.calls[0], want) {
		t.Errorf("got  %q\nwant %q", podman.calls, want)
	}
}

func TestSeal(t *testing.T) {
	got := sealArgs("/repo", "localhost/unsealed", "images/blog", "localhost/blog:v1", "/tmp/sb.key", "/tmp/pcr.key",
		[]string{"--build-context", "commands=/tmp/bin"})
	want := []string{
		"build", "--no-hostname", "--no-hosts", "--build-context", "apt=/repo/images/apt",
		"--build-context", "commands=/tmp/bin", "--build-arg", "BASE=localhost/unsealed", "--build-context", "keys=images/blog",
		"--secret", "id=secureboot_key,src=/tmp/sb.key", "--secret", "id=pcr_key,src=/tmp/pcr.key",
		"-t", "localhost/blog:v1", "/repo/sealing",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// The commands that run in an image are compiled first, into a directory that podman gets.
func TestCommands(t *testing.T) {
	root, err := repo.Root()
	if err != nil {
		t.Fatal(err)
	}
	// Of each module, its directory and its commands. The agent has its own.
	blog := []string{root + " ./cmd/blog-status ./cmd/blog-update", root + "/cmd/blog-agent ."}
	sealing := []string{root + " ./cmd/repart-var"}
	for _, test := range []struct {
		args    string
		modules []string
		fail    string
	}{
		{"build images/blog tag --build-arg BASE=base", blog, ""},
		{"build /copy/images/blog/ tag", blog, "build"},
		{"seal unsealed images/blog tag sb.key pcr.key", sealing, ""},
		{"seal unsealed images/blog tag sb.key pcr.key", sealing, "CGO_ENABLED=0"},
	} {
		t.Setenv("TMPDIR", t.TempDir())
		podman := recorder{fail: test.fail}
		if err := image(t.Context(), podman.run, io.Discard, strings.Fields(test.args)); (err != nil) != (test.fail != "") {
			t.Errorf("%s: got error %v", test.args, err)
		}
		var bin string
		for i, want := range test.modules {
			compile := strings.Join(podman.calls[i], " ")
			_, rest, _ := strings.Cut(compile, " go build -C ")
			dir, rest, _ := strings.Cut(rest, " ")
			_, rest, _ = strings.Cut(rest, " -o ")
			var packages string
			bin, packages, _ = strings.Cut(rest, " ")
			if !strings.HasPrefix(compile, "env CGO_ENABLED=0 GOOS=linux ") || dir+" "+packages != want {
				t.Errorf("%s: compiles with %q, not %q", test.args, compile, want)
			}
		}
		switch {
		case test.fail == "CGO_ENABLED=0":
			if len(podman.calls) != 1 {
				t.Errorf("%s: built the image without its commands: %q", test.args, podman.calls)
			}
		case len(podman.calls) != len(test.modules)+1 ||
			!strings.Contains(strings.Join(podman.calls[len(test.modules)], " "), " --build-context commands="+bin+" "):
			t.Errorf("%s: got %q", test.args, podman.calls)
		}
		if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) != 0 {
			t.Errorf("%s: left %v behind, %v", test.args, left, err)
		}
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	dir, err := os.Getwd() // without links, as install sees it
	if err != nil {
		t.Fatal(err)
	}
	// The disk of an earlier install.
	if err := os.WriteFile("disk.raw", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var podman recorder
	podman.check = func([]string) {
		if info, err := os.Stat("disk.raw"); err != nil || info.Size() != 10<<30 {
			t.Errorf("not a 10 GiB disk: %v, %v", info, err)
		}
		file, err := os.Open("disk.raw")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		data := make([]byte, 3)
		if _, err := io.ReadFull(file, data); err != nil || string(data) == "old" {
			t.Errorf("the old disk is still there: %q, %v", data, err)
		}
	}
	if err := image(t.Context(), podman.run, io.Discard, []string{"install", "localhost/blog:v1", "registry/blog:latest", "disk.raw"}); err != nil {
		t.Fatal(err)
	}
	if len(podman.calls) != 1 {
		t.Fatalf("got %q", podman.calls)
	}
	line := strings.Join(podman.calls[0], " ")
	for _, want := range []string{
		"-v " + dir + ":/data localhost/blog:v1 bootc install to-disk --via-loopback /data/disk.raw --wipe",
		"--target-imgref registry/blog:latest",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %q", want, line)
		}
	}
}

func TestInstallWithoutDirectory(t *testing.T) {
	var podman recorder
	disk := filepath.Join(t.TempDir(), "missing", "disk.raw")
	if err := image(t.Context(), podman.run, io.Discard, []string{"install", "image", "target", disk}); err == nil {
		t.Error("no error for a directory that doesn't exist")
	}
	if len(podman.calls) != 0 {
		t.Errorf("ran %q", podman.calls)
	}
}

func TestSBOM(t *testing.T) {
	for _, fail := range []string{"", "save", "run"} {
		t.Setenv("TMPDIR", t.TempDir())
		podman := recorder{fail: fail}
		var out bytes.Buffer
		err := image(t.Context(), podman.run, &out, []string{"sbom", "localhost/blog:v1"})
		if (err != nil) != (fail != "") {
			t.Errorf("%q fails: got error %v", fail, err)
		}
		// Only Syft's output is the SBOM.
		want := "output of run\n"
		if fail != "" {
			want = ""
		}
		if out.String() != want {
			t.Errorf("%q fails: got %q, want %q", fail, out.String(), want)
		}
		if fail == "save" && len(podman.calls) != 1 {
			t.Errorf("ran Syft without an archive: %q", podman.calls)
		}
		if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) != 0 {
			t.Errorf("%q fails: left %v behind, %v", fail, left, err)
		}
	}
}
