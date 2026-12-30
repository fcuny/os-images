// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// check checks that the VM booted a version of the image as it should.
func (t *test) check(version int) {
	if status, _ := t.vm.run("bootctl status 2>/dev/null"); !strings.Contains(status, "Secure Boot: enabled (user)") {
		t.fail("Secure Boot isn't enabled")
	}
	if t.sh("findmnt -no SOURCE /var") != "/dev/mapper/var" {
		t.fail("/var isn't the encrypted volume")
	}
	if failed := t.sh("systemctl --failed --plain --no-legend"); failed != "" {
		output, _ := t.vm.run("journalctl -b -p warning --no-pager | tail -60")
		fmt.Fprintln(os.Stderr, output)
		t.fail("failed units: %s", failed)
	}
	t.checkBlog(version)
	log, err := os.OpenFile(filepath.Join(t.out, "journal.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	t.must(err)
	defer log.Close()
	fmt.Fprintln(log, t.sh("journalctl -b -p warning --no-pager -o short-monotonic"))
	fmt.Println(t.sh("systemd-analyze time | head -1; free -m"))
}

func (t *test) checkBlog(version int) {
	if t.siteNames == nil {
		t.siteNames = siteNames(string(t.read(filepath.Join(t.blog, "rootfs/etc/caddy/Caddyfile"))))
		if len(t.siteNames) == 0 {
			t.fail("no site name in the Caddyfile")
		}
		t.expectedPage = t.read(filepath.Join(t.blog, "rootfs/usr/share/blog/index.html"))
	}
	for _, name := range t.siteNames {
		// Caddy signs the certificates in the background as it starts.
		var got string
		var err error
		for range 20 {
			if got, err = page(name); err == nil {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			t.fail("no answer over HTTPS for %s: %v", name, err)
		}
		if got != string(t.expectedPage) {
			t.fail("not the expected page for %s: '%s', not '%s'", name, got, t.expectedPage)
		}
		redirect, err := ask("http://"+name+"/", nil)
		if err != nil || redirect.code != http.StatusPermanentRedirect || redirect.location != "https://"+name+"/" {
			t.fail("port 80 doesn't redirect %s to HTTPS: %d %s, %v", name, redirect.code, redirect.location, err)
		}
	}
	if got := t.sh(`. /etc/os-release; echo "$IMAGE_ID $IMAGE_VERSION"`); got != fmt.Sprint("blog ", version) {
		t.fail("not blog version %d: %s", version, got)
	}
	// Caddy warns that the test's shell has no HOME.
	caddy := caddyVersion(string(t.read(filepath.Join(t.root, "images/blog/Containerfile"))))
	if got, _, _ := strings.Cut(t.sh("caddy version 2>/dev/null"), " "); caddy == "" || got != caddy {
		t.fail("not Caddy '%s': %s", caddy, got)
	}
	if t.succeeds("touch /etc/test 2>/dev/null") {
		t.fail("/etc is writable")
	}
	// This is why /etc is read-only: an extension can be merged over it, and taken off again.
	if output, status := t.vm.run(`set -e; ext=/run/confexts/test/etc; mkdir -p $ext/extension-release.d
		echo ID=_any > $ext/extension-release.d/extension-release.test; echo merged > $ext/test
		systemd-confext merge; grep -qx merged /etc/test; test -s /etc/caddy/Caddyfile
		systemd-confext unmerge; test ! -e /etc/test; rm -r /run/confexts/test`); status != 0 {
		t.fail("a configuration extension can't be merged over /etc: %s", output)
	}
	// systemd-resolved answers for _gateway itself, so this needs nothing outside the VM.
	if output, status := t.vm.run("getent -s dns hosts _gateway && resolvectl dns | grep 10.0.2.3"); status != 0 {
		t.fail("no name resolution: %s", output)
	}
	listening := t.sh(`ss -Hltn | awk '{print $4}' | grep -vE '^(127\.|\[::1\])' | LC_ALL=C sort -u`)
	if listening != "*:443\n*:80" {
		t.fail("listening on more than ports 80 and 443: %s", listening)
	}
	if t.succeeds("ss -Hlun | grep -q ':443 '") {
		t.fail("Caddy offers HTTP/3, which the firewall doesn't let in")
	}
	if got := t.sh("cat /proc/sys/kernel/io_uring_disabled"); got != "2" {
		t.fail("io_uring is on: %s", got)
	}
	t.checkStatusTimer()
	t.statusHas(`^os +`+strconv.Itoa(version)+` `, `^failed +nothing$`, `^caddy +active since .* UTC$`, `^up since .* UTC$`)
	if got := t.sh("stat -c %U:%a /var/lib/caddy"); got != "caddy:700" {
		t.fail("Caddy's directory isn't its own: %s", got)
	}
}

var siteLine = regexp.MustCompile(`(?m)^([a-z0-9., -]+) \{$`)

// siteNames are the names of the site in the Caddyfile. One line has all of them, separated by commas.
func siteNames(caddyfile string) []string {
	line := siteLine.FindStringSubmatch(caddyfile)
	if line == nil {
		return nil
	}
	return strings.Fields(strings.ReplaceAll(line[1], ",", " "))
}

func caddyVersion(containerfile string) string {
	for line := range strings.Lines(containerfile) {
		if version, ok := strings.CutPrefix(line, "ARG CADDY_VERSION="); ok {
			return strings.TrimSpace(version)
		}
	}
	return ""
}

// checkSandbox checks that Caddy can do little on the machine, and that systemd starts it again when it dies.
func (t *test) checkSandbox() {
	// systemd scores a unit from 0 to 10. The threshold is ten times that. Caddy's package alone gets 8.8.
	if output, status := t.vm.run("systemd-analyze security --no-pager --threshold=20 caddy.service"); status != 0 {
		t.fail("Caddy isn't confined enough:\n%s", output)
	}
	const caddyPID = "systemctl show -P MainPID caddy"
	pid := t.sh(caddyPID)
	// Only CAP_NET_BIND_SERVICE, no new privileges, and a filter for system calls.
	want := "CapEff:0000000000000400 NoNewPrivs:1 Seccomp:2"
	if got := t.sh(`echo $(grep -E '^(CapEff|NoNewPrivs|Seccomp):' /proc/` + pid + `/status | tr -d '\t')`); got != want {
		t.fail("Caddy has other privileges: %s, not %s", got, want)
	}
	before := t.get("/").body
	t.sh("systemctl kill --kill-whom=main -s KILL caddy")
	for range 20 {
		time.Sleep(time.Second)
		if got, err := page(t.siteNames[0]); err == nil && got == before {
			if t.sh(caddyPID) == pid {
				t.fail("Caddy is still the same process")
			}
			return
		}
	}
	t.journal("-u caddy")
	t.fail("Caddy doesn't come back when it dies")
}

// checkStatusTimer checks that the status page is there after a boot, without anyone starting its service.
func (t *test) checkStatusTimer() {
	if !t.succeeds("systemctl is-active -q status.timer") {
		t.fail("the timer of the status page isn't active")
	}
	var page answer
	for range 30 {
		if page = t.get("/status"); page.code == http.StatusOK {
			break
		}
		time.Sleep(time.Second)
	}
	if page.code != http.StatusOK || page.header.Get("Content-Type") != "text/plain; charset=utf-8" ||
		page.header.Get("Cache-Control") != "no-store" {
		t.journal("-u status -u caddy")
		t.fail("not the status page: %d %v %s", page.code, page.header, page.body)
	}
}

// statusHas checks that a new status page has a line for each pattern.
func (t *test) statusHas(patterns ...string) {
	// A run that the timer started before now could miss what the test just did, so this one starts after it.
	t.sh("systemctl stop status.timer status.service")
	t.update("status.service", "-u status")
	page := t.get("/status")
	if page.code != http.StatusOK {
		t.fail("no status page: %d %s", page.code, page.body)
	}
	if pattern := missing(page.body, patterns); pattern != "" {
		t.fail("the status page has no '%s': %s", pattern, page.body)
	}
}

// missing is the first pattern that no line of the text matches.
func missing(text string, patterns []string) string {
	for _, pattern := range patterns {
		if !regexp.MustCompile("(?m)" + pattern).MatchString(text) {
			return pattern
		}
	}
	return ""
}

func (t *test) checkMarker(after string) {
	if got, _ := t.vm.run("cat /var/lib/marker"); got != "kept" {
		t.fail("/var lost its files in %s", after)
	}
}

// checkUpdate updates the VM to version 2.
// modules prints the loaded kernel modules.
func (t *test) modules(when string) {
	fmt.Println("MODULES "+when+":", t.sh(`echo $(cut -d" " -f1 /proc/modules | sort)`))
}

func (t *test) checkUpdate() {
	// What the timer starts at 04:00: it downloads, stages and reboots by itself.
	if !t.succeeds("systemctl is-active -q os-update.timer") {
		t.fail("the OS update timer isn't active")
	}
	t.modules("before the update")
	t.sh(`systemd-run -q --unit=modlog sh -c 'while sleep 0.3; do cut -d" " -f1 /proc/modules | sort > /var/lib/mods.new && mv /var/lib/mods.new /var/lib/mods; done'`)
	t.sh("systemctl start --no-block os-update.service")
	t.vm.wait()
	log, _ := t.vm.run("journalctl -b -1 -u os-update --no-pager")
	fmt.Println("MODULES during the update:", t.sh("echo $(cat /var/lib/mods)"))
	t.write(filepath.Join(t.out, "upgrade.log"), log+"\n")
	t.check(2)
	t.checkMarker("an update")
	const bootID = "cat /proc/sys/kernel/random/boot_id"
	before := t.sh(bootID)
	if !t.succeeds("systemctl start os-update.service") {
		t.journal("-u os-update")
		t.fail("os-update.service failed with no update")
	}
	if t.sh(bootID) != before {
		t.fail("rebooted with no update")
	}
}
