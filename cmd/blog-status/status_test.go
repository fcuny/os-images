// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.txt")
	for _, text := range []string{"a long report\n", "short\n"} {
		if err := replace(path, text); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != text {
			t.Errorf("got %q, %v, want %q", got, err, text)
		}
	}
	// Caddy is another user.
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("got %v, %v", info.Mode(), err)
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Errorf("it leaves %v", files)
	}
	if err := replace(filepath.Join(path, "status.txt"), ""); err == nil {
		t.Error("no error without a directory")
	}
}

// systemctl answers with the properties of systemd and of the units, as UNIT.PROPERTY.
func systemctl(properties map[string]string, failed string) func(context.Context, io.Writer, string, ...string) error {
	return func(_ context.Context, stdout io.Writer, name string, args ...string) error {
		if name != "systemctl" {
			return errors.New("not systemctl: " + name)
		}
		if args[0] == "list-units" {
			io.WriteString(stdout, failed)
			return nil
		}
		key := args[4]
		if len(args) > 5 {
			key = args[5] + "." + key
		}
		if properties[key] == "error" {
			return errors.New("no answer")
		}
		fmt.Fprintln(stdout, properties[key])
		return nil
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// firmware writes the firmware's variables, as Linux shows them.
func firmware(t *testing.T, dir string, variables map[string]string) {
	t.Helper()
	for name, value := range variables {
		write(t, filepath.Join(dir, name+"-8be4df61-93ca-11d2-aa0d-00e098032b8c"), "\x06\x00\x00\x00"+value)
	}
}

func TestSecureBoot(t *testing.T) {
	const off, on = "\x00", "\x01"
	for want, variables := range map[string]map[string]string{
		"enabled (user)":     {"SecureBoot": on, "SetupMode": off},
		"enabled (deployed)": {"SecureBoot": on, "SetupMode": off, "DeployedMode": on},
		"disabled (setup)":   {"SecureBoot": off, "SetupMode": on},
		"disabled (audit)":   {"SecureBoot": off, "SetupMode": on, "AuditMode": on},
		"disabled":           {"SecureBoot": off, "SetupMode": off},
		"unknown":            {"SecureBoot": on, "SetupMode": on},
	} {
		dir := t.TempDir()
		firmware(t, dir, variables)
		if got := (machine{efivars: dir}).secureBoot(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := (machine{efivars: t.TempDir()}).secureBoot(); got != "unknown" {
		t.Errorf("got %q without variables", got)
	}
}

func TestReport(t *testing.T) {
	dir := t.TempDir()
	firmware(t, dir+"/efivars", map[string]string{"SecureBoot": "\x01", "SetupMode": "\x00"})
	write(t, dir+"/os-release", "ID=debian\nIMAGE_ID=blog\nIMAGE_VERSION=8\n")
	write(t, dir+"/site/site_9.raw", "9")
	write(t, dir+"/site/site_10.raw", "10")
	if err := os.Symlink("site_9.raw", dir+"/site/current.raw"); err != nil {
		t.Fatal(err)
	}
	write(t, dir+"/site/refused", "site_11.raw: its signature doesn't check out\n")
	write(t, dir+"/server/server_2.raw", "2")
	write(t, dir+"/server/server_4.raw", "4")
	if err := os.Link(dir+"/server/server_2.raw", dir+"/server/current.raw"); err != nil {
		t.Fatal(err)
	}
	write(t, dir+"/server/rejected", "server_4.raw\n")
	write(t, dir+"/sites/cpuids/x", "")
	write(t, dir+"/caddyfile/caddyfile_7.raw", "7")
	write(t, dir+"/caddyfile/rejected", "caddyfile_7.raw\n")

	const when = "Mon 2026-12-28 19:13:41 UTC"
	m := machine{osRelease: dir + "/os-release", blog: dir, efivars: dir + "/efivars", command: systemctl(map[string]string{
		"UserspaceTimestamp": when, "SystemState": "degraded",
		"caddy.service.ActiveState": "active", "caddy.service.ActiveEnterTimestamp": when,
		"blog-server.socket.ActiveState":            "active",
		"os-update.service.Result":                  "success",
		"site-update.service.ExecMainExitTimestamp": when, "site-update.service.Result": "success",
		"server-update.service.ExecMainExitTimestamp": when, "server-update.service.Result": "exit-code",
		"image-update@cpuids.service.ExecMainExitTimestamp": "error", "image-update@cpuids.service.Result": "error",
	}, "a.service loaded failed failed A\nb.service loaded failed failed B\n")}
	now := time.Date(2026, 12, 29, 1, 2, 3, 0, time.FixedZone("PST", -8*60*60))
	want := strings.Join([]string{
		"written      Tue 2026-12-29 09:02:03 UTC",
		"up since     Mon 2026-12-28 19:13:41 UTC",
		"state        degraded",
		"failed       a.service b.service",
		"secure boot  enabled (user)",
		"caddy        active since Mon 2026-12-28 19:13:41 UTC",
		"server       active",
		"",
		"PART         VERSION          LAST CHECK                   RESULT",
		"os           8                not since boot               ",
		"caddyfile    in the OS image  not since boot               ",
		"             refused caddyfile_7.raw: it doesn't work",
		"site         9                Mon 2026-12-28 19:13:41 UTC  success",
		"             refused site_11.raw: its signature doesn't check out",
		"server       2                Mon 2026-12-28 19:13:41 UTC  exit-code",
		"             refused server_4.raw: it didn't answer",
		"cpuids       none             unknown                      unknown",
		"",
	}, "\n")
	if got := m.report(t.Context(), now); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// systemd-sysupdate keeps three images, and can delete the one in use if the newer ones don't work.
func TestReportAfterBadImages(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"caddyfile", "server"} {
		write(t, dir+"/"+name+"/used_"+name+"_6.raw", "6")
		write(t, dir+"/"+name+"/used_"+name+"_5.raw", "5")
		if err := os.Link(dir+"/"+name+"/used_"+name+"_6.raw", dir+"/"+name+"/current.raw"); err != nil {
			t.Fatal(err)
		}
		for _, version := range []string{"8", "9", "10"} {
			write(t, dir+"/"+name+"/"+name+"_"+version+".raw", version)
		}
		write(t, dir+"/"+name+"/rejected", name+"_10.raw\n")
	}
	m := machine{blog: dir, command: systemctl(nil, "")}
	got := m.report(t.Context(), time.Now())
	for _, want := range []string{"\ncaddyfile    6 ", "\nserver       6 ", "refused caddyfile_10.raw: it doesn't work", "refused server_10.raw: it didn't answer"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

func TestReportOfNewMachine(t *testing.T) {
	m := machine{blog: t.TempDir(), command: systemctl(nil, "")}
	got := m.report(t.Context(), time.Now())
	for _, want := range []string{"failed       nothing\n", "site         none             not since boot", "server       none"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}
