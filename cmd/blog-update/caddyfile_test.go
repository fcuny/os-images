// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// caddy stands in for the running Caddy. What a configuration does is in its text:
//   - unusable: Caddy doesn't load it
//   - silent: the site doesn't answer
//   - empty: it does, with nothing
//   - no API: Caddy's API doesn't answer, so nothing can be loaded after it
type caddy struct {
	*blog
	config string // the one it uses
}

func newCaddy(t *testing.T, builtIn string) *caddy {
	c := &caddy{blog: newBlog(t), config: "built-in"}
	c.osRelease = filepath.Join(t.TempDir(), "os-release")
	if err := os.WriteFile(c.osRelease, []byte("ID=debian\nBLOG_COMMIT_TIME="+builtIn+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	answer := func(broken string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if strings.Contains(c.config, broken) {
				w.WriteHeader(http.StatusBadGateway)
			}
			if !strings.Contains(c.config, "empty") {
				io.WriteString(w, "a page")
			}
		})
	}
	site, api := httptest.NewTLSServer(answer("silent")), httptest.NewServer(answer("no API"))
	t.Cleanup(site.Close)
	t.Cleanup(api.Close)
	c.caddyAddress = func(address string) (string, string) {
		switch address {
		case "fcuny.net:443":
			return "tcp", site.Listener.Addr().String()
		case "caddy-api:80":
			return "tcp", api.Listener.Addr().String()
		}
		t.Errorf("asks %s", address)
		return "tcp", ""
	}
	run := c.command
	c.command = func(ctx context.Context, stdout io.Writer, name string, args ...string) error {
		if err := run(ctx, stdout, name, args...); err != nil {
			return err
		}
		switch call := name + " " + strings.Join(args, " "); {
		case call == "systemctl reload caddy.service":
			if strings.Contains(c.config, "no API") || strings.Contains(c.current(), "unusable") {
				return errors.New("doesn't reload")
			}
			c.config = c.current()
		case call == "systemctl restart caddy.service":
			c.config = c.current()
		case name == "setpriv":
			data, err := os.ReadFile(strings.TrimPrefix(args[len(args)-1], "--config="))
			if err != nil || strings.Contains(string(data), "unusable") {
				return errors.New("not valid")
			}
		}
		return nil
	}
	return c
}

// current is the configuration that a new process in Caddy's service sees.
func (c *caddy) current() string {
	data, err := os.ReadFile(filepath.Join(c.read("current.raw"), "Caddyfile"))
	if err != nil {
		return "built-in"
	}
	return string(data)
}

func (c *caddy) publish(version, config string) {
	c.image("caddyfile_"+version+".raw", "image-release", "IMAGE_ID=caddyfile\nIMAGE_VERSION="+version+"\n", "Caddyfile", config)
}

func (c *caddy) count(call string) (count int) {
	for _, got := range c.calls {
		if got == call {
			count++
		}
	}
	return count
}

func (c *caddy) uses(config string) {
	c.t.Helper()
	if c.config != config || c.current() != config {
		c.t.Errorf("Caddy uses %q, and %q at its next start, want %q\n%s", c.config, c.current(), config, &c.err)
	}
}

const reloadCaddy = "systemctl reload caddy.service"

func TestCaddyfile(t *testing.T) {
	c := newCaddy(t, "5")
	c.mustUpdate("caddyfile") // Nothing published yet.
	c.publish("4", "older")
	c.mustUpdate("caddyfile")
	c.publish("5", "the same commit")
	c.mustUpdate("caddyfile")
	c.uses("built-in")
	if c.count(reloadCaddy) != 0 {
		t.Errorf("loaded a configuration that isn't newer than the OS image's: %q", c.calls)
	}

	c.publish("10", "ten")
	c.mustUpdate("caddyfile")
	c.uses("ten")
	c.publish("11", "eleven")
	c.mustUpdate("caddyfile")
	c.uses("eleven")
	c.mustUpdate("caddyfile")
	if got := c.count(reloadCaddy); got != 2 {
		t.Errorf("%d reloads, want 2", got)
	}
	// systemd-sysupdate deletes old images by name. The one in use must stay.
	if err := os.Remove(c.path("caddyfile_11.raw")); err != nil {
		t.Fatal(err)
	}
	c.uses("eleven")
	c.publish("12", "unusable")
	c.mustUpdate("caddyfile")
	c.uses("eleven")
	// The version in use, and the one that didn't work until the next change.
	c.has("caddyfile_10.raw", "caddyfile_12.raw", "caddyfile_4.raw", "caddyfile_5.raw", "current.raw", "previous.raw", "rejected",
		"used_caddyfile_11.raw", "used_caddyfile_12.raw")
	c.publish("13", "thirteen")
	c.mustUpdate("caddyfile")
	c.uses("thirteen")
	if used, _ := filepath.Glob(c.path("used_*")); len(used) != 2 || filepath.Base(used[0]) != "used_caddyfile_11.raw" {
		t.Errorf("kept %q", used)
	}
}

func TestCaddyfileGoesBack(t *testing.T) {
	for _, bad := range []struct {
		config  string
		reloads int // with the one to go back
		restart int
	}{
		{"unusable", 1, 0}, // Caddy keeps the old one by itself.
		{"silent", 2, 0},
		{"empty", 2, 0},
		{"no API", 2, 1},
	} {
		for _, before := range []string{"built-in", "good"} {
			t.Run(bad.config+" after "+before, func(t *testing.T) {
				c := newCaddy(t, "5")
				if before != "built-in" {
					c.publish("6", before)
					c.mustUpdate("caddyfile")
				}
				c.calls = nil
				c.publish("7", bad.config)
				c.mustUpdate("caddyfile")
				c.uses(before)
				if got := c.read("rejected"); got != "caddyfile_7.raw" {
					t.Errorf("rejected %q", got)
				}
				c.mustUpdate("caddyfile") // It isn't tried again.
				if reloads, restarts := c.count(reloadCaddy), c.count("systemctl restart caddy.service"); reloads != bad.reloads || restarts != bad.restart {
					t.Errorf("%d reloads and %d restarts, want %d and %d", reloads, restarts, bad.reloads, bad.restart)
				}
				c.publish("8", "fixed")
				c.mustUpdate("caddyfile")
				c.uses("fixed")
			})
		}
	}
}

// A site that didn't answer before says nothing about the configuration, which can be what repairs it.
func TestCaddyfileWithoutSite(t *testing.T) {
	c := newCaddy(t, "5")
	c.config = "silent"
	c.publish("6", "silent too")
	c.mustUpdate("caddyfile")
	c.uses("silent too")
}

// caddyfile-check.service looks at it when Caddy starts.
func TestCaddyfileWithoutCaddy(t *testing.T) {
	c := newCaddy(t, "5")
	c.fail["systemctl -q is-active caddy.service"] = true
	c.publish("6", "six")
	c.mustUpdate("caddyfile")
	c.has("caddyfile_6.raw", "current.raw", "used_caddyfile_6.raw")
	if c.count(reloadCaddy) != 0 {
		t.Error("reloads a stopped Caddy")
	}
}

func TestCaddyfileRefused(t *testing.T) {
	const release = "IMAGE_ID=caddyfile\nIMAGE_VERSION=6\n"
	for problem, files := range map[string][]string{
		"it says it is 'site 6'":                 {"image-release", "IMAGE_ID=site\nIMAGE_VERSION=6\n", "Caddyfile", "x"},
		"it says it is ''":                       {"Caddyfile", "x"},
		"it says it is version '4'":              {"image-release", "IMAGE_ID=caddyfile\nIMAGE_VERSION=4\n", "Caddyfile", "x"},
		"it has no Caddyfile":                    {"image-release", release},
		"it has more than files and directories": {"image-release", release, "Caddyfile", "->/var/lib/caddy/key"},
		"its signature doesn't check out":        nil,
	} {
		c := newCaddy(t, "3")
		if files == nil {
			c.write("caddyfile_6.raw", "unsigned")
		} else {
			c.image("caddyfile_6.raw", files...)
		}
		c.mustUpdate("caddyfile")
		c.has("refused")
		c.uses("built-in")
		if got := c.read("refused"); got != "caddyfile_6.raw: "+problem {
			t.Errorf("refused %q, want %q", got, problem)
		}
	}
}

// Told to stop during a reload, it says nothing about the configuration, and tries again the next time.
func TestCaddyfileStopped(t *testing.T) {
	c := newCaddy(t, "5")
	c.publish("6", "six")
	run := c.command
	ctx, cancel := context.WithCancel(t.Context())
	c.command = func(ctx context.Context, stdout io.Writer, name string, args ...string) error {
		if slices.Contains(args, "reload") {
			cancel()
		}
		return run(ctx, stdout, name, args...)
	}
	if err := c.update(ctx, []string{"caddyfile"}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	c.has("caddyfile_6.raw", "used_caddyfile_6.raw")
}

func TestCheckCaddyfile(t *testing.T) {
	for _, test := range []struct {
		name, version, config string
		kept                  bool
	}{
		{"good", "6", "six", true},
		{"older than the OS image", "4", "four", false},
		{"as old as the OS image", "5", "five", false},
		{"unusable", "6", "unusable", false},
	} {
		c := newCaddy(t, "5")
		c.mustUpdate("caddyfile", "check") // There is none.
		c.publish(test.version, test.config)
		if err := os.Link(c.path("caddyfile_"+test.version+".raw"), c.path("current.raw")); err != nil {
			t.Fatal(err)
		}
		c.mustUpdate("caddyfile", "check")
		if kept := c.current() == test.config; kept != test.kept {
			t.Errorf("%s: kept is %t\n%s", test.name, kept, &c.err)
		}
		for _, call := range c.calls {
			if strings.Contains(call, "caddy validate") && !strings.HasPrefix(call, "setpriv --reuid=caddy ") {
				t.Errorf("%s: not as Caddy's user: %s", test.name, call)
			}
		}
	}

	c := newCaddy(t, "5")
	c.write("current.raw", "unsigned") // This OS image doesn't trust its key.
	c.mustUpdate("caddyfile", "check")
	c.has()

	c = newCaddy(t, "5")
	c.osRelease = "/nonexistent"
	c.write("current.raw", "unsigned")
	if err := c.update(t.Context(), []string{"caddyfile", "check"}); err == nil {
		t.Error("no error without a version of the OS image")
	}
	c.has() // Caddy still starts.
}

func TestLocalCaddy(t *testing.T) {
	for address, want := range map[string]string{
		"fcuny.net:443": "tcp 127.0.0.1:443",
		"caddy-api:80":  "unix /run/caddy/admin.sock",
	} {
		if network, local := localCaddy(address); network+" "+local != want {
			t.Errorf("%s is at %s %s, want %s", address, network, local, want)
		}
	}
}
