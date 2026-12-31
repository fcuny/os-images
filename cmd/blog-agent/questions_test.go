// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ask gets an answer from a machine that has a few files, and programs that print their arguments. It returns the
// programs that ran.
func ask(t *testing.T, method, url string, allowed bool) (answer *httptest.ResponseRecorder, ran []string) {
	t.Helper()
	root := t.TempDir()
	for path, text := range map[string]string{"proc/meminfo": "MemFree: 1 kB\n", "run/blog-status/status.txt": "failed nothing\n"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := machine{root: root, output: func(_ context.Context, name string, args ...string) ([]byte, error) {
		command := name + " " + strings.Join(args, " ")
		ran = append(ran, command)
		if slices.Contains(args, "--failed") {
			return []byte("broken.service loaded failed failed A broken one\n"), nil
		}
		return []byte(command + "\n"), nil
	}}
	answer = httptest.NewRecorder()
	m.questions(func(*http.Request) (string, error) {
		if !allowed {
			return "", errDenied
		}
		return "someone", nil
	}).ServeHTTP(answer, httptest.NewRequest(method, url, nil))
	return answer, ran
}

func TestJournal(t *testing.T) {
	const options = " --output=short-iso --utc --no-hostname --no-pager"
	for url, want := range map[string]string{
		"/logs/caddy":                         "journalctl --unit=caddy.service --boot=0 --lines=200" + options,
		"/logs/image-update@cpuids?lines=5":   "journalctl --unit=image-update@cpuids.service --boot=0 --lines=5" + options,
		"/kernel":                             "journalctl --dmesg --boot=0 --lines=200" + options,
		"/kernel?boot=previous&lines=5000":    "journalctl --dmesg --boot=-1 --lines=5000" + options,
		"/logs/os-update?boot=previous&other": "journalctl --unit=os-update.service --boot=-1 --lines=200" + options,
	} {
		answer, ran := ask(t, "GET", url, true)
		if answer.Code != http.StatusOK || !slices.Equal(ran, []string{want}) || answer.Body.String() != want+"\n" {
			t.Errorf("%s: %d, ran %q, not %q", url, answer.Code, ran, want)
		}
	}
}

// Nothing that a caller writes gets to a program, but a name from the list and a number.
func TestRefused(t *testing.T) {
	for url, want := range map[string]int{
		"/logs/sshd":                       http.StatusNotFound,
		"/logs/--all":                      http.StatusNotFound,
		"/logs/caddy.service":              http.StatusNotFound,
		"/logs/caddy%20--all":              http.StatusNotFound,
		"/logs/":                           http.StatusNotFound,
		"/other":                           http.StatusNotFound,
		"/logs/caddy?lines=0":              http.StatusBadRequest,
		"/logs/caddy?lines=5001":           http.StatusBadRequest,
		"/logs/caddy?lines=1%20--all":      http.StatusBadRequest,
		"/kernel?boot=-1":                  http.StatusBadRequest,
		"/kernel?boot=previous%20--rotate": http.StatusBadRequest,
	} {
		if answer, ran := ask(t, "GET", url, true); answer.Code != want || len(ran) > 0 {
			t.Errorf("%s: %d, not %d; ran %q", url, answer.Code, want, ran)
		}
	}
	if answer, ran := ask(t, "POST", "/kernel", true); answer.Code != http.StatusMethodNotAllowed || len(ran) > 0 {
		t.Errorf("POST: %d, ran %q", answer.Code, ran)
	}
}

func TestDenied(t *testing.T) {
	for _, url := range []string{"/", "/failed", "/counters", "/kernel", "/logs/caddy", "/other"} {
		answer, ran := ask(t, "GET", url, false)
		if answer.Code != http.StatusForbidden || len(ran) > 0 || answer.Body.String() != errDenied.Error()+"\n" {
			t.Errorf("%s: %d %q, ran %q", url, answer.Code, answer.Body, ran)
		}
	}
}

func TestIndexHasEveryService(t *testing.T) {
	answer, _ := ask(t, "GET", "/", true)
	for _, unit := range units {
		if !strings.Contains(answer.Body.String(), "  "+unit+"\n") {
			t.Errorf("no %s in %s", unit, answer.Body)
		}
	}
	if got := answer.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("a browser can guess the type: %q", got)
	}
}

func TestFailed(t *testing.T) {
	answer, ran := ask(t, "GET", "/failed", true)
	if len(ran) != 2 || !strings.HasPrefix(ran[1], "journalctl --unit=broken.service --boot=0 --lines=20 ") {
		t.Errorf("ran %q", ran)
	}
	for _, want := range []string{"broken.service loaded failed", "== last lines of broken.service\n", "failed nothing\n"} {
		if !strings.Contains(answer.Body.String(), want) {
			t.Errorf("no %q in %s", want, answer.Body)
		}
	}
}

// A counter that this kernel doesn't have doesn't hide the others.
func TestCounters(t *testing.T) {
	answer, _ := ask(t, "GET", "/counters", true)
	for _, want := range []string{"MemFree: 1 kB\n", "== /proc/pressure/memory\nerror: ", "== services\nsystemctl show "} {
		if !strings.Contains(answer.Body.String(), want) {
			t.Errorf("no %q in %s", want, answer.Body)
		}
	}
}

func TestProgramFails(t *testing.T) {
	m := machine{output: func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("exit status 1") }}
	answer := httptest.NewRecorder()
	m.questions(func(*http.Request) (string, error) { return "someone", nil }).
		ServeHTTP(answer, httptest.NewRequest("GET", "/kernel", nil))
	if answer.Code != http.StatusInternalServerError || answer.Body.String() != "journalctl: exit status 1\n" {
		t.Errorf("%d %q", answer.Code, answer.Body)
	}
}

// The logs of a service that the image doesn't have would always be empty.
func TestServicesAreInTheImage(t *testing.T) {
	const system = "../../images/blog/rootfs/usr/lib/systemd/system/"
	for _, unit := range units {
		file := unit + ".service"
		if name, _, ok := strings.Cut(unit, "@"); ok {
			file = name + "@.service"
		}
		if unit == "caddy" {
			file = "caddy.service.d" // The unit is in Caddy's package.
		}
		if _, err := os.Stat(system + file); err != nil {
			t.Error(err)
		}
	}
}

func TestCaddy(t *testing.T) {
	// A short path: a socket's can't be long.
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	ask := func(allowed bool, method, url string) *httptest.ResponseRecorder {
		answer := httptest.NewRecorder()
		request := httptest.NewRequest(method, url, strings.NewReader("a body"))
		request.Header.Set("X-Other", "something")
		machine{caddy: socket}.questions(func(*http.Request) (string, error) {
			if !allowed {
				return "", errDenied
			}
			return "someone", nil
		}).ServeHTTP(answer, request)
		return answer
	}
	if got := ask(true, "GET", "/caddy/metrics"); got.Code != http.StatusBadGateway {
		t.Errorf("without Caddy: %d %s", got.Code, got.Body)
	}

	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	caddy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = append(asked, r.Method+" "+r.RequestURI+r.Header.Get("X-Other")+string(body))
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/config":
			http.Redirect(w, r, "/config/", http.StatusMovedPermanently)
		case "/stop":
			http.Error(w, "refused", http.StatusForbidden)
		default:
			io.WriteString(w, "an answer")
		}
	}))
	caddy.Listener.Close()
	caddy.Listener = listener
	caddy.Start()
	defer caddy.Close()

	for _, test := range []struct {
		url, body string
		code      int
		asked     []string
	}{
		{"/caddy/config/apps/http?x=1", "an answer", http.StatusOK, []string{"GET /config/apps/http"}},
		{"/caddy/config", "an answer", http.StatusOK, []string{"GET /config", "GET /config/"}},
		{"/caddy/stop", "refused\n", http.StatusForbidden, []string{"GET /stop"}},
	} {
		asked = nil
		got := ask(true, "GET", test.url)
		if got.Code != test.code || got.Body.String() != test.body || !slices.Equal(asked, test.asked) {
			t.Errorf("%s: %d %q, asked Caddy %q", test.url, got.Code, got.Body, asked)
		}
		if got := got.Header()["Content-Type"]; !slices.Equal(got, []string{"text/plain; charset=utf-8"}) {
			t.Errorf("%s: a browser can take it for a page: %q", test.url, got)
		}
	}
	asked = nil
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if got := ask(true, method, "/caddy/config/"); got.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", method, got.Code)
		}
	}
	if got := ask(false, "GET", "/caddy/config/"); got.Code != http.StatusForbidden {
		t.Errorf("someone who isn't allowed: %d", got.Code)
	}
	if len(asked) > 0 {
		t.Errorf("Caddy got %q", asked)
	}
}

func TestHost(t *testing.T) {
	for header, want := range map[string]string{
		"blog": "blog", "blog:80": "blog", "100.64.0.1:80": "100.64.0.1", "[fd7a::1]:80": "fd7a::1", "[fd7a::1]": "fd7a::1",
	} {
		if got := host(header); got != want {
			t.Errorf("%s: %q, not %q", header, got, want)
		}
	}
}

func TestOnce(t *testing.T) {
	var got []string
	logf := once(func(_ string, args ...any) { got = append(got, args[0].(string)) })
	for _, link := range []string{"a", "a", "b", "b", "a"} {
		logf("go to %s", link)
	}
	if want := []string{"go to a", "go to b", "go to a"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
