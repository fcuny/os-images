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
	// Programs here could reach what listens on the machine itself, so that counts too. Only the resolver may.
	listening := t.sh(`ss -Hltn | awk '{print $4}' | grep -vE '^127\.0\.0\.5[34](%lo)?:53$' | LC_ALL=C sort -u`)
	if listening != "*:443\n*:80" {
		t.fail("listening on more than ports 80 and 443: %s", listening)
	}
	if got := t.sh("stat -c %U:%a /run/caddy /run/caddy/admin.sock"); got != "caddy:700\ncaddy:200" {
		t.fail("others can reach Caddy's API: %s", got)
	}
	if got := t.sh("stat -c %U:%G:%a /run/caddy-read"); got != "caddy:blog-agent:750" {
		t.fail("others can read Caddy's API: %s", got)
	}
	if t.succeeds("ss -Hlun | grep -q ':443 '") {
		t.fail("Caddy offers HTTP/3, which the firewall doesn't let in")
	}
	if got := t.sh("find / -xdev -type f -perm /6000"); got != "" {
		t.fail("setuid or setgid programs:\n%s", got)
	}
	// Every process inherits it from systemd. D-Bus's own service doesn't ask for it.
	if got := t.sh(`for pid in 1 $(systemctl show -P MainPID dbus); do grep NoNewPrivs "/proc/$pid/status"; done | tr -d '\t'`); got != "NoNewPrivs:1\nNoNewPrivs:1" {
		t.fail("programs can gain privileges: %s", got)
	}
	if got := t.sh("cat /proc/sys/kernel/io_uring_disabled"); got != "2" {
		t.fail("io_uring is on: %s", got)
	}
	// The service that locks them waits for the network. The kernel has a module for TLS, which nothing here uses.
	if !t.succeeds(`for _ in $(seq 60); do read -r locked < /proc/sys/kernel/modules_disabled
		[ "$locked" = 1 ] && break; sleep 0.5; done; [ "$locked" = 1 ] && ! modprobe tls 2>/dev/null && [ ! -e /sys/module/tls ]`) {
		t.journal("-u lock-modules")
		t.fail("the kernel still takes modules")
	}
	t.checkStatusTimer()
	t.statusHas(`^os +`+strconv.Itoa(version)+` `, `^failed +nothing$`, `^secure boot +enabled \(user\)$`,
		`^caddy +active since .* UTC$`, `^up since .* UTC$`)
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

const (
	agentTest    = "blog-agent.test" // in the bucket
	agentTailnet = "127.0.0.1:8099"  // the stand-in for Tailscale, in the VM
)

// checkAgent asks the agent its questions, from another device on a stand-in for Tailscale. Both are in the
// agent's own test, which runs in the VM.
func (t *test) checkAgent() {
	if output, status := t.vm.run("systemctl is-active blog-agent && systemd-analyze security --no-pager --threshold=20 blog-agent.service"); status != 0 {
		t.fail("the agent isn't running, or not confined enough:\n%s", output)
	}
	// Nothing in /var can run, so the test goes in memory.
	t.sh("mkdir /run/agent-test; mount -t tmpfs -o exec tmpfs /run/agent-test")
	t.sh("exec 4<>/dev/tcp/10.0.2.2/" + bucketPort + "; printf 'GET /" + agentTest + ` HTTP/1.0\r\n\r\n' >&4
		sed '1,/^\r$/d' <&4 > /run/agent-test/test; chmod +x /run/agent-test/test`)
	output, status := t.vm.run("cd /run/agent-test; BLOG_AGENT_TEST_SERVICE=" + agentTailnet + " HOME=/run/agent-test ./test -test.run '^TestService$' -test.v 2>&1")
	t.write(filepath.Join(t.out, "agent.log"), output+"\n")
	if status != 0 || !strings.Contains(output, "--- PASS: TestService") {
		t.journal("-u blog-agent")
		t.fail("the agent doesn't answer as it should:\n%s", output)
	}
	t.sh("umount /run/agent-test")
	// It has joined, which is when Tailscale would listen on the machine.
	pid := t.sh("systemctl show -P MainPID blog-agent")
	if listening := t.sh("ss -Hltnp | grep 'pid=" + pid + ",' || true"); listening != "" {
		t.fail("the agent listens on the machine: %s", listening)
	}
	want := "CapEff:0000000000000000 NoNewPrivs:1 Seccomp:2"
	if got := t.sh(`echo $(grep -E '^(CapEff|NoNewPrivs|Seccomp):' /proc/` + pid + `/status | tr -d '\t')`); got != want {
		t.fail("the agent has other privileges: %s, not %s", got, want)
	}
	fmt.Println("The agent's memory:", t.sh("systemctl show -P MemoryPeak blog-agent"))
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
func (t *test) checkUpdate() {
	// What the timer starts at 04:00: it downloads, stages and reboots by itself.
	if !t.succeeds("systemctl is-active -q os-update.timer") {
		t.fail("the OS update timer isn't active")
	}
	t.sh("systemctl start --no-block os-update.service")
	t.vm.wait()
	log, _ := t.vm.run("journalctl -b -1 -u os-update --no-pager")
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
