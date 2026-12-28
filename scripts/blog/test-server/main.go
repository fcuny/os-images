// SPDX-License-Identifier: LGPL-2.1-or-later

// Command test-server stands in for the website's server in the boot test. It
// serves its version on the socket systemd passes, and says if it's confined.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

var version = "unknown" // set at build time

func main() {
	flag.String("metrics-addr", "", "ignored: the service sets it for the real server")
	flag.Parse()

	l, err := net.FileListener(os.NewFile(3, "systemd socket"))
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "Server", version)
	})
	http.HandleFunc("GET /cpuids/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "Module")
	})
	http.HandleFunc("GET /confined", func(w http.ResponseWriter, r *http.Request) {
		if reason := escape(); reason != "" {
			fmt.Fprintln(w, reason)
			return
		}
		fmt.Fprintln(w, "yes")
	})
	log.Fatal(http.Serve(l, nil))
}

// escape tries what the service must not allow, and returns what worked.
func escape() string {
	if os.Getuid() == 0 {
		return "runs as root"
	}
	if _, err := os.Stat("/var/lib"); err == nil {
		return "sees the machine's /var"
	}
	if err := os.WriteFile("/usr/bin/new", nil, 0o755); err == nil {
		return "can write to its image"
	}
	// The host of the test's VM, where the stand-in for the bucket listens.
	if c, err := net.DialTimeout("tcp", "10.0.2.2:9000", 2*time.Second); err == nil {
		c.Close()
		return "reaches the network"
	}
	return ""
}
