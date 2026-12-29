// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

// publish puts an image in the stand-in for the bucket, in a directory with its own SHA256SUMS.
func (t *test) publish(image, dir, name string) {
	data := t.read(filepath.Join(t.work, image))
	bucket := filepath.Join(t.work, "bucket", dir)
	t.write(filepath.Join(bucket, name), string(data))
	t.write(filepath.Join(bucket, "SHA256SUMS"), fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name))
}

// update starts a service that updates something. systemd refuses more than five starts in ten seconds, unless the
// count is reset.
func (t *test) update(service, journal string) {
	if !t.succeeds("systemctl reset-failed " + service + " 2>/dev/null; systemctl start " + service) {
		t.journal(journal)
		t.fail("%s failed", service)
	}
}

// checkSite updates the website's static site.
func (t *test) checkSite() {
	update := func() { t.update("site-update.service", "-u site-update") }
	publish := func(n int) { t.publish(fmt.Sprintf("sites/site-%d.raw", n), "", fmt.Sprintf("site_%d.raw", n)) }
	publish(1)
	update()
	if !t.serves(1) {
		t.fail("Caddy doesn't serve the site it downloaded")
	}
	if t.sh("cat /usr/share/blog/index.html") != strings.TrimRight(string(t.expectedPage), "\n") {
		t.fail("the site isn't Caddy's alone")
	}
	publish(2)
	update()
	publish(3)
	update()
	if !t.serves(1) {
		t.fail("Caddy serves a site that isn't signed with the site key")
	}
	if got := t.sh("cd /var/lib/blog/site && echo site_*"); got != "site_1.raw" {
		t.fail("refused sites weren't deleted: %s", got)
	}
	// Caddy keeps answering while the site changes under it.
	seen := during(func() (string, error) { return page(t.siteNames[0]) }, func() {
		publish(4)
		update()
	})
	fmt.Println("During the swap:")
	t.onlySaw(seen, "requests failed while the site changed", "<p>Site 1</p>", "<p>Site 4</p>")
	if !t.serves(4) {
		t.fail("Caddy doesn't serve the newest site")
	}
	t.expectedPage = []byte("<p>Site 4</p>\n")
}

// serves says if Caddy serves one of the test's static sites.
func (t *test) serves(n int) bool {
	got, err := page(t.siteNames[0])
	return err == nil && got == fmt.Sprintf("<p>Site %d</p>\n", n)
}

const serverUnits = "blog-server.socket blog-server.service"

// checkServer updates the website's server.
func (t *test) checkServer() {
	const journal = "-u server-update -u blog-server"
	update := func(image string, version int) {
		t.publish("servers/server-"+image+".raw", "server", fmt.Sprintf("server_%d.raw", version))
		t.update("server-update.service", journal)
	}
	says := func(version int, message string) {
		if got, err := page(t.siteNames[0]); err != nil || got != fmt.Sprintf("Server %d\n", version) {
			t.journal(journal)
			t.fail("%s: '%s', %v", message, got, err)
		}
	}
	// Only the test updates it: the timer would start a server that the test has stopped.
	t.sh("systemctl stop server-update.timer server-update.service")
	update("wrong", 1)
	if !t.serves(4) {
		t.fail("no static site without a server")
	}
	if t.succeeds("test -e /var/lib/blog/server/current.raw") {
		t.fail("took a server signed with another key")
	}
	update("2", 2)
	says(2, "the server doesn't answer")
	if confined := t.get("/confined").body; confined != "yes\n" {
		t.fail("the server isn't confined: %s", confined)
	}
	t.sh("systemctl stop " + serverUnits)
	if !t.serves(4) {
		t.fail("no static site without the server")
	}
	if code := t.get("/missing").code; code != http.StatusNotFound {
		t.fail("a missing page gives %d without the server", code)
	}
	t.sh("systemctl start blog-server.socket")
	update("2", 3)
	if t.succeeds("test -e /var/lib/blog/server/server_3.raw") {
		t.fail("took an old server under a newer name")
	}
	update("broken", 4)
	says(2, "the previous server isn't back after a broken one")
	if got := t.sh("cat /var/lib/blog/server/rejected"); got != "server_4.raw" {
		t.fail("the broken server isn't rejected: %s", got)
	}
	t.statusHas(`^site +4 .*success$`, `^server +2 .*success$`, `refused server_4.raw: it didn't answer`)
	// No request fails while a good server replaces another.
	seen := during(func() (string, error) { return page(t.siteNames[0]) }, func() { update("5", 5) })
	fmt.Println("During the restart:")
	t.onlySaw(seen, "requests failed while the server restarted", "Server 2", "Server 5")
	says(5, "the new server doesn't answer")
	// The reboot starts it again.
	t.expectedPage = []byte("Server 5\n")
}

// checkStaticSites updates the static sites with their own images.
func (t *test) checkStaticSites() {
	update := func(name string, version int) {
		t.publish(fmt.Sprintf("static/%s-%d.raw", name, version), name, fmt.Sprintf("%s_%d.raw", name, version))
		t.update("image-update@"+name+".service", "-u image-update@"+name+" -u caddy")
	}
	if !t.succeeds("systemctl is-active -q image-update@cheeseboard.timer image-update@cpuids.timer") {
		t.fail("the static sites' timers aren't active")
	}
	// Only the test updates them.
	t.sh("systemctl stop image-update@{cheeseboard,cpuids}.{timer,service}")
	t.answers("/cpuids/", "Module") // From the server, before there is an image.
	const caddyPID = "systemctl show -P MainPID caddy"
	pid := t.sh(caddyPID)
	update("cpuids", 1)
	update("cheeseboard", 1)
	t.answers("/cpuids/", "<p>cpuids-1</p>")
	t.answers("/cpuids/?go-get=1", "Module")
	t.answers("/cpuids/internal", "Module")
	t.answers("/cheeseboard/", "<p>cheeseboard-1</p>")
	t.answers("/cheeseboard/days/", "<p>cheeseboard-1 days</p>")
	t.answers("/", "Server 5")
	for _, path := range []string{"/cheeseboard", "/cheeseboard/days"} {
		if a := t.get(path); a.code != http.StatusPermanentRedirect || a.location != siteURL(t.siteNames[0], path+"/") {
			t.fail("%s gives %d %s", path, a.code, a.location)
		}
	}
	for _, path := range []string{"/cheeseboard/image-release", "/image-release", "/cheeseboard/..%2fimage-release"} {
		if t.get(path).code != http.StatusNotFound {
			t.fail("%s isn't missing", path)
		}
	}
	first := t.get("/cheeseboard/")
	if !strings.HasPrefix(first.header.Get("Cache-Control"), "max-age=600") {
		t.fail("no Cache-Control on a static site")
	}
	for version := 2; version <= 5; version++ {
		update("cheeseboard", version)
		t.answers("/cheeseboard/", "<p>cheeseboard-1</p>")
		if got := t.sh("cd /var/lib/blog/sites/cheeseboard && echo cheeseboard_*"); got != "cheeseboard_1.raw" {
			t.fail("refused image %d wasn't deleted: %s", version, got)
		}
		t.statusHas(`^cheeseboard +1 .*success$`, fmt.Sprintf("refused cheeseboard_%d.raw: ", version))
	}
	fmt.Println(t.sh("journalctl -b -u image-update@cheeseboard -o cat --no-pager | grep Refusing"))
	// The new site replaces the old one while Caddy keeps answering, and browsers notice.
	seen := during(func() (string, error) {
		a, err := ask(siteURL(t.siteNames[0], "/cheeseboard/"), nil)
		if err == nil && a.code >= 400 {
			err = fmt.Errorf("status %d", a.code)
		}
		return a.body, err
	}, func() { update("cheeseboard", 6) })
	fmt.Println("During the swap:")
	t.onlySaw(seen, "requests failed while a static site changed", "<p>cheeseboard-1</p>", "<p>cheeseboard-6</p>")
	t.answers("/cheeseboard/", "<p>cheeseboard-6</p>")
	t.statusHas(`^cheeseboard +6 .*success$`, `^cpuids +1 .*success$`, `^server +5 .*success$`)
	if t.succeeds("test -e /var/lib/blog/sites/cheeseboard/refused") {
		t.fail("a good image leaves a refused one behind")
	}
	etag := first.header.Get("ETag")
	if etag == "" || t.get("/cheeseboard/", "If-None-Match", etag).body != "<p>cheeseboard-6</p>\n" {
		t.fail("a browser with the old page keeps it")
	}
	if t.sh(caddyPID) != pid {
		t.fail("Caddy restarted for a static site")
	}
	t.sh("systemctl stop " + serverUnits)
	t.answers("/cheeseboard/", "<p>cheeseboard-6</p>") // Without the server.
	t.sh("systemctl start blog-server.socket")
}
