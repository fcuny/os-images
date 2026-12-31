// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	image = "localhost/blog"
	// Where the VM gets its updates from. 10.0.2.2 is the host, as the VM sees it through qemu's user network.
	registry = "10.0.2.2:5000"
	target   = registry + "/blog:latest"
	// The same for the stand-in for the bucket.
	bucketPort = "9000"
	bucketURL  = "http://10.0.2.2:" + bucketPort + "/"

	// Renovate updates them (renovate.json).
	debianImage   = "docker.io/library/debian:forky-slim@sha256:bb5ddb306e3f22778718ecf5a431d5238d01301ff307429a3f0ca9f3fbd0015c"
	registryImage = "docker.io/library/registry:3@sha256:b16f50434f3fc0f545c4b340b166b0d80f229c027859729bff1407396d006586"
)

func (t *test) buildCommands() {
	// Without cgo, they also run in the container that packs the sites. The image command also compiles the
	// ones that run in the images.
	t.must(os.Setenv("CGO_ENABLED", "0"))
	// Root's own cache isn't the test's to fill. The workflow keeps one between runs.
	t.must(os.Setenv("GOCACHE", cmp.Or(os.Getenv("GOCACHE"), filepath.Join(t.work, "go-cache"))))
	if err := t.cmd("go", "build", "-buildvcs=false", "-o", filepath.Join(t.work, "bin")+"/", "./cmd/image", "./cmd/site-image").Run(); err != nil {
		t.fail("building the commands: %v", err)
	}
	// The VM downloads it, and runs it next to the agent (checkAgent). -trimpath is what the image command uses
	// too, so Tailscale is only compiled once.
	if err := t.cmd("go", "test", "-C", filepath.Join(t.root, "cmd/blog-agent"), "-c", "-trimpath", "-o", filepath.Join(t.work, "bucket", agentTest), ".").Run(); err != nil {
		t.fail("building the agent's test: %v", err)
	}
	// Stand-ins for the website's server, in images with the directories that systemd mounts over. The broken
	// one is an empty program.
	for _, n := range []string{"2", "4", "5"} {
		tree := filepath.Join(t.work, "servers", n)
		for _, dir := range []string{"etc", "proc", "sys", "dev", "run", "tmp", "var/tmp", "usr/bin", "usr/lib"} {
			t.must(os.MkdirAll(filepath.Join(tree, dir), 0o755))
		}
		t.write(filepath.Join(tree, "usr/lib/os-release"), "IMAGE_ID=blog-server\nIMAGE_VERSION="+n+"\n")
		program := filepath.Join(tree, "usr/bin/site")
		if n == "4" {
			t.must(os.WriteFile(program, nil, 0o755))
		} else if err := t.cmd("go", "build", "-buildvcs=false", "-ldflags", "-X main.version="+n, "-o", program, "./cmd/test-sealed/server").Run(); err != nil {
			t.fail("building the test server: %v", err)
		}
	}
}

// makeKeys puts the certificates of new keys over the real ones, in a copy of images/blog.
func (t *test) makeKeys() {
	t.must(os.CopyFS(t.blog, os.DirFS(filepath.Join(t.root, "images/blog"))))
	// The firmware's keys, the ones of the sites that the image trusts, and one it doesn't.
	for _, name := range []string{"ours", "other", "site", "cheeseboard", "cpuids", "caddyfile", "wrong"} {
		t.output("making a key", "openssl", "req", "-new", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2",
			"-subj", "/CN=os-images test "+name+"/", "-keyout", t.key(name), "-out", t.certificate(name))
	}
	t.copy(t.certificate("ours"), filepath.Join(t.blog, "secureboot.crt"))
	t.copy(t.certificate("ours"), filepath.Join(t.out, "secureboot.crt"))
	for _, name := range []string{"site", "cheeseboard", "cpuids", "caddyfile"} {
		t.copy(t.certificate(name), filepath.Join(t.blog, name+"-signing.crt"))
	}
	t.output("making a key", "openssl", "genrsa", "-out", t.key("pcr"), "2048")
	t.output("making a key", "openssl", "rsa", "-in", t.key("pcr"), "-pubout", "-out", filepath.Join(t.blog, "pcr-signing.pem"))
	// The test's registry, which serves updates over plain HTTP.
	t.write(filepath.Join(t.blog, "rootfs/etc/containers/registries.conf.d/50-test-registry.conf"),
		fmt.Sprintf("[[registry]]\nlocation = %q\ninsecure = true\n", registry))
}

func (t *test) key(name string) string         { return filepath.Join(t.work, name+".key") }
func (t *test) certificate(name string) string { return filepath.Join(t.work, name+".crt") }

// makeImages packs the test's sites and servers. The pack lines are DIRECTORY KEY IMAGE.
func (t *test) makeImages() {
	var packs []string
	pack := func(dir, key, image string) {
		packs = append(packs, fmt.Sprintf("site-image pack %s %s.key %s.crt %s.raw", dir, key, key, image))
	}
	// Sites 1 and 4 are signed with the site key, 2 isn't signed at all, and 3 is signed with a key that the
	// image doesn't trust.
	for n := range 4 {
		site := strconv.Itoa(n + 1)
		t.write(filepath.Join(t.work, "sites", site, "index.html"), "<p>Site "+site+"</p>\n")
	}
	definitions, err := filepath.Glob(filepath.Join(t.root, "cmd/site-image/site.repart.d/[12]*"))
	t.must(err)
	for _, file := range definitions {
		t.copy(file, filepath.Join(t.work, "sites/unsigned.d", filepath.Base(file)))
	}
	pack("sites/1", "site", "sites/site-1")
	packs = append(packs, "systemd-repart --no-pager --empty=create --size=auto --dry-run=no --definitions=sites/unsigned.d"+
		" --root=sites/2 sites/site-2.raw >/dev/null")
	pack("sites/3", "wrong", "sites/site-3")
	pack("sites/4", "site", "sites/site-4")
	pack("servers/2", "site", "servers/server-2")
	pack("servers/4", "site", "servers/server-broken")
	pack("servers/5", "site", "servers/server-5")
	pack("servers/2", "wrong", "servers/server-wrong")
	// The static sites with their own images, as SITE-VERSION. Each cheeseboard but 1 and 6 has one thing
	// wrong: 2 is signed with a key that the image doesn't trust, 3 is cpuids under another name, 4 has a link,
	// and 5 says it's an older version.
	for _, site := range []struct{ name, id, version, key string }{
		{"cheeseboard-1", "cheeseboard", "1", "cheeseboard"},
		{"cheeseboard-2", "cheeseboard", "2", "wrong"},
		{"cheeseboard-3", "cpuids", "3", "cpuids"},
		{"cheeseboard-4", "cheeseboard", "4", "cheeseboard"},
		{"cheeseboard-5", "cheeseboard", "1", "cheeseboard"},
		{"cheeseboard-6", "cheeseboard", "6", "cheeseboard"},
		{"cpuids-1", "cpuids", "1", "cpuids"},
	} {
		tree := filepath.Join(t.work, "static", site.name)
		t.write(filepath.Join(tree, "image-release"), "IMAGE_ID="+site.id+"\nIMAGE_VERSION="+site.version+"\n")
		t.write(filepath.Join(tree, site.id, "index.html"), "<p>"+site.name+"</p>\n")
		t.write(filepath.Join(tree, site.id, "days/index.html"), "<p>"+site.name+" days</p>\n")
		if site.name == "cheeseboard-4" {
			t.must(os.Symlink("/etc/passwd", filepath.Join(tree, "cheeseboard/link")))
		}
		pack("static/"+site.name, site.key, "static/"+site.name)
	}
	t.packCaddyfiles(pack)
	// The container has no certificates: apt takes the host's.
	t.logged("sites.log", "building the test sites", "podman", "run", "--rm",
		"-v", t.command("site-image")+":/usr/local/bin/site-image:ro",
		"-v", filepath.Join(t.root, "images/apt")+":/run/apt:ro", "-v", t.work+":/w", "-w", "/w",
		"-v", "/etc/ssl/certs/ca-certificates.crt:/run/ca-certificates.crt:ro", "-e", "APT_CONFIG=/run/apt/mounted-ca.conf",
		debianImage, "sh", "-c", "set -e\napt-get update -q\n"+
			"apt-get install -y -q --no-install-recommends systemd-repart erofs-utils libcryptsetup12\n"+strings.Join(packs, "\n"))
}

// serveBucket serves what the VM downloads: a stand-in for the bucket, on the host.
func (t *test) serveBucket() (stop func()) {
	for _, dir := range []string{"", "server", "cheeseboard", "cpuids", "caddyfile"} {
		t.write(filepath.Join(t.work, "bucket", dir, "SHA256SUMS"), "")
	}
	log, err := os.Create(filepath.Join(t.out, "bucket.log"))
	t.must(err)
	listener, err := net.Listen("tcp", "127.0.0.1:"+bucketPort)
	t.must(err)
	files := http.FileServer(http.Dir(filepath.Join(t.work, "bucket")))
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(log, time.Now().Format(time.TimeOnly), r.Method, r.URL)
		files.ServeHTTP(w, r)
	})}
	go server.Serve(listener)
	return func() {
		server.Close()
		log.Close()
	}
}

// build builds and seals a version of the blog image.
func (t *test) build(version int) {
	v := strconv.Itoa(version)
	t.step("Building version " + v)
	t.logged("build-v"+v+".log", "building version "+v, t.command("image"), "build", t.blog, image+"-unsealed:v"+v,
		"--build-arg", "BASE=localhost/base-no-initramfs", "--build-arg", "IMAGE_VERSION="+v,
		"--build-arg", "COMMIT_TIME="+commitTimes[version])
	t.step("Sealing version " + v)
	t.logged("seal-v"+v+".log", "sealing version "+v, t.command("image"), "seal", image+"-unsealed:v"+v, t.blog, image+":v"+v,
		t.key("ours"), t.key("pcr"))
}

func (t *test) checkSBOM() {
	path := filepath.Join(t.out, "sbom.spdx.json")
	file, err := os.Create(path)
	t.must(err)
	defer file.Close()
	log, err := os.Create(filepath.Join(t.out, "sbom.log"))
	t.must(err)
	defer log.Close()
	cmd := t.cmd(t.command("image"), "sbom", image+":v1")
	cmd.Stdout, cmd.Stderr = file, log
	if err := cmd.Run(); err != nil {
		printTail(log.Name(), 40)
		t.fail("writing the SBOM: %v", err)
	}
	var sbom struct{ Packages []struct{ Name string } }
	t.must(json.Unmarshal(t.read(path), &sbom))
	// A package of Debian, and a crate in the compiled bootc.
	for _, name := range []string{"systemd", "bootc-lib"} {
		if !slices.ContainsFunc(sbom.Packages, func(p struct{ Name string }) bool { return p.Name == name }) {
			t.fail("the SBOM doesn't have %s", name)
		}
	}
}

// publishUpdate puts version 2 in the registry that the VM updates from.
func (t *test) publishUpdate() {
	t.output("starting the registry", "podman", "run", "-d", "-q", "--name", "test-registry", "-p", "5000:5000", registryImage)
	t.output("publishing version 2", "podman", "push", "-q", "--tls-verify=false", image+":v2", "localhost:5000/blog:latest")
	var info struct{ LayersData []struct{ Size int64 } }
	t.must(json.Unmarshal(t.output("looking at version 2", "skopeo", "inspect", "--tls-verify=false",
		"docker://localhost:5000/blog:latest"), &info))
	fmt.Println("Compressed layers, in MiB:")
	var total int64
	for _, layer := range info.LayersData {
		fmt.Printf("%.1f ", float64(layer.Size)/(1<<20))
		total += layer.Size
	}
	fmt.Printf("\ntotal %.1f\n", float64(total)/(1<<20))
}

// removeRegistry also works when the test is told to stop.
func (t *test) removeRegistry() {
	exec.CommandContext(context.WithoutCancel(t.ctx), "podman", "rm", "-f", "test-registry").Run()
}
