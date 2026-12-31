// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// tailnet is a stand-in for Tailscale, on this machine.
type tailnet struct {
	*testcontrol.Server
	url string
}

func newTailnet(t *testing.T, address string) *tailnet {
	control := &testcontrol.Server{
		DERPMap:        integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "tail-scale.ts.net",
		TagOwners:      map[string][]string{tag: nil},
		RequireAuth:    true, // Devices join when someone opens their link.
		Logf:           logger.Discard,
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	control.HTTPTestServer = &httptest.Server{Listener: listener, Config: &http.Server{Handler: control}}
	control.HTTPTestServer.Start()
	t.Cleanup(control.HTTPTestServer.Close)
	return &tailnet{control, control.HTTPTestServer.URL}
}

// allow gives every device the capability to ask, or none.
func (n *tailnet) allow(yes bool) {
	caps := tailcfg.PeerCapMap{}
	if yes {
		caps[capability] = nil
	}
	n.SetGlobalAppCaps(caps)
}

// join adds a device to ask from. It opens the link itself.
func (n *tailnet) join(ctx context.Context, t *testing.T) *tsnet.Server {
	device := &tsnet.Server{Dir: t.TempDir(), Hostname: "laptop", ControlURL: n.url, UserLogf: logger.Discard}
	t.Cleanup(func() { device.Close() })
	if err := device.Start(); err != nil {
		t.Fatal(err)
	}
	n.login(ctx, t, device)
	return device
}

func (n *tailnet) login(ctx context.Context, t *testing.T, device *tsnet.Server) {
	client, err := device.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	wait(ctx, t, "the device to join", func() bool {
		status, err := client.StatusWithoutPeers(ctx)
		if err != nil {
			return false
		}
		if status.AuthURL != "" {
			n.CompleteAuth(status.AuthURL)
		}
		return status.BackendState == ipn.Running.String()
	})
}

func wait(ctx context.Context, t *testing.T, what string, done func() bool) {
	t.Helper()
	for !done() {
		select {
		case <-ctx.Done():
			t.Fatalf("still waiting for %s", what)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// answer is what the agent says to a device, or nothing if it can't be reached.
func answer(ctx context.Context, device *tsnet.Server, name, path string) (code int, body string) {
	client, err := device.LocalClient()
	if err != nil {
		return 0, ""
	}
	status, err := client.Status(ctx)
	if err != nil {
		return 0, ""
	}
	for _, peer := range status.Peer {
		if peer.HostName != hostname || len(peer.TailscaleIPs) == 0 || peer.Tags == nil || peer.Tags.At(0) != tag {
			continue
		}
		request, err := http.NewRequestWithContext(ctx, "GET", "http://"+peer.TailscaleIPs[0].String()+path, nil)
		if err != nil {
			return 0, ""
		}
		if name != "" {
			request.Host = name
		}
		web := device.HTTPClient()
		web.Timeout = 15 * time.Second
		response, err := web.Do(request)
		if err != nil {
			return 0, err.Error()
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(data)
	}
	return 0, "no such device"
}

func TestTailnet(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	n := newTailnet(t, "127.0.0.1:0")
	n.allow(false)

	agent := newServer(t.TempDir(), n.url)
	agent.UserLogf = logger.Discard
	stopped := make(chan error, 1)
	serving, stop := context.WithCancel(ctx)
	go func() { stopped <- serve(serving, agent) }()
	device := n.join(ctx, t)
	n.login(ctx, t, agent)

	wait(ctx, t, "a refusal", func() bool {
		code, body := answer(ctx, device, "", "/")
		if code == http.StatusOK {
			t.Fatalf("a device without the capability got an answer: %s", body)
		}
		return code == http.StatusForbidden
	})
	n.allow(true)
	wait(ctx, t, "an answer", func() bool {
		code, body := answer(ctx, device, "", "/")
		return code == http.StatusOK && strings.Contains(body, "/logs/NAME")
	})
	for name, want := range map[string]int{
		hostname: http.StatusOK, hostname + ".tail-scale.ts.net": http.StatusOK, "example.com": http.StatusForbidden,
	} {
		if code, body := answer(ctx, device, name, "/"); code != want {
			t.Errorf("as %s: %d %s, not %d", name, code, body, want)
		}
	}
	n.allow(false)
	wait(ctx, t, "a refusal after losing the capability", func() bool {
		code, _ := answer(ctx, device, "", "/")
		return code == http.StatusForbidden
	})
	stop()
	if err := <-stopped; err != nil {
		t.Errorf("didn't stop cleanly: %v", err)
	}
}

// TestService asks the real service. cmd/test-sealed compiles this test and runs it in the blog's machine, as root,
// with the service set to find its tailnet at this address.
func TestService(t *testing.T) {
	address := os.Getenv("BLOG_AGENT_TEST_SERVICE")
	if address == "" {
		t.Skip("only in the blog's machine")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	n := newTailnet(t, address)
	n.allow(true)
	run := func(name string, args ...string) string {
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		return string(out)
	}
	// It has tried to reach the tailnet since the boot, and waits longer each time.
	run("systemctl", "restart", "blog-agent")
	device := n.join(ctx, t)
	link := regexp.MustCompile(regexp.QuoteMeta(n.url) + `/auth/\w+`)
	wait(ctx, t, "the link in the journal", func() bool {
		links := link.FindAllString(run("journalctl", "-b", "-u", "blog-agent", "-o", "cat", "--no-pager"), -1)
		return len(links) > 0 && n.CompleteAuth(links[len(links)-1])
	})
	wait(ctx, t, "an answer", func() bool {
		code, _ := answer(ctx, device, "", "/")
		return code == http.StatusOK
	})
	for path, want := range map[string]string{
		"/failed":                  `(?m)^== failed units\nnothing\n\n== /run/blog-status/status.txt\nwritten `,
		"/counters":                `(?s)MemAvailable: .*== /proc/pressure/memory\nsome .*TcpExt: .*/var +\d+ MiB free.*Id=caddy.service.*MemoryCurrent=\d+`,
		"/kernel":                  `kernel: `,
		"/kernel?boot=previous":    `kernel: `,
		"/logs/caddy":              `caddy\[\d+\]: `,
		"/logs/caddy?lines=3":      `\A.*\n.*\n.*\n\z`,
		"/logs/blog-agent?lines=5": `asks GET`,
		"/logs/lock-modules":       `lock-modules.service`,
		"/caddy/config":            `"apps":.*fcuny\.net`,
		"/caddy/config/apps/http":  `^\{.*"servers":`,
		"/caddy/metrics":           `(?m)^caddy_http_requests_total\{`,
	} {
		code, body := answer(ctx, device, "", path)
		if code != http.StatusOK || !regexp.MustCompile(want).MatchString(body) || strings.Contains(body, "\nerror: ") {
			t.Errorf("%s: %d, no %s in:\n%s", path, code, want, body)
		}
	}
	if code, body := answer(ctx, device, "", "/caddy/stop"); code != http.StatusForbidden {
		t.Errorf("/caddy/stop: %d %s", code, body)
	}

	// Whoever takes over the agent has this socket, so Caddy itself has to refuse everything but the reads.
	caddy := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", thisMachine().caddy)
	}}}
	for _, request := range []string{
		"POST /load", "POST /stop", "GET /stop", "GET /debug/pprof/", "GET /config/../stop", "HEAD /config/",
		"POST /config/", "PUT /config/", "PATCH /config/", "DELETE /config/", "POST /metrics",
	} {
		method, path, _ := strings.Cut(request, " ")
		r, err := http.NewRequestWithContext(ctx, method, "http://caddy"+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		response, err := caddy.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("Caddy answers %s with %d", request, response.StatusCode)
		}
	}
}
