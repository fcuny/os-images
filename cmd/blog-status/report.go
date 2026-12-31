// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fcuny.net/os-images/internal/run"
	"fcuny.net/os-images/internal/secureboot"
	"fcuny.net/os-images/internal/siteimage"
)

type machine struct {
	command   run.Func
	osRelease string
	blog      string // where the images are
	efivars   string // the firmware's variables
}

// report is the page. It starts with the time, because Caddy keeps serving the last page if a new one can't be written.
func (m machine) report(ctx context.Context, now time.Time) string {
	var out strings.Builder
	property := func(name string, unit ...string) string { return m.property(ctx, name, unit...) }
	fmt.Fprintf(&out, "written      %s\n", now.UTC().Format("Mon 2006-01-02 15:04:05 MST"))
	fmt.Fprintf(&out, "up since     %s\n", property("UserspaceTimestamp"))
	fmt.Fprintf(&out, "state        %s\n", property("SystemState"))
	fmt.Fprintf(&out, "failed       %s\n", m.failed(ctx))
	fmt.Fprintf(&out, "secure boot  %s\n", m.secureBoot())
	fmt.Fprintf(&out, "caddy        %s since %s\n", property("ActiveState", "caddy.service"),
		property("ActiveEnterTimestamp", "caddy.service"))
	fmt.Fprintf(&out, "server       %s\n\n", property("ActiveState", "blog-server.socket"))

	row(&out, "PART", "VERSION", "LAST CHECK", "RESULT")
	m.part(ctx, &out, "os", m.osVersion(), "os-update.service", "")
	m.image(ctx, &out, "caddyfile", filepath.Join(m.blog, "caddyfile"), "caddyfile-update.service")
	m.image(ctx, &out, "site", filepath.Join(m.blog, "site"), "site-update.service")
	m.image(ctx, &out, "server", filepath.Join(m.blog, "server"), "server-update.service")
	sites, _ := os.ReadDir(filepath.Join(m.blog, "sites")) // None before their first check.
	for _, site := range sites {
		if site.IsDir() {
			m.image(ctx, &out, site.Name(), filepath.Join(m.blog, "sites", site.Name()),
				"image-update@"+site.Name()+".service")
		}
	}
	return out.String()
}

func row(out io.Writer, name, version, when, result string) {
	fmt.Fprintf(out, "%-12s %-16s %-28s %s\n", name, version, when, result)
}

// part writes a part's version, and the last run of the unit that updates it.
func (m machine) part(ctx context.Context, out io.Writer, name, version, unit, refused string) {
	when, result := m.property(ctx, "ExecMainExitTimestamp", unit), m.property(ctx, "Result", unit)
	if when == "" {
		when, result = "not since boot", ""
	}
	row(out, name, version, when, result)
	if refused != "" {
		fmt.Fprintf(out, "%-12s refused %s\n", "", refused)
	}
}

// image writes a part whose images are in dir.
func (m machine) image(ctx context.Context, out io.Writer, name, dir, unit string) {
	images, _ := siteimage.List(dir, name) // None before the first check.
	version, problem := "none", "it didn't answer"
	if name == "caddyfile" {
		version, problem = "in the OS image", "it doesn't work" // The OS image has its own.
	}
	for _, prefix := range []string{name, siteimage.Used + name} {
		files, _ := siteimage.List(dir, prefix)
		for _, file := range files {
			if siteimage.Same(filepath.Join(dir, file), filepath.Join(dir, siteimage.Current)) {
				version = siteimage.Version(file, prefix)
			}
		}
	}
	refused := read(filepath.Join(dir, "refused"))
	// The server that didn't answer, or the configuration that Caddy or the site doesn't work with (cmd/blog-update).
	if refused == "" && len(images) > 0 && images[0] == read(filepath.Join(dir, "rejected")) {
		refused = images[0] + ": " + problem
	}
	m.part(ctx, out, name, version, unit, refused)
}

// property is one of a unit's, or of systemd itself without a unit.
func (m machine) property(ctx context.Context, name string, unit ...string) string {
	var out bytes.Buffer
	args := append([]string{"show", "--timestamp=utc", "--value", "-p", name}, unit...)
	if err := m.command(ctx, &out, "systemctl", args...); err != nil {
		return "unknown"
	}
	return strings.TrimSpace(out.String())
}

// failed is the names of the units that failed.
func (m machine) failed(ctx context.Context) string {
	var out bytes.Buffer
	if err := m.command(ctx, &out, "systemctl", "list-units", "--failed", "--plain", "--no-legend"); err != nil {
		return "unknown"
	}
	var names []string
	for line := range strings.Lines(out.String()) {
		if fields := strings.Fields(line); len(fields) > 0 {
			names = append(names, fields[0])
		}
	}
	return cmp.Or(strings.Join(names, " "), "nothing")
}

// secureBoot is Secure Boot's state and mode, in the words of bootctl.
func (m machine) secureBoot() string {
	mode, err := secureboot.Read(m.efivars)
	switch {
	case err != nil || mode == secureboot.Unknown:
		return "unknown"
	case mode == secureboot.Disabled:
		return "disabled"
	case mode.Enabled():
		return "enabled (" + mode.String() + ")"
	}
	return "disabled (" + mode.String() + ")"
}

func (m machine) osVersion() string {
	for line := range strings.Lines(read(m.osRelease)) {
		if version, ok := strings.CutPrefix(line, "IMAGE_VERSION="); ok {
			return strings.TrimSpace(version)
		}
	}
	return ""
}

// read is the text of a file, or nothing without one.
func read(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}
