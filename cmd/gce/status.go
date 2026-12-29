// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// status prints the VM's status page (images/blog: status.socket), which it asks for through Google's IAP
// tunnel. PORT picks the local end of the tunnel.
func status(ctx context.Context, stdout io.Writer, c config) error {
	port := cmp.Or(os.Getenv("PORT"), "18081")
	stop, err := openTunnel(ctx, c, port)
	if err != nil {
		return err
	}
	defer stop()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:"+port+"/", nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the status page answers %s", response.Status)
	}
	_, err = io.Copy(stdout, response.Body)
	return err
}

// openTunnel starts a tunnel from the local port to the VM's status page, and waits until it listens. stop
// closes it.
func openTunnel(ctx context.Context, c config, port string) (stop func(), err error) {
	ctx, cancel := context.WithCancel(ctx)
	log := newWatcher("Listening on port")
	tunnel := exec.CommandContext(ctx, "gcloud", "compute", "start-iap-tunnel", "blog", "8081",
		"--project", c.project, "--zone", c.zone, "--local-host-port", "localhost:"+port)
	// gcloud is a Python program. Without this, it holds back the line that log waits for, because its output
	// isn't a terminal.
	tunnel.Env = append(os.Environ(), "PYTHONUNBUFFERED=1")
	tunnel.Stdout, tunnel.Stderr = log, log
	tunnel.Cancel = func() error { return tunnel.Process.Signal(syscall.SIGTERM) }
	tunnel.WaitDelay = 5 * time.Second
	if err := tunnel.Start(); err != nil {
		cancel()
		return nil, err
	}
	ended := make(chan struct{})
	go func() {
		tunnel.Wait() // The log says what went wrong.
		close(ended)
	}()
	stop = func() {
		cancel()
		<-ended
	}

	select {
	case <-log.seen:
		return stop, nil
	case <-ended:
	case <-time.After(30 * time.Second):
	}
	stop()
	return nil, errors.New("no tunnel to the VM\n" + log.String())
}

// watcher keeps what is written to it, and closes seen once that has text in it.
type watcher struct {
	seen chan struct{}
	text []byte

	mu    sync.Mutex
	log   bytes.Buffer
	found bool
}

func newWatcher(text string) *watcher {
	return &watcher{seen: make(chan struct{}), text: []byte(text)}
}

func (w *watcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log.Write(p)
	if !w.found && bytes.Contains(w.log.Bytes(), w.text) {
		w.found = true
		close(w.seen)
	}
	return len(p), nil
}

func (w *watcher) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.log.String()
}
