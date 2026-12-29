// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fcuny.net/os-images/internal/siteimage"
)

const (
	serverName    = "server"
	serverService = "blog-server.service"
	serverSocket  = "blog-server.socket"
	// The server to go back to.
	previous = "previous.raw"
	// The name of the image whose server didn't answer. It stays, so that it isn't downloaded and tried again.
	rejected = "rejected"
)

// server updates the website's server, and restarts it. A server that doesn't answer is replaced by the previous
// one.
//
// current.raw and previous.raw are hard links: systemd-sysupdate deletes old images by name, and must not take
// these away.
func (u updater) server(ctx context.Context) error {
	// Without a download, the rest still brings back a server that stopped answering since the last check.
	downloaded := u.download(ctx, serverName)
	if err := u.startNewest(ctx); err != nil {
		return errors.Join(downloaded, err)
	}
	if _, err := os.Stat(u.path(siteimage.Current)); err != nil {
		return downloaded
	}
	if !u.answers(ctx) {
		u.restart(ctx)
		if !u.answers(ctx) {
			// Told to stop: the server may be fine.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.Join(downloaded, u.rollBack(ctx))
		}
	}
	return downloaded
}

// startNewest switches to the newest image, unless that one runs already or didn't answer before.
func (u updater) startNewest(ctx context.Context) error {
	images, err := siteimage.List(u.dir, serverName)
	if err != nil || len(images) == 0 {
		return err
	}
	image := images[0]
	bad, _ := os.ReadFile(u.path(rejected)) // There may be none.
	if siteimage.Same(u.path(image), u.path(siteimage.Current)) || image == strings.TrimSpace(string(bad)) {
		return nil
	}
	want := "blog-server " + siteimage.Version(image, serverName)
	problem, err := u.check(ctx, image, func(mounted string) (string, error) {
		inside, err := identity(filepath.Join(mounted, "usr/lib/os-release"))
		if err != nil || inside == want {
			return "", err
		}
		return fmt.Sprintf("it says it is '%s'", inside), nil
	})
	if err != nil {
		return err
	}
	if problem != "" {
		return u.refuse(image, problem)
	}
	if _, err := os.Stat(u.path(siteimage.Current)); err == nil {
		if err := u.link(siteimage.Current, previous); err != nil {
			return err
		}
	}
	if err := u.use(image, serverName); err != nil {
		return err
	}
	fmt.Fprintf(u.stdout, "Starting %s.\n", image)
	u.restart(ctx)
	return nil
}

// rollBack replaces the server, which doesn't answer, with the previous one.
func (u updater) rollBack(ctx context.Context) error {
	images, err := siteimage.List(u.dir, serverName)
	if err != nil {
		return err
	}
	for _, image := range images {
		if siteimage.Same(u.path(image), u.path(siteimage.Current)) {
			if err := os.WriteFile(u.path(rejected), []byte(image+"\n"), 0o644); err != nil {
				return err
			}
		}
	}
	_, err = os.Stat(u.path(previous))
	if err != nil || siteimage.Same(u.path(previous), u.path(siteimage.Current)) {
		fmt.Fprintln(u.stderr, "The server doesn't answer, and there is no previous one: Caddy serves the static site.")
		return errors.Join(
			os.Remove(u.path(siteimage.Current)),
			u.command(ctx, u.stdout, "systemctl", "stop", serverSocket, serverService))
	}
	fmt.Fprintln(u.stderr, "The server doesn't answer: going back to the previous one.")
	if err := u.link(previous, siteimage.Current); err != nil {
		return err
	}
	u.restart(ctx)
	if !u.answers(ctx) {
		return errors.New("the previous server doesn't answer either")
	}
	return nil
}

// link points the name to to the file from, in one step.
func (u updater) link(from, to string) error {
	from, to = u.path(from), u.path(to)
	// Renaming a link over another one to the same file does nothing, and leaves both.
	if siteimage.Same(from, to) {
		return nil
	}
	if err := remove(to + ".new"); err != nil {
		return err
	}
	if err := os.Link(from, to+".new"); err != nil {
		return err
	}
	return os.Rename(to+".new", to)
}

// use makes current.raw the image, one of those called name. The image also gets a name with its version that stays
// for as long as it's in use, or the one to go back to.
func (u updater) use(image, name string) error {
	if err := u.link(image, siteimage.Used+image); err != nil {
		return err
	}
	if err := u.link(image, siteimage.Current); err != nil {
		return err
	}
	used, err := siteimage.List(u.dir, siteimage.Used+name)
	if err != nil {
		return err
	}
	for _, file := range used {
		if !siteimage.Same(u.path(file), u.path(siteimage.Current)) && !siteimage.Same(u.path(file), u.path(previous)) {
			if err := remove(u.path(file)); err != nil {
				return err
			}
		}
	}
	return nil
}

// restart restarts the server. Whether it worked is for answers to say.
func (u updater) restart(ctx context.Context) {
	// A server that can't start takes its socket down with it.
	u.command(ctx, u.stdout, "systemctl", "reset-failed", serverSocket, serverService)
	// The socket stays open during the restart: requests wait in it.
	if u.command(ctx, u.stdout, "systemctl", "start", serverSocket) == nil {
		u.command(ctx, u.stdout, "systemctl", "restart", serverService)
	}
}

// answers asks the server for its first page.
func (u updater) answers(ctx context.Context) bool {
	client := http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", u.socket)
			},
		},
		// A redirect is an answer.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	_, err := get(ctx, client, "http://localhost/")
	if err != nil {
		fmt.Fprintf(u.stderr, "Asking the server for a page: %v.\n", err)
	}
	return err == nil
}

// get asks for a page, and returns its size. An error status is an error.
func get(ctx context.Context, client http.Client, url string) (size int64, err error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return 0, errors.New(response.Status)
	}
	return io.Copy(io.Discard, response.Body)
}
