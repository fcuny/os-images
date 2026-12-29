// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fcuny.net/os-images/internal/run"
)

// blog stands in for the machine. An image is a file with the path of the directory that mounting it shows, and
// one that holds "unsigned" doesn't mount.
type blog struct {
	updater
	t        *testing.T
	out, err bytes.Buffer
	calls    []string        // without the ones of systemd-dissect
	fail     map[string]bool // the calls that fail
	caddy    string          // the image that the running Caddy got
}

func newBlog(t *testing.T) *blog {
	// The path of a socket is short, and macOS's temporary directory isn't.
	dir, err := os.MkdirTemp("/tmp", "blog-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	b := &blog{t: t, fail: map[string]bool{}}
	b.updater = updater{command: b.run, stdout: &b.out, stderr: &b.err,
		dir: filepath.Join(dir, "state"), runtime: filepath.Join(dir, "run"), socket: filepath.Join(dir, "sock")}
	for _, dir := range []string{b.dir, b.runtime} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func (b *blog) run(ctx context.Context, _ io.Writer, name string, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	last := args[len(args)-1]
	call := filepath.Base(name) + " " + strings.Join(args, " ")
	switch {
	case strings.Contains(call, "--umount"):
		return os.RemoveAll(last)
	case strings.Contains(call, "--mount "):
		if !strings.Contains(call, "--image-policy=root=signed --read-only") {
			b.t.Errorf("mounts without checking the signature: %s", call)
		}
		content, err := os.ReadFile(args[len(args)-2])
		if err != nil || string(content) == "unsigned" {
			return errors.New("doesn't mount")
		}
		return os.CopyFS(last, os.DirFS(string(content)))
	}
	b.calls = append(b.calls, call)
	if b.fail[call] {
		return errors.New(call + " failed")
	}
	if strings.HasPrefix(call, "systemctl mount-image") {
		b.caddy = filepath.Base(args[len(args)-2])
	}
	return nil
}

// image adds an image, whose files are given as name and content. A content of "->x" is a link to x.
func (b *blog) image(name string, files ...string) {
	b.t.Helper()
	dir := b.t.TempDir()
	for i := 0; i < len(files); i += 2 {
		path := filepath.Join(dir, files[i])
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			b.t.Fatal(err)
		}
		if target, ok := strings.CutPrefix(files[i+1], "->"); ok {
			if err := os.Symlink(target, path); err != nil {
				b.t.Fatal(err)
			}
		} else if err := os.WriteFile(path, []byte(files[i+1]), 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
	b.write(name, dir)
}

func (b *blog) write(name, content string) {
	b.t.Helper()
	if err := os.WriteFile(b.path(name), []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *blog) read(name string) string {
	data, err := os.ReadFile(b.path(name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// has checks which files there are, and that nothing stays mounted.
func (b *blog) has(want ...string) {
	b.t.Helper()
	var got []string
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if !slices.Equal(got, want) {
		b.t.Errorf("there is %q, want %q", got, want)
	}
	if left, err := os.ReadDir(b.runtime); err != nil || len(left) != 0 {
		b.t.Errorf("left %v mounted, %v", left, err)
	}
}

func (b *blog) mustUpdate(args ...string) {
	b.t.Helper()
	if err := b.update(b.t.Context(), args); err != nil {
		b.t.Fatalf("%q: %v\n%s", args, err, &b.err)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"site", "x"}, {"server", "x"}, {"static"}, {"static", "a", "b"},
		{"caddyfile", "x"}, {"caddyfile", "check", "x"}} {
		b := newBlog(t)
		if want := run.UsageError(""); !errors.As(b.update(t.Context(), args), &want) || len(b.calls) != 0 {
			t.Errorf("%q: ran %q, want the usage", args, b.calls)
		}
	}
}

func TestOutsideItsService(t *testing.T) {
	b := newBlog(t)
	b.dir = ""
	if err := b.update(t.Context(), []string{"site"}); err == nil || len(b.calls) != 0 {
		t.Errorf("got %v, ran %q", err, b.calls)
	}
}

func TestSite(t *testing.T) {
	b := newBlog(t)
	b.mustUpdate("site") // Nothing published yet.
	b.has()

	b.image("site_9.raw", "index.html", "9")
	b.image("site_10.raw", "index.html", "10")
	b.write("refused", "site_8.raw: its signature doesn't check out")
	b.calls = nil
	b.mustUpdate("site")
	want := []string{
		"systemd-sysupdate --component=site update",
		"systemctl -q is-active caddy.service",
		"systemctl mount-image --read-only caddy.service " + b.path("site_10.raw") + " /usr/share/blog",
	}
	if !slices.Equal(b.calls, want) {
		t.Errorf("got  %q\nwant %q", b.calls, want)
	}
	if link, _ := os.Readlink(b.path("current.raw")); link != "site_10.raw" {
		t.Errorf("current.raw leads to %q", link)
	}
	if b.out.String() != "Serving site_10.raw.\n" {
		t.Errorf("printed %q", b.out.String())
	}
	b.has("current.raw", "site_10.raw", "site_9.raw")

	b.calls = nil
	b.mustUpdate("site")
	if len(b.calls) != 1 {
		t.Errorf("no new image, but ran %q", b.calls)
	}
}

// The scripts before this command made the link with the whole path.
func TestSiteWithAbsoluteLink(t *testing.T) {
	b := newBlog(t)
	b.image("site_1.raw", "index.html", "1")
	if err := os.Symlink(b.path("site_1.raw"), b.path("current.raw")); err != nil {
		t.Fatal(err)
	}
	b.mustUpdate("site")
	if len(b.calls) != 1 {
		t.Errorf("no new image, but ran %q", b.calls)
	}
}

func TestSiteWithBadSignature(t *testing.T) {
	b := newBlog(t)
	b.image("site_1.raw", "index.html", "1")
	b.write("site_2.raw", "unsigned")
	b.write("site_3.raw", "unsigned")
	b.mustUpdate("site")
	b.has("current.raw", "refused", "site_1.raw")
	if b.caddy != "site_1.raw" {
		t.Errorf("Caddy has %q", b.caddy)
	}
	if got := b.read("refused"); got != "site_2.raw: its signature doesn't check out" {
		t.Errorf("refused %q", got)
	}
	if !strings.Contains(b.err.String(), "Refusing site_3.raw: its signature doesn't check out.\n") {
		t.Errorf("logged %q", b.err.String())
	}
}

func TestSiteWithoutCaddy(t *testing.T) {
	b := newBlog(t)
	b.image("site_1.raw", "index.html", "1")
	b.fail["systemctl -q is-active caddy.service"] = true
	b.mustUpdate("site")
	b.has("current.raw", "site_1.raw")
	if b.caddy != "" {
		t.Error("swapped the site of a stopped Caddy")
	}
}

func TestSiteFailures(t *testing.T) {
	for _, step := range []string{"download", "swap"} {
		b := newBlog(t)
		b.image("site_1.raw", "index.html", "1")
		b.fail["systemd-sysupdate --component=site update"] = step == "download"
		b.fail["systemctl mount-image --read-only caddy.service "+b.path("site_1.raw")+" /usr/share/blog"] = step == "swap"
		if err := b.update(t.Context(), []string{"site"}); err == nil {
			t.Errorf("%s: no error", step)
		}
		b.has("site_1.raw") // So it's tried again.
	}
}

// A machine that shuts down during the check says nothing about the image.
func TestStopped(t *testing.T) {
	b := newBlog(t)
	b.image("site_1.raw", "index.html", "1")
	ctx, cancel := context.WithCancel(t.Context())
	b.command = func(ctx context.Context, stdout io.Writer, name string, args ...string) error {
		if name == "systemd-dissect" {
			cancel()
		}
		return b.run(ctx, stdout, name, args...)
	}
	if err := b.update(ctx, []string{"site"}); err == nil {
		t.Error("no error")
	}
	b.has("site_1.raw")
}

func TestStatic(t *testing.T) {
	const release = "IMAGE_ID=cpuids\nIMAGE_VERSION=2\n"
	for _, test := range []struct {
		name    string
		files   []string
		problem string
	}{
		{"good", []string{"image-release", release, "cpuids/index.html", "2", "cpuids/a/b", "x"}, ""},
		{"quoted", []string{"image-release", "IMAGE_ID=\"cpuids\"\nIMAGE_VERSION='2'\n", "cpuids/index.html", "2"}, ""},
		{"other site", []string{"image-release", "IMAGE_ID=cheeseboard\nIMAGE_VERSION=2\n", "cpuids/index.html", "2"},
			"it says it is 'cheeseboard 2'"},
		{"old version", []string{"image-release", "IMAGE_ID=cpuids\nIMAGE_VERSION=1\n", "cpuids/index.html", "2"},
			"it says it is 'cpuids 1'"},
		{"no release", []string{"cpuids/index.html", "2"}, "it says it is ''"},
		{"no page", []string{"image-release", release, "cpuids/other.html", "2"}, "it has no cpuids/index.html"},
		{"link", []string{"image-release", release, "cpuids/index.html", "2", "cpuids/key", "->/var/lib/caddy"},
			"it has more than files and directories"},
		{"link outside the site", []string{"image-release", "->/etc/os-release", "cpuids/index.html", "2"},
			"it has more than files and directories"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newBlog(t)
			b.image("cpuids_1.raw", "image-release", "IMAGE_ID=cpuids\nIMAGE_VERSION=1\n", "cpuids/index.html", "1")
			b.mustUpdate("static", "cpuids")
			b.image("cpuids_2.raw", test.files...)
			b.mustUpdate("static", "cpuids")
			if test.problem == "" {
				b.has("cpuids_1.raw", "cpuids_2.raw", "current.raw")
				if want := "systemctl mount-image --read-only caddy.service " + b.path("cpuids_2.raw") +
					" /usr/share/blog-sites/cpuids"; b.calls[len(b.calls)-1] != want {
					t.Errorf("got %q, want %q", b.calls, want)
				}
				return
			}
			b.has("cpuids_1.raw", "current.raw", "refused")
			if got := b.read("refused"); got != "cpuids_2.raw: "+test.problem {
				t.Errorf("refused %q, want %q", got, test.problem)
			}
			if b.caddy != "cpuids_1.raw" {
				t.Errorf("Caddy has %q", b.caddy)
			}
		})
	}
}

// serverImage adds an image of the server, which says it's version inside.
func (b *blog) serverImage(file, inside string) {
	b.t.Helper()
	b.image(file, "usr/lib/os-release", "IMAGE_ID=blog-server\nIMAGE_VERSION="+inside+"\n")
}

// listen stands in for the server: it answers while current.raw is none of the broken images.
func (b *blog) listen(broken ...string) {
	b.t.Helper()
	listener, err := net.Listen("unix", b.socket)
	if err != nil {
		b.t.Fatal(err)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := b.read("current.raw")
		for _, image := range broken {
			if current == b.read(image) {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusFound)
		fmt.Fprintln(w, "moved")
	})}
	go server.Serve(listener)
	b.t.Cleanup(func() { server.Close() })
}

func (b *blog) restarts() int {
	return strings.Count(strings.Join(b.calls, "\n"), "systemctl restart blog-server.service")
}

func TestServer(t *testing.T) {
	b := newBlog(t)
	b.mustUpdate("server") // Nothing published yet.
	if b.restarts() != 0 {
		t.Errorf("started a server without an image: %q", b.calls)
	}
	b.listen("server_3.raw")

	b.serverImage("server_1.raw", "1")
	b.mustUpdate("server")
	b.has("current.raw", "server_1.raw", "used_server_1.raw")
	b.serverImage("server_2.raw", "2")
	b.mustUpdate("server")
	b.has("current.raw", "previous.raw", "server_1.raw", "server_2.raw", "used_server_1.raw", "used_server_2.raw")
	if b.read("current.raw") != b.read("server_2.raw") || b.read("previous.raw") != b.read("server_1.raw") {
		t.Error("not server 2, or not 1 to go back to")
	}
	if b.restarts() != 2 {
		t.Errorf("%d restarts, want 2", b.restarts())
	}
	b.mustUpdate("server")
	if b.restarts() != 2 {
		t.Error("restarted the same server")
	}

	b.serverImage("server_3.raw", "3")
	b.mustUpdate("server")
	if b.read("current.raw") != b.read("server_2.raw") {
		t.Error("the broken server isn't replaced by the previous one")
	}
	if got := b.read("rejected"); got != "server_3.raw" {
		t.Errorf("rejected %q", got)
	}
	before := b.restarts()
	b.mustUpdate("server")
	if b.restarts() != before {
		t.Error("tried the broken server again")
	}

	b.serverImage("server_4.raw", "4")
	b.mustUpdate("server")
	if b.read("current.raw") != b.read("server_4.raw") || b.read("previous.raw") != b.read("server_2.raw") {
		t.Error("not server 4, or not 2 to go back to")
	}
}

func TestFirstServerBroken(t *testing.T) {
	b := newBlog(t)
	b.listen("server_1.raw")
	b.serverImage("server_1.raw", "1")
	b.mustUpdate("server")
	b.has("rejected", "server_1.raw", "used_server_1.raw")
	if last := b.calls[len(b.calls)-1]; last != "systemctl stop blog-server.socket blog-server.service" {
		t.Errorf("last ran %q", last)
	}
}

func TestBothServersBroken(t *testing.T) {
	b := newBlog(t)
	b.serverImage("server_1.raw", "1")
	b.write("current.raw", b.read("server_1.raw"))
	b.serverImage("server_2.raw", "2")
	if err := b.update(t.Context(), []string{"server"}); err == nil {
		t.Error("no error")
	}
}

func TestServerRefused(t *testing.T) {
	for _, test := range []struct{ inside, problem string }{
		{"1", "it says it is 'blog-server 1'"}, // An old image under a newer name.
		{"unsigned", "its signature doesn't check out"},
	} {
		b := newBlog(t)
		if test.inside == "unsigned" {
			b.write("server_2.raw", "unsigned")
		} else {
			b.serverImage("server_2.raw", test.inside)
		}
		b.mustUpdate("server")
		b.has("refused")
		if got := b.read("refused"); got != "server_2.raw: "+test.problem {
			t.Errorf("refused %q, want %q", got, test.problem)
		}
	}
}

// A failed download still brings back a server that stopped answering.
func TestServerWithoutDownload(t *testing.T) {
	b := newBlog(t)
	b.serverImage("server_1.raw", "1")
	if err := os.Link(b.path("server_1.raw"), b.path("current.raw")); err != nil {
		t.Fatal(err)
	}
	b.write("refused", "server_0.raw: x")
	b.fail["systemd-sysupdate --component=server update"] = true
	b.command = func(ctx context.Context, stdout io.Writer, name string, args ...string) error {
		err := b.run(ctx, stdout, name, args...)
		if slices.Contains(args, "restart") {
			b.listen()
		}
		return err
	}
	if err := b.update(t.Context(), []string{"server"}); err == nil {
		t.Error("no error for the download")
	}
	if b.restarts() != 1 {
		t.Errorf("%d restarts, want 1", b.restarts())
	}
	b.has("current.raw", "refused", "server_1.raw")
}
