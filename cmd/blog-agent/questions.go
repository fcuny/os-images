// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// units are the services whose logs the agent shows.
var units = []string{
	"blog-agent", "blog-server", "caddy", "caddyfile-check", "caddyfile-update", "image-update@cheeseboard",
	"image-update@cpuids", "lock-modules", "os-update", "server-update", "site-update", "status",
}

const (
	defaultLines = 200
	maxLines     = 5000
	timeout      = 20 * time.Second // for a question
)

// machine is where the answers come from.
type machine struct {
	// output is what a program prints.
	output func(ctx context.Context, name string, args ...string) ([]byte, error)
	root   string // "/", but for the tests
	caddy  string // the socket with what can be read of Caddy's API
}

func thisMachine() machine {
	return machine{root: "/", caddy: "/run/caddy-read/api.sock", output: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).Output()
	}}
}

// errDenied is the answer to a caller who isn't allowed to ask.
var errDenied = errors.New("you aren't allowed to ask")

// questions answers the questions, all of them read-only. authorize says who asks, or errDenied. No question takes
// more from the caller than a name from a list and a number, so a request can't run something else.
func (m machine) questions(authorize func(*http.Request) (string, error)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /failed", m.failed)
	mux.HandleFunc("GET /counters", m.counters)
	mux.HandleFunc("GET /kernel", func(w http.ResponseWriter, r *http.Request) { m.journal(w, r, "--dmesg") })
	mux.HandleFunc("GET /logs/{unit}", func(w http.ResponseWriter, r *http.Request) {
		unit := r.PathValue("unit")
		if !slices.Contains(units, unit) {
			http.Error(w, "no such service here; / has the list", http.StatusNotFound)
			return
		}
		m.journal(w, r, "--unit="+unit+".service")
	})
	mux.HandleFunc("GET /caddy/{path...}", m.askCaddy)
	busy := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Visitors choose a part of what's in the logs, so no browser may take an answer for a page.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		who, err := authorize(r)
		if err != nil {
			log.Printf("refused %q from %s: %v", r.URL, r.RemoteAddr, err)
			http.Error(w, errDenied.Error(), http.StatusForbidden)
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			http.Error(w, "too many questions at once", http.StatusServiceUnavailable)
			return
		}
		log.Printf("%s asks %s %q", who, r.Method, r.URL)
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func index(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprintf(w, `/failed      what failed, with its last lines, and the status page
/counters    memory, disks, network, and what each service uses
/kernel      the kernel's messages
/logs/NAME   what a service logged
/caddy/PATH  Caddy's own answers: config/ and what's under it, metrics, reverse_proxy/upstreams

For /kernel and /logs: ?lines=N, %d by default and at most %d, and ?boot=previous.

NAME is one of:
`, defaultLines, maxLines)
	for _, unit := range units {
		fmt.Fprintln(w, " ", unit)
	}
}

// journal answers with the last lines of the journal that match, from this boot or the one before.
func (m machine) journal(w http.ResponseWriter, r *http.Request, match string) {
	lines := defaultLines
	if value := r.FormValue("lines"); value != "" {
		var err error
		if lines, err = strconv.Atoi(value); err != nil || lines < 1 || lines > maxLines {
			http.Error(w, fmt.Sprintf("lines is a number from 1 to %d", maxLines), http.StatusBadRequest)
			return
		}
	}
	boot := "0"
	switch r.FormValue("boot") {
	case "":
	case "previous":
		boot = "-1"
	default:
		http.Error(w, "boot can only be previous", http.StatusBadRequest)
		return
	}
	out, err := m.logs(r.Context(), match, boot, lines)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Write(out)
}

// logs asks journalctl. Without --all, it doesn't print control characters, which could do something to the
// caller's terminal.
func (m machine) logs(ctx context.Context, match, boot string, lines int) ([]byte, error) {
	return m.run(ctx, "journalctl", match, "--boot="+boot, "--lines="+strconv.Itoa(lines), "--output=short-iso",
		"--utc", "--no-hostname", "--no-pager")
}

// run is output, with what the program says about its failure.
func (m machine) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := m.output(ctx, name, args...)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// askCaddy passes a question on to Caddy. The Caddyfile says which ones it answers. Of the request, only the path goes
// there, and of the response, only the status and the text come back.
func (m machine) askCaddy(w http.ResponseWriter, r *http.Request) {
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", m.caddy)
		},
	}}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/caddy")
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://caddy"+path, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	response, err := client.Do(request)
	if err != nil {
		http.Error(w, "Caddy doesn't answer: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	w.WriteHeader(response.StatusCode)
	if _, err := io.Copy(w, response.Body); err != nil {
		log.Printf("Caddy's answer to %q is cut short: %v", path, err)
	}
}

// failed answers with the units that failed, and the page that cmd/blog-status wrote. Caddy also serves that one,
// if it works.
func (m machine) failed(w http.ResponseWriter, r *http.Request) {
	out, err := m.run(r.Context(), "systemctl", "list-units", "--failed", "--plain", "--no-legend")
	section(w, "failed units", out, err)
	for line := range strings.Lines(string(out)) {
		if fields := strings.Fields(line); len(fields) > 0 {
			out, err := m.logs(r.Context(), "--unit="+fields[0], "0", 20)
			section(w, "last lines of "+fields[0], out, err)
		}
	}
	m.file(w, "run/blog-status/status.txt")
}

// counters answers with the kernel's counters, as the kernel writes them.
func (m machine) counters(w http.ResponseWriter, r *http.Request) {
	for _, path := range []string{
		"proc/uptime", "proc/loadavg", "proc/meminfo", "proc/pressure/cpu", "proc/pressure/memory", "proc/pressure/io",
		"proc/vmstat", "proc/diskstats", "proc/net/dev", "proc/net/snmp", "proc/net/snmp6", "proc/net/netstat",
	} {
		m.file(w, path)
	}
	var usage strings.Builder
	var err error
	for _, path := range []string{"/", "/var", "/run"} {
		var fs syscall.Statfs_t
		if err = syscall.Statfs(filepath.Join(m.root, path), &fs); err != nil {
			break
		}
		fmt.Fprintf(&usage, "%-5s %6d MiB free of %6d, %d files free\n", path, mib(fs.Bavail, fs), mib(fs.Blocks, fs), fs.Ffree)
	}
	section(w, "file systems", []byte(usage.String()), err)
	args := []string{"show", "--property=Id,ActiveState,MemoryCurrent,MemoryPeak,CPUUsageNSec,NRestarts"}
	for _, unit := range units {
		args = append(args, unit+".service")
	}
	out, err := m.run(r.Context(), "systemctl", args...)
	section(w, "services", out, err)
}

func mib(blocks uint64, fs syscall.Statfs_t) uint64 { return blocks * uint64(fs.Bsize) >> 20 }

func (m machine) file(w io.Writer, path string) {
	data, err := os.ReadFile(filepath.Join(m.root, path))
	section(w, "/"+path, data, err)
}

// section writes a part of an answer. One that fails doesn't hide the others.
func section(w io.Writer, title string, text []byte, err error) {
	fmt.Fprintf(w, "== %s\n", title)
	switch {
	case err != nil:
		fmt.Fprintf(w, "error: %v\n", err)
	case len(text) == 0:
		fmt.Fprintln(w, "nothing")
	default:
		w.Write(text)
	}
	fmt.Fprintln(w)
}
