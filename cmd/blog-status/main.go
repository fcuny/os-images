// SPDX-License-Identifier: LGPL-2.1-or-later

// Command blog-status answers one HTTP request with what runs on the blog's machine, as text: the OS, what
// failed, and for each part its version, its last update check, and the image that check refused. Its standard
// input is the connection. status@.service runs it, as a user that can only read. `gce status` asks for it.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"fcuny.net/os-images/internal/run"
)

func main() {
	run.Main("blog-status", func(ctx context.Context, args []string) error {
		if len(args) != 0 {
			return run.UsageError("blog-status, with a connection as its standard input")
		}
		conn, err := net.FileConn(os.Stdin)
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		m := machine{command: run.Command, osRelease: "/usr/lib/os-release", blog: "/var/lib/blog"}
		return answer(conn, func() string { return m.report(ctx) })
	})
}

// answer reads a request and answers it.
func answer(conn io.ReadWriter, report func() string) error {
	// The whole request, or the client can lose the answer.
	request, err := http.ReadRequest(bufio.NewReader(io.LimitReader(conn, 64<<10)))
	if errors.Is(err, io.EOF) || errors.Is(err, os.ErrDeadlineExceeded) {
		return nil // Google's tunnel first connects without sending any.
	}
	if err != nil {
		return err
	}
	code, body := http.StatusOK, ""
	switch {
	case request.Method != http.MethodGet:
		code = http.StatusMethodNotAllowed
	case request.URL.Path != "/":
		code = http.StatusNotFound
	default:
		body = report()
	}
	if body == "" {
		body = http.StatusText(code) + "\n"
	}
	response := http.Response{
		StatusCode: code, ProtoMajor: 1, ProtoMinor: 1, Request: request, Close: true,
		Header: http.Header{
			"Content-Type":           {"text/plain; charset=utf-8"},
			"Cache-Control":          {"no-store"},
			"X-Content-Type-Options": {"nosniff"},
		},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)),
	}
	// In one write.
	var out bytes.Buffer
	if err := response.Write(&out); err != nil {
		return err
	}
	_, err = conn.Write(out.Bytes())
	return err
}
