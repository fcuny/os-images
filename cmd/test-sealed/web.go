// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// client asks the VM's Caddy, whatever the name in the URL. Its certificates come from Caddy's own authority. Each
// request has its own connection, and redirects aren't followed.
var client = http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		DisableKeepAlives:  true,
		DisableCompression: true, // It would change the ETag.
		ForceAttemptHTTP2:  true,
		TLSClientConfig:    &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if port == "80" {
				port = httpPort // So that the name comes without a port, as from a browser.
			}
			return new(net.Dialer).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
		},
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type answer struct {
	code     int
	body     string
	header   http.Header
	location string // where a redirect leads
}

func ask(url string, header http.Header) (answer, error) {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return answer{}, err
	}
	if header != nil {
		request.Header = header
	}
	response, err := client.Do(request)
	if err != nil {
		return answer{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return answer{}, err
	}
	a := answer{code: response.StatusCode, body: string(body), header: response.Header}
	if location, err := response.Location(); err == nil {
		a.location = location.String()
	}
	return a, nil
}

// siteURL is a page of the site, on the port that the VM's HTTPS has on the host.
func siteURL(name, path string) string { return "https://" + name + ":" + httpsPort + path }

// page is the first page of a site, over HTTPS.
func page(name string) (string, error) {
	a, err := ask(siteURL(name, "/"), nil)
	if err == nil && a.code >= 400 {
		err = fmt.Errorf("status %d", a.code)
	}
	return a.body, err
}

// get asks the site for a page. header is NAME, VALUE pairs.
func (t *test) get(path string, header ...string) answer {
	h := http.Header{}
	for i := 0; i < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	a, err := ask(siteURL(t.siteNames[0], path), h)
	if err != nil {
		t.fail("no answer for %s: %v", path, err)
	}
	return a
}

// answers checks the text of a page.
func (t *test) answers(path, text string) {
	if got := strings.TrimRight(t.get(path).body, "\n"); got != text {
		if parts := strings.Split(path, "/"); parts[1] != "" {
			t.journal("-u image-update@" + parts[1] + " -u caddy")
		}
		t.fail("%s answers '%s', not '%s'", path, got, text)
	}
}

// during asks for a page over and over while change runs, and for a second after. It returns how often it got each
// answer.
func during(ask func() (string, error), change func()) map[string]int {
	seen := map[string]int{}
	stop := make(chan struct{})
	var asking sync.WaitGroup
	finish := sync.OnceFunc(func() {
		close(stop)
		asking.Wait()
	})
	defer finish() // Also when the change fails the test.
	asking.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			text, err := ask()
			if err != nil {
				text = "failed: " + err.Error()
			}
			seen[strings.TrimRight(text, "\n")]++
		}
	})
	change()
	time.Sleep(time.Second)
	finish()
	return seen
}

// onlySaw checks that each answer was one of these, and that there were some.
func (t *test) onlySaw(seen map[string]int, message string, allowed ...string) {
	var texts []string
	for text := range seen {
		texts = append(texts, text)
	}
	sort.Strings(texts)
	for _, text := range texts {
		fmt.Printf("%7d %s\n", seen[text], text)
	}
	good := 0
	for _, text := range allowed {
		good += seen[text]
	}
	total := 0
	for _, count := range seen {
		total += count
	}
	if total == 0 || good != total {
		t.fail("%s", message)
	}
}
