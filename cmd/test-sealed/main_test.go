// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fcuny.net/os-images/internal/repo"
)

// stops says what f fails the test with.
func stops(f func()) (reason string) {
	defer func() {
		if message, ok := recover().(failure); ok {
			reason = string(message)
		}
	}()
	f()
	return ""
}

func TestParseAnswer(t *testing.T) {
	line := func(status, output string) string {
		return "status " + status + " " + base64.StdEncoding.EncodeToString([]byte(output))
	}
	for _, test := range []struct {
		line, output string
		status       int
		bad          bool
	}{
		{line: line("0", "a b\nc\n\n"), output: "a b\nc"},
		{line: line("3", "\n"), status: 3},
		{line: "ready 1234", bad: true},
		{line: "status 0 not-base64!", bad: true},
		{line: "status x " + b64("a"), bad: true},
		{line: "", bad: true},
	} {
		output, status, err := parseAnswer(test.line)
		if (err != nil) != test.bad || !test.bad && (output != test.output || status != test.status) {
			t.Errorf("%q: got %q, %d, %v", test.line, output, status, err)
		}
	}
}

// fakeVM is a machine whose shell is answer.
func fakeVM(t *testing.T, answer func(command string) string) *test {
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); out.Close() })
	run := &test{ctx: t.Context(), out: t.TempDir()}
	run.vm = &vm{t: run, in: out, lines: make(chan string, 10), ended: make(chan struct{})}
	go func() {
		buffer := make([]byte, 64<<10)
		for {
			n, err := in.Read(buffer)
			if err != nil {
				return
			}
			command, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(buffer[:n])))
			for line := range strings.Lines(answer(string(command))) {
				run.vm.lines <- strings.TrimSpace(line)
			}
		}
	}()
	return run
}

func TestCommandInVM(t *testing.T) {
	run := fakeVM(t, func(command string) string {
		if command == "false\n" {
			return "status 1 " + b64("why\n")
		}
		return "status 0 " + b64("did "+command)
	})
	if got := run.sh("this"); got != "did this" {
		t.Errorf("got %q", got)
	}
	if !run.succeeds("true") || run.succeeds("false") {
		t.Error("wrong status")
	}
	if reason := stops(func() { run.sh("false") }); !strings.Contains(reason, "status 1") || !strings.Contains(reason, "why") {
		t.Errorf("a failed command stops the test with %q", reason)
	}
}

// The answer to the reboot command may come before the next boot.
func TestReboot(t *testing.T) {
	for _, before := range []string{"", "status 0 Cg==\n"} {
		run := fakeVM(t, func(command string) string {
			if command == "systemctl reboot\n" {
				return before + "ready 1234\n"
			}
			return "status 0 " + b64("running\n")
		})
		if reason := stops(run.vm.reboot); reason != "" {
			t.Errorf("after %q: %s", before, reason)
		}
	}
}

func TestVMEnds(t *testing.T) {
	run := fakeVM(t, func(string) string { return "" })
	close(run.vm.ended)
	for name, f := range map[string]func(){
		"a command": func() { run.sh("true") }, "a boot": run.vm.wait,
	} {
		if reason := stops(f); !strings.Contains(reason, "qemu stopped") {
			t.Errorf("%s: stops with %q", name, reason)
		}
	}
}

// A program that doesn't start fails the test, and stop still works.
func TestStartFails(t *testing.T) {
	for _, programs := range [][]string{nil, {"swtpm"}} {
		bin := t.TempDir()
		for _, name := range programs {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", bin)
		run := &test{ctx: t.Context(), root: t.TempDir(), work: t.TempDir(), out: t.TempDir()}
		run.vm = &vm{t: run}
		if reason := stops(func() { run.vm.start("ours") }); !strings.Contains(reason, "executable file not found") {
			t.Errorf("with %q: stops with %q", programs, reason)
		}
		run.vm.stop()
	}
}

func TestStatusHas(t *testing.T) {
	run := fakeVM(t, func(string) string {
		return "status 0 " + b64("HTTP/1.1 200 OK\r\n\r\nfailed       nothing\nos           12               not since boot\n")
	})
	if reason := stops(func() { run.statusHas(`^os +12 `, `^failed +nothing$`) }); reason != "" {
		t.Error(reason)
	}
	for _, pattern := range []string{`^os +1 `, `^nothing`} {
		if stops(func() { run.statusHas(pattern) }) == "" {
			t.Errorf("found %q", pattern)
		}
	}
}

func TestDuring(t *testing.T) {
	text, asked := "old\n", make(chan struct{}, 1000)
	answers := make(chan string, 1)
	answers <- text
	seen := during(func() (string, error) {
		current := <-answers
		answers <- current
		asked <- struct{}{}
		time.Sleep(10 * time.Millisecond)
		if current == "" {
			return "", errors.New("no answer")
		}
		return current, nil
	}, func() {
		for _, next := range []string{"", "new\n"} {
			<-asked
			<-answers
			answers <- next
			<-asked
			<-asked
		}
	})
	run := &test{}
	if seen["old"] == 0 || seen["new"] == 0 || seen["failed: no answer"] == 0 {
		t.Errorf("saw %v", seen)
	}
	if stops(func() { run.onlySaw(seen, "requests failed", "old", "new") }) != "requests failed" {
		t.Error("missed the failure")
	}
	delete(seen, "failed: no answer")
	if reason := stops(func() { run.onlySaw(seen, "requests failed", "old", "new") }); reason != "" {
		t.Error(reason)
	}
	if stops(func() { run.onlySaw(nil, "requests failed", "old") }) == "" {
		t.Error("no answers at all is fine")
	}
}

func TestAskAgain(t *testing.T) {
	closed := fmt.Errorf("asking: %w", io.EOF)
	for _, test := range []struct {
		errs []error // of each question
		want error
	}{
		{errs: []error{nil}},
		{errs: []error{closed, nil}},
		{errs: []error{closed, closed}, want: closed},
		{errs: []error{errors.ErrUnsupported}, want: errors.ErrUnsupported},
	} {
		asked, again := 0, 0
		_, err := askAgain(func() (string, error) {
			asked++
			return "", test.errs[asked-1]
		}, &again)
		if err != test.want || asked != len(test.errs) || again != asked-1 {
			t.Errorf("%v: got %v, asked %d times, %d again", test.errs, err, asked, again)
		}
	}
}

// A change that fails the test must not leave the questions running.
func TestDuringFailure(t *testing.T) {
	run := &test{}
	if reason := stops(func() {
		during(func() (string, error) { return "", nil }, func() { run.fail("the update failed") })
	}); reason != "the update failed" {
		t.Errorf("stops with %q", reason)
	}
}

// The test finds these in the blog's own files, and would only notice a change there after building the images.
func TestBlogFiles(t *testing.T) {
	root, err := repo.Root()
	if err != nil {
		t.Fatal(err)
	}
	run := &test{root: root, blog: filepath.Join(root, "images/blog")}
	if names := siteNames(string(run.read(filepath.Join(run.blog, "rootfs/etc/caddy/Caddyfile")))); !slices.Contains(names, "fcuny.net") {
		t.Errorf("the site's names are %q", names)
	}
	if version := caddyVersion(string(run.read(filepath.Join(run.blog, "Containerfile")))); !strings.HasPrefix(version, "v2.") {
		t.Errorf("Caddy's version is %q", version)
	}
	run.work = t.TempDir()
	run.packCaddyfiles(func(string, string, string) {}) // It fails if a change doesn't change anything.
	lines := strings.Split(strings.TrimSuffix(run.transfers(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("got %q", lines)
	}
	for i, path := range []string{"", "server/", "cheeseboard/", "cpuids/", "caddyfile/"} {
		if !strings.HasPrefix(lines[i], "f+ /run/sysupdate.") || strings.Contains(lines[i], "https://") ||
			!strings.Contains(lines[i], `\nPath=http://10.0.2.2:9000/`+path+`\n`) || !strings.HasSuffix(lines[i], `\n`) {
			t.Errorf("the transfer of %q is %s", path, lines[i])
		}
	}
}

func TestLogged(t *testing.T) {
	run := &test{ctx: context.Background(), root: t.TempDir(), out: t.TempDir()}
	run.logged("good.log", "a good step", "sh", "-c", "echo out; echo err >&2")
	if got := string(run.read(filepath.Join(run.out, "good.log"))); got != "out\nerr\n" {
		t.Errorf("logged %q", got)
	}
	if reason := stops(func() { run.logged("bad.log", "a bad step", "sh", "-c", "exit 3") }); reason != "a bad step: exit status 3" {
		t.Errorf("stops with %q", reason)
	}
	if reason := stops(func() { run.output("a bad step", "sh", "-c", "echo why >&2; exit 3") }); !strings.Contains(reason, "why") {
		t.Errorf("stops with %q", reason)
	}
}
