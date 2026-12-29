// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// commitTimes are when the commits of the OS image's versions were made. The configurations below have such a time as
// their version, and the machine uses the most recent one.
var commitTimes = map[int]string{1: "5", 2: "20"}

// caddyfiles are the test's versions of Caddy's configuration: the blog's own, which also says its version at /config.
// Each change makes it a bad one, in another way.
var caddyfiles = []struct {
	version, key string
	change       func(caddyfile string) string
}{
	{version: "4", key: "caddyfile"}, // Older than the OS image.
	{version: "6", key: "caddyfile"},
	{version: "7", key: "wrong"},
	// `caddy validate` accepts it, but the machine doesn't have the address.
	{version: "8", key: "caddyfile", change: func(s string) string {
		return s + "\nhttp://192.0.2.1:8082 {\n\tbind 192.0.2.1\n\trespond x\n}\n"
	}},
	// Caddy takes it, but it has forgotten the site.
	{version: "9", key: "caddyfile", change: func(s string) string {
		return strings.Replace(s, "\nfcuny.net, ", "\n", 1)
	}},
	{version: "10", key: "caddyfile", change: func(s string) string { return s + "\nnonsense {\n\tnonsense\n}\n" }},
	{version: "11", key: "caddyfile"},
}

// configuration is a version of the blog's Caddyfile.
func configuration(caddyfile, version string, change func(string) string) (string, error) {
	const before = "\timport static cpuids\n"
	config := strings.Replace(caddyfile, before, before+"\thandle /config {\n\t\trespond \"configuration "+version+"\"\n\t}\n", 1)
	if config == caddyfile {
		return "", fmt.Errorf("the Caddyfile has no '%s'", strings.TrimSpace(before))
	}
	if change == nil {
		return config, nil
	}
	changed := change(config)
	if changed == config {
		return "", fmt.Errorf("version %s has nothing wrong with it", version)
	}
	return changed, nil
}

// packCaddyfiles writes the test's configurations, and calls pack for each one.
func (t *test) packCaddyfiles(pack func(dir, key, image string)) {
	caddyfile := string(t.read(filepath.Join(t.blog, "rootfs/etc/caddy/Caddyfile")))
	for _, c := range caddyfiles {
		config, err := configuration(caddyfile, c.version, c.change)
		t.must(err)
		dir := "caddyfiles/" + c.version
		t.write(filepath.Join(t.work, dir, "Caddyfile"), config)
		t.write(filepath.Join(t.work, dir, "image-release"), "IMAGE_ID=caddyfile\nIMAGE_VERSION="+c.version+"\n")
		pack(dir, c.key, "caddyfiles/caddyfile_"+c.version)
	}
}

// askAgain asks a second time, at once, if the connection was closed without an answer, as browsers do. When Caddy
// reloads, it can close a connection that it has just accepted. That's in Caddy itself: it also happens over plain
// HTTP, and with a socket that stays open during the reload.
func askAgain(ask func() (string, error), again *int) (string, error) {
	text, err := ask()
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		*again++
		return ask()
	}
	return text, err
}

// checkCaddyfile updates Caddy's configuration.
func (t *test) checkCaddyfile() {
	const journal = "-u caddyfile-update -u caddyfile-check -u caddy"
	update := func(version string) {
		name := "caddyfile_" + version + ".raw"
		t.publish("caddyfiles/"+name, "caddyfile", name)
		t.update("caddyfile-update.service", journal)
	}
	// uses checks which configuration Caddy has: the OS image's own, without a version.
	uses := func(version string) {
		if got := t.get("/config").body; strings.HasPrefix(got, "configuration") != (version != "") ||
			version != "" && got != "configuration "+version {
			t.journal(journal)
			t.fail("Caddy uses '%s', not configuration '%s'", got, version)
		}
		t.answers("/", "Server 5")
	}
	if !t.succeeds("systemctl is-active -q caddyfile-update.timer") {
		t.fail("the timer of the configuration isn't active")
	}
	// Only the test updates it.
	t.sh("systemctl stop caddyfile-update.timer caddyfile-update.service")
	const caddyPID = "systemctl show -P MainPID caddy"
	pid := t.sh(caddyPID)
	update("4")
	uses("")
	t.statusHas(`^caddyfile +in the OS image +.*success$`)

	again := 0
	seen := during(func() (string, error) {
		return askAgain(func() (string, error) { return page(t.siteNames[0]) }, &again)
	}, func() { update("6") })
	fmt.Printf("During the reload, with %d asked again:\n", again)
	t.onlySaw(seen, "requests failed while Caddy's configuration changed", "Server 5")
	uses("6")
	t.statusHas(`^caddyfile +6 .*success$`)
	for _, bad := range []struct{ version, problem string }{
		{"7", "its signature doesn't check out"}, {"8", "it doesn't work"}, {"9", "it doesn't work"}, {"10", "it doesn't work"},
	} {
		update(bad.version)
		uses("6")
		t.statusHas(`^caddyfile +6 .*success$`, "refused caddyfile_"+bad.version+".raw: "+bad.problem)
	}
	if t.sh(caddyPID) != pid {
		t.fail("Caddy restarted for a configuration")
	}
	fmt.Println(t.sh("journalctl -b -u caddyfile-update -o cat --no-pager | grep -E '^(Refusing|Going back|Caddy uses)'"))

	// As if a new OS image had a Caddy that can't use it any more.
	t.sh("cd /var/lib/blog/caddyfile && ln -f caddyfile_10.raw current.raw && systemctl restart caddy")
	uses("")
	if t.succeeds("test -e /var/lib/blog/caddyfile/current.raw") {
		t.fail("a configuration that Caddy can't start with is still there")
	}
	update("11")
	uses("11")
	if failed := t.sh("systemctl --failed --plain --no-legend"); failed != "" {
		t.journal(journal)
		fmt.Fprintln(os.Stderr, failed)
		t.fail("a unit failed")
	}
}
