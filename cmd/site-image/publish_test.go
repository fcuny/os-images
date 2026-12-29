// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mounts are docker's -v arguments, by their path in the container.
func mounts(args []string) map[string]string {
	found := map[string]string{}
	for i, arg := range args {
		if arg == "-v" {
			parts := strings.Split(args[i+1], ":")
			found[parts[1]] = parts[0]
		}
	}
	return found
}

func TestBuild(t *testing.T) {
	for _, failure := range []error{nil, errors.New("no network")} {
		dir := t.TempDir()
		t.Chdir(dir)
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", t.TempDir())
		t.Setenv("SIGNING_KEY", "the key")
		write(t, "repo/images/blog/cpuids-signing.crt", "certificate")
		write(t, "files/index.html", "page")
		write(t, "files/data/models.json", "{}")
		calls := 0
		err = siteImage(t.Context(), func(_ context.Context, _ io.Writer, name string, args ...string) error {
			calls++
			if name != "docker" || os.Getenv("SIGNING_KEY") != "" || strings.Contains(strings.Join(args, " "), "the key") {
				t.Errorf("ran %s %q, with the key %q in its environment", name, args, os.Getenv("SIGNING_KEY"))
			}
			in := mounts(args)
			if in["/crt"] != dir+"/repo/images/blog/cpuids-signing.crt" || in["/run/apt"] != dir+"/repo/images/apt" || in["/out"] != dir+"/out" {
				t.Errorf("mounts %q", in)
			}
			for file, want := range map[string]string{"/key": "the key\n", "/tree/cpuids/index.html": "page", "/tree/cpuids/data/models.json": "{}"} {
				path := in[file]
				if rest, ok := strings.CutPrefix(file, "/tree"); ok {
					path = in["/tree"] + rest
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Errorf("%s is %q, %v", file, data, err)
				}
			}
			if info, err := os.Stat(in["/key"]); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("others can read the key: %v, %v", info, err)
			}
			// The version inside is the one in the file's name, or the blog's machine refuses the image.
			release, err := os.ReadFile(in["/tree"] + "/image-release")
			version := strings.TrimSuffix(strings.TrimPrefix(args[len(args)-1], "cpuids_"), ".raw")
			if err != nil || len(version) != 14 || string(release) != "IMAGE_ID=cpuids\nIMAGE_VERSION="+version+"\n" {
				t.Errorf("%s has the release %q, %v", args[len(args)-1], release, err)
			}
			return failure
		}, io.Discard, []string{"build", "repo", "cpuids", "files", "out"})
		if !errors.Is(err, failure) || calls != 1 {
			t.Errorf("got %v after %d calls, want %v", err, calls, failure)
		}
		if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) != 0 {
			t.Errorf("left %v behind, with the key: %v", left, err)
		}
	}
}

func TestBuildRefuses(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "repo/images/blog/cpuids-signing.crt", "certificate")
	write(t, "good/index.html", "page")
	write(t, "empty/other.html", "page")
	write(t, "directory/index.html/x", "page")
	write(t, "link/index.html", "page")
	if err := os.Symlink("/etc/passwd", "link/passwd"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, directory, key string }{
		{"", "good", "key"}, {"../cpuids", "good", "key"}, {"CPUIDs", "good", "key"}, {"a b", "good", "key"},
		{"unknown", "good", "key"}, // It has no certificate.
		{"cpuids", "good", ""}, {"cpuids", "missing", "key"}, {"cpuids", "empty", "key"},
		{"cpuids", "directory", "key"}, {"cpuids", "link", "key"},
	} {
		t.Setenv("SIGNING_KEY", test.key)
		err := siteImage(t.Context(), func(context.Context, io.Writer, string, ...string) error {
			t.Errorf("%+v: ran a program", test)
			return nil
		}, io.Discard, []string{"build", "repo", test.name, test.directory, "out"})
		if err == nil {
			t.Errorf("%+v: no error", test)
		}
	}
}

func TestCaddyfile(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "repo/images/blog/caddyfile-signing.crt", "certificate")
	write(t, "repo/images/blog/rootfs/etc/caddy/Caddyfile", "configuration")
	for version, good := range map[string]bool{"20261229002944": true, "": false, "9": false, "../../20261229002944": false} {
		t.Setenv("SIGNING_KEY", "the key")
		calls := 0
		err := siteImage(t.Context(), func(_ context.Context, _ io.Writer, name string, args ...string) error {
			calls++
			in := mounts(args)
			for file, want := range map[string]string{"Caddyfile": "configuration", "image-release": "IMAGE_ID=caddyfile\nIMAGE_VERSION=" + version + "\n"} {
				if data, err := os.ReadFile(filepath.Join(in["/tree"], file)); err != nil || string(data) != want {
					t.Errorf("%s is %q, %v", file, data, err)
				}
			}
			if name != "docker" || filepath.Base(in["/crt"]) != "caddyfile-signing.crt" || args[len(args)-1] != "caddyfile_"+version+".raw" {
				t.Errorf("ran %s %q", name, args)
			}
			return nil
		}, io.Discard, []string{"caddyfile", "repo", version, "out"})
		if (err == nil) != good || (calls == 1) != good {
			t.Errorf("version %q: got %v after %d calls", version, err, calls)
		}
	}
	// Not where fcuny.net's CI can write.
	if got := folder("caddyfile"); got != "gs://fcuny-blog-caddyfile/caddyfile/" {
		t.Errorf("published in %s", got)
	}
}

func TestPublish(t *testing.T) {
	const folder = "gs://fcuny-blog-site/cpuids/"
	for _, test := range []struct {
		name, fail string
		bucket     []string
		calls      int
		deleted    string
	}{
		{name: "first", bucket: []string{"20"}, calls: 3},
		{name: "second", bucket: []string{"19", "20"}, calls: 3},
		{name: "later", bucket: []string{"9", "10", "19", "20"}, calls: 4, deleted: folder + "cpuids_9.raw " + folder + "cpuids_10.raw"},
		{name: "older than others", bucket: []string{"20", "30", "31", "8"}, calls: 4, deleted: folder + "cpuids_8.raw"},
		{name: "no upload", fail: "cp /", calls: 1},
		{name: "no list", fail: "--cache-control", calls: 2},
		{name: "no old images", fail: "storage ls", calls: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := t.TempDir()
			write(t, out+"/cpuids_20.raw", "image")
			write(t, out+"/cpuids_3.raw", "an earlier build")
			var calls []string
			err := siteImage(t.Context(), func(_ context.Context, stdout io.Writer, name string, args ...string) error {
				call := name + " " + strings.Join(args, " ")
				calls = append(calls, call)
				if test.fail != "" && strings.Contains(call, test.fail) {
					return errors.New("failed")
				}
				if args[1] == "ls" {
					for _, version := range test.bucket {
						fmt.Fprintln(stdout, folder+"cpuids_"+version+".raw")
					}
				}
				return nil
			}, io.Discard, []string{"publish", "cpuids", out})
			if (err != nil) != (test.fail != "") {
				t.Errorf("got error %v", err)
			}
			want := []string{
				"gcloud storage cp " + out + "/cpuids_20.raw " + folder + "cpuids_20.raw",
				"gcloud storage cp --cache-control=no-store " + out + "/SHA256SUMS " + folder + "SHA256SUMS",
				"gcloud storage ls " + folder + "cpuids_*.raw",
				"gcloud storage rm " + test.deleted,
			}[:test.calls]
			if !slices.Equal(calls, want) {
				t.Errorf("got  %q\nwant %q", calls, want)
			}
			// What sha256sum prints for it.
			sums, err := os.ReadFile(out + "/SHA256SUMS")
			if want := "6105d6cc76af400325e94d588ce511be5bfdbb73b437dc51eca43917d7a43e3d  cpuids_20.raw\n"; err != nil || string(sums) != want {
				t.Errorf("SHA256SUMS is %q, %v", sums, err)
			}
		})
	}
}

func TestPublishNothing(t *testing.T) {
	for _, name := range []string{"cpuids", "../x"} {
		err := siteImage(t.Context(), func(context.Context, io.Writer, string, ...string) error {
			t.Error("ran a program")
			return nil
		}, io.Discard, []string{"publish", name, t.TempDir()})
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
