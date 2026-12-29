// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ask sends a request, and returns the answer.
func ask(t *testing.T, request string) (string, error) {
	client, server := net.Pipe()
	defer client.Close()
	server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	done := make(chan error, 1)
	go func() {
		done <- answer(server, func() string { return "the report\n" })
		server.Close()
	}()
	if request != "" {
		if _, err := io.WriteString(client, request); err != nil {
			t.Fatal(err)
		}
	}
	got, err := io.ReadAll(client)
	if err != nil {
		t.Fatal(err)
	}
	return string(got), <-done
}

func TestAnswer(t *testing.T) {
	for request, want := range map[string]struct {
		code int
		body string
	}{
		"GET / HTTP/1.1":     {200, "the report\n"},
		"GET /?a=b HTTP/1.1": {200, "the report\n"},
		"GET /etc HTTP/1.1":  {404, "Not Found\n"},
		"POST / HTTP/1.1":    {405, "Method Not Allowed\n"},
	} {
		text, err := ask(t, request+"\r\nHost: localhost:18081\r\n\r\n")
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(strings.NewReader(text)), nil)
		if err != nil {
			t.Fatalf("%s: %v in %q", request, err, text)
		}
		body, _ := io.ReadAll(response.Body)
		if response.StatusCode != want.code || string(body) != want.body || !response.Close {
			t.Errorf("%s: got %q", request, text)
		}
		if got := response.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("%s: the type is %q", request, got)
		}
	}
}

// Google's tunnel connects without a request, before the real connection.
func TestNoRequest(t *testing.T) {
	if text, err := ask(t, ""); err != nil || text != "" {
		t.Errorf("got %q, %v", text, err)
	}
	client, server := net.Pipe()
	client.Close()
	if err := answer(server, nil); err != nil {
		t.Errorf("a closed connection gives %v", err)
	}
}

func TestBadRequest(t *testing.T) {
	if text, err := ask(t, "hello\r\n\r\n"); err == nil || text != "" {
		t.Errorf("got %q, %v", text, err)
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

func TestReport(t *testing.T) {
	dir := t.TempDir()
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
	m := machine{osRelease: dir + "/os-release", blog: dir, command: systemctl(map[string]string{
		"UserspaceTimestamp": when, "SystemState": "degraded",
		"caddy.service.ActiveState": "active", "caddy.service.ActiveEnterTimestamp": when,
		"blog-server.socket.ActiveState":            "active",
		"os-update.service.Result":                  "success",
		"site-update.service.ExecMainExitTimestamp": when, "site-update.service.Result": "success",
		"server-update.service.ExecMainExitTimestamp": when, "server-update.service.Result": "exit-code",
		"image-update@cpuids.service.ExecMainExitTimestamp": "error", "image-update@cpuids.service.Result": "error",
	}, "a.service loaded failed failed A\nb.service loaded failed failed B\n")}
	want := strings.Join([]string{
		"up since     Mon 2026-12-28 19:13:41 UTC",
		"state        degraded",
		"failed       a.service b.service",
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
	if got := m.report(t.Context()); got != want {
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
	got := m.report(t.Context())
	for _, want := range []string{"\ncaddyfile    6 ", "\nserver       6 ", "refused caddyfile_10.raw: it doesn't work", "refused server_10.raw: it didn't answer"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

func TestReportOfNewMachine(t *testing.T) {
	m := machine{blog: t.TempDir(), command: systemctl(nil, "")}
	got := m.report(t.Context())
	for _, want := range []string{"failed       nothing\n", "site         none             not since boot", "server       none"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}
