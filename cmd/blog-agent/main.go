// SPDX-License-Identifier: LGPL-2.1-or-later

// Command blog-agent answers a few questions about the blog's machine over Tailscale: what failed, what a service
// or the kernel logged, and the kernel's counters. Nobody can log in to the machine, and the logs aren't for
// everyone, unlike the status page. blog-agent.service runs it, as a user that can only read.
//
//	curl http://blog/
//
// It's a Tailscale device by itself, in this process: the machine isn't on the tailnet, and nothing else on it can
// use the connection. It joins as tag:blog. The first time, it logs a link, and joins once someone opens it.
//
// It answers those that the tailnet's policy gives the capability fcuny.net/cap/blog-agent, and nobody without it.
// The policy also has to keep tag:blog from connecting to other devices. images/blog/SETUP.md has both.
//
// This is a Go module of its own. Other repositories run commands of the one above, and don't need Tailscale.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/envknob"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

const (
	hostname   = "blog"
	tag        = "tag:blog"
	capability = "fcuny.net/cap/blog-agent"
)

func main() {
	log.SetFlags(0) // The journal has the time.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, newServer(os.Getenv("STATE_DIRECTORY"), os.Getenv("BLOG_AGENT_CONTROL"))); err != nil {
		log.Fatal(err)
	}
}

// newServer is the agent's device, which keeps its identity in dir. control is only for the tests: without it,
// that's Tailscale's own.
func newServer(dir, control string) *tsnet.Server {
	// tsnet sends its own logs to Tailscale otherwise.
	envknob.SetNoLogsNoSupport()
	return &tsnet.Server{
		Dir:           dir,
		Hostname:      hostname,
		AdvertiseTags: []string{tag},
		ControlURL:    control,
		UserLogf:      once(log.Printf),
	}
}

// once drops a message that is the same as the one before. While nobody has opened the link to log in, tsnet
// repeats it every five seconds.
func once(logf func(string, ...any)) func(string, ...any) {
	var mu sync.Mutex
	var last string
	return func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		if message := fmt.Sprintf(format, args...); message != last {
			last = message
			logf("%s", message)
		}
	}
}

func serve(ctx context.Context, server *tsnet.Server) error {
	if server.Dir == "" {
		return errors.New("no $STATE_DIRECTORY: run this from its service")
	}
	defer server.Close()
	listener, err := server.Listen("tcp", ":80") // On the tailnet, not on the machine. WireGuard encrypts it.
	if err != nil {
		return err
	}
	client, err := server.LocalClient()
	if err != nil {
		return err
	}
	web := http.Server{
		Handler: thisMachine().questions(func(r *http.Request) (string, error) { return authorize(client, r) }),
		// Slow callers don't get to keep a connection.
		ReadTimeout: 10 * time.Second, WriteTimeout: 2 * timeout, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
	}
	context.AfterFunc(ctx, func() { web.Close() })
	if err := web.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// authorize says who asks, if the tailnet's policy gives them the capability.
func authorize(client *local.Client, r *http.Request) (string, error) {
	status, err := client.StatusWithoutPeers(r.Context())
	if err != nil {
		return "", err
	}
	// A page that the caller visits could have a name with this machine's address, and read the answers from their
	// browser.
	names := []string{hostname}
	if status.Self != nil {
		names = append(names, strings.TrimSuffix(status.Self.DNSName, "."))
		for _, ip := range status.Self.TailscaleIPs {
			names = append(names, ip.String())
		}
	}
	if !slices.Contains(names, host(r.Host)) {
		return "", fmt.Errorf("another name: %q", r.Host)
	}
	who, err := client.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil {
		return "", err
	}
	if !who.CapMap.HasCapability(tailcfg.PeerCapability(capability)) {
		return "", fmt.Errorf("%w: no %s", errDenied, capability)
	}
	name := strings.TrimSuffix(who.Node.Name, ".")
	if who.UserProfile != nil {
		name = cmp.Or(who.UserProfile.LoginName, "nobody") + " on " + name
	}
	return name, nil
}

// host is the name in a Host header, without the port.
func host(header string) string {
	if name, _, err := net.SplitHostPort(header); err == nil {
		return name
	}
	return strings.Trim(header, "[]")
}
