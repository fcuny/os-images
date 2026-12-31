// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fcuny.net/os-images/internal/siteimage"
)

const (
	caddyfileName = "caddyfile"
	caddyService  = "caddy.service"
	// The page that has to keep answering when the configuration changes.
	homePage = "https://fcuny.net/"
	// Caddy's own API, through which it gets a new configuration. It's on a socket, so the name is only for localCaddy.
	caddyAPI    = "http://caddy-api/config/"
	caddySocket = "/run/caddy/admin.sock" // CADDY_ADMIN in caddy.service.d/40-sandbox.conf
)

// caddyfile updates Caddy's configuration, and makes Caddy load it. An image has the files of /etc/caddy, where Caddy's
// service mounts current.raw over the OS image's own. The version is the time of the commit that it was made from, and
// so is the OS image's (BLOG_COMMIT_TIME in os-release): the most recent one wins.
//
// current.raw and previous.raw are hard links, as for the server.
func (u updater) caddyfile(ctx context.Context) error {
	if err := u.download(ctx, caddyfileName); err != nil {
		return err
	}
	builtIn, err := u.builtInVersion()
	if err != nil {
		return err
	}
	images, err := siteimage.List(u.dir, caddyfileName)
	if err != nil {
		return err
	}
	bad, _ := os.ReadFile(u.path(rejected)) // There may be none.
	for _, image := range images {
		version := siteimage.Version(image, caddyfileName)
		if siteimage.Same(u.path(image), u.path(siteimage.Current)) || image == strings.TrimSpace(string(bad)) ||
			!siteimage.Newer(version, builtIn) {
			return nil
		}
		problem, err := u.check(ctx, image, func(mounted string) (string, error) {
			inside, problem, err := inspectCaddyfile(mounted)
			if err == nil && problem == "" && inside != version {
				problem = fmt.Sprintf("it says it is version '%s'", inside)
			}
			return problem, err
		})
		if err != nil {
			return err
		}
		if problem == "" {
			return u.load(ctx, image)
		}
		if err := u.refuse(image, problem); err != nil {
			return err
		}
	}
	return nil
}

// load switches Caddy to the configuration in an image, and back if that doesn't work.
func (u updater) load(ctx context.Context, image string) error {
	if u.command(ctx, u.stdout, "systemctl", "-q", "is-active", caddyService) != nil {
		// It's checked when Caddy starts.
		return u.use(image, caddyfileName)
	}
	// Caddy may have no certificate yet on a new machine. That's not the configuration's fault.
	answered := u.answersAt(ctx, homePage)

	goBack := func() error { return remove(u.path(siteimage.Current)) }
	if _, err := os.Stat(u.path(siteimage.Current)); err == nil {
		if err := u.link(siteimage.Current, previous); err != nil {
			return err
		}
		goBack = func() error { return u.link(previous, siteimage.Current) }
	}
	if err := u.use(image, caddyfileName); err != nil {
		return err
	}
	// systemd runs `caddy reload` with its own mounts, so that one sees the new image. Caddy checks all of the
	// configuration, and keeps the one it has if it can't use it.
	if err := u.reload(ctx); err != nil {
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), goBack()) // Told to stop: it's tried again.
		}
		return errors.Join(u.reject(image, "Caddy doesn't load it"), goBack())
	}
	// Without its API, Caddy wouldn't load the next configuration.
	if (!answered || u.answersAt(ctx, homePage)) && u.answersAt(ctx, caddyAPI) {
		fmt.Fprintf(u.stdout, "Caddy uses %s.\n", image)
		return nil
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), goBack())
	}
	if err := errors.Join(u.reject(image, "the site doesn't answer with it"), goBack()); err != nil {
		return err
	}
	if err := u.reload(ctx); err != nil {
		// A configuration without the API can't be replaced in a running Caddy.
		return u.command(ctx, u.stdout, "systemctl", "restart", caddyService)
	}
	return nil
}

func (u updater) reload(ctx context.Context) error {
	return u.command(ctx, u.stdout, "systemctl", "reload", caddyService)
}

// reject remembers an image that passed the checks but doesn't work. It stays, so that it isn't downloaded and
// tried again.
func (u updater) reject(image, problem string) error {
	fmt.Fprintf(u.stderr, "Going back from %s: %s.\n", image, problem)
	return os.WriteFile(u.path(rejected), []byte(image+"\n"), 0o644)
}

// checkCaddyfile runs before Caddy starts, which it wouldn't do with a configuration that it can't use. It removes
// current.raw, so that Caddy starts with the OS image's own configuration, if
//   - the OS image has a more recent one, after an update of the OS
//   - this OS image doesn't trust its key any more, or its Caddy can't use it
func (u updater) checkCaddyfile(ctx context.Context) error {
	if _, err := os.Stat(u.path(siteimage.Current)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	builtIn, err := u.builtInVersion()
	if err != nil {
		return errors.Join(err, remove(u.path(siteimage.Current)))
	}
	problem, err := u.check(ctx, siteimage.Current, func(mounted string) (string, error) {
		version, problem, err := inspectCaddyfile(mounted)
		if err != nil || problem != "" {
			return problem, err
		}
		if !siteimage.Newer(version, builtIn) {
			return "the OS image's own is as recent, or more", nil
		}
		// As Caddy's user, because this opens the log files that the configuration names, for example.
		if u.command(ctx, u.stdout, "setpriv", "--reuid=caddy", "--regid=caddy", "--clear-groups", "--no-new-privs",
			"env", "HOME=/var/lib/caddy", "caddy", "validate", "--adapter=caddyfile",
			"--config="+filepath.Join(mounted, "Caddyfile")) != nil && ctx.Err() == nil {
			return "Caddy can't use it", nil
		}
		return "", ctx.Err()
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && problem == "" {
		return nil
	}
	if err == nil {
		fmt.Fprintf(u.stderr, "Not using the separate configuration: %s.\n", problem)
	}
	return errors.Join(err, remove(u.path(siteimage.Current)))
}

// inspectCaddyfile says which version a mounted image of the configuration is, and what's wrong with it.
func inspectCaddyfile(mounted string) (version, problem string, err error) {
	if problem, err = onlyFiles(mounted); err != nil || problem != "" {
		return "", problem, err
	}
	inside, err := identity(filepath.Join(mounted, "image-release"))
	if err != nil {
		return "", "", err
	}
	version, ok := strings.CutPrefix(inside, caddyfileName+" ")
	if !ok {
		return "", fmt.Sprintf("it says it is '%s'", inside), nil
	}
	if info, err := os.Stat(filepath.Join(mounted, "Caddyfile")); err != nil || !info.Mode().IsRegular() {
		return "", "it has no Caddyfile", nil
	}
	return version, "", nil
}

// builtInVersion is the version of the OS image's own configuration.
func (u updater) builtInVersion() (string, error) {
	data, err := os.ReadFile(u.osRelease)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(data)) {
		if version, ok := strings.CutPrefix(line, "BLOG_COMMIT_TIME="); ok {
			return strings.TrimSpace(version), nil
		}
	}
	return "", fmt.Errorf("no BLOG_COMMIT_TIME in %s", u.osRelease)
}

// answersAt asks this machine's Caddy for a URL, three times before it gives up.
func (u updater) answersAt(ctx context.Context, url string) bool {
	client := http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			// This asks if Caddy answers for the name, not who signed its certificate.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				network, address := u.caddyAddress(address)
				return new(net.Dialer).DialContext(ctx, network, address)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(u.pause):
			}
		}
		size, err := get(ctx, client, url)
		if err == nil && size == 0 {
			err = errors.New("an empty page") // What Caddy says for a name that it doesn't know.
		}
		if err == nil {
			return true
		}
		fmt.Fprintf(u.stderr, "Asking Caddy for %s: %v.\n", url, err)
	}
	return false
}

// localCaddy is where this machine's Caddy listens: on a socket for its API, and otherwise on the port, whatever the
// name in the URL.
func localCaddy(address string) (network, local string) {
	if address == "caddy-api:80" {
		return "unix", caddySocket
	}
	_, port, _ := net.SplitHostPort(address)
	return "tcp", net.JoinHostPort("127.0.0.1", port)
}
