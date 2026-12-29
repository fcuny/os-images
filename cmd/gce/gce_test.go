// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"fcuny.net/os-images/internal/repo"
	"fcuny.net/os-images/internal/run"
)

// The status tests put a link to this program on the PATH as gcloud: it then stands in for the tunnel.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "gcloud" {
		fakeTunnel()
		return
	}
	os.Exit(m.Run())
}

// recorder stands in for gcloud and gh. It answers with the first of outputs whose key is in the command.
type recorder struct {
	calls   []string
	outputs map[string]string
	fail    string
}

func (r *recorder) run(_ context.Context, stdout io.Writer, name string, args ...string) error {
	call := name + " " + strings.Join(args, " ")
	r.calls = append(r.calls, call)
	if r.fail != "" && strings.Contains(call, r.fail) {
		return errors.New(r.fail + " failed")
	}
	for key, output := range r.outputs {
		if strings.Contains(call, key) {
			fmt.Fprintln(stdout, output)
		}
	}
	return nil
}

// clearEnv removes the settings that the person running the tests may have.
func clearEnv(t *testing.T) {
	for _, name := range []string{
		"GCE_PROJECT", "GCE_ZONE", "GCE_BUCKET", "DISK_TAR", "CERT", "BOOTC_REGISTRY", "PORT", "PYTHONUNBUFFERED",
	} {
		t.Setenv(name, "")
	}
}

// fakeRepo makes a repository with only the Secure Boot certificate, and goes there. It keeps the tests away
// from the real .state.
func fakeRepo(t *testing.T) string {
	real, err := repo.Root()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "images/blog/secureboot.crt"} {
		data, err := os.ReadFile(filepath.Join(real, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"image"}, {"image", "1", "2"}, {"vm"}, {"status", "now"}} {
		var r recorder
		err := gce(t.Context(), r.run, io.Discard, args)
		if want := run.UsageError(""); !errors.As(err, &want) || len(r.calls) != 0 {
			t.Errorf("%q: got %v and %q, want the usage", args, err, r.calls)
		}
	}
}

func TestVersion(t *testing.T) {
	for _, version := range []string{"", "..", "../../images", "1/2", "-1", "1-", "V1", "1 2"} {
		for _, command := range []string{"image", "vm"} {
			var r recorder
			if err := gce(t.Context(), r.run, io.Discard, []string{command, version}); err == nil || len(r.calls) != 0 {
				t.Errorf("%s %q: got %v and %q, want an error", command, version, err, r.calls)
			}
		}
	}
}

func TestImage(t *testing.T) {
	clearEnv(t)
	root := fakeRepo(t)
	stale := filepath.Join(root, ".state/out/blog-7-amd64/disk.tar.gz")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var r recorder
	if err := gce(t.Context(), r.run, io.Discard, []string{"image", "7"}); err != nil {
		t.Fatal(err)
	}
	der := root + "/.state/out/secureboot.der"
	want := []string{
		"gh run download --repo fcuny/os-images --name blog-7-amd64 --dir " + root + "/.state/out/blog-7-amd64",
		"gcloud storage cp " + stale + " gs://fcuny-blog-images/images/blog-7.gce.tar.gz --project fcuny-blog",
		"gcloud compute images create blog-7 --project fcuny-blog" +
			" --source-uri gs://fcuny-blog-images/images/blog-7.gce.tar.gz --architecture X86_64" +
			" --guest-os-features UEFI_COMPATIBLE,GVNIC --storage-location us-west1" +
			" --platform-key-file " + der + " --key-exchange-key-file " + der + " --signature-database-file " + der,
	}
	if !slices.Equal(r.calls, want) {
		t.Errorf("got  %q\nwant %q", r.calls, want)
	}
	// gh refuses to replace a file.
	if _, err := os.Stat(stale); err == nil {
		t.Error("an earlier download is still there")
	}
	data, err := os.ReadFile(der)
	if err != nil {
		t.Fatal(err)
	}
	crt, err := os.ReadFile("images/blog/secureboot.crt")
	if err != nil {
		t.Fatal(err)
	}
	if block, _ := pem.Decode(crt); !bytes.Equal(data, block.Bytes) {
		t.Error("secureboot.der isn't the certificate")
	}
}

func TestImageFromAnotherDisk(t *testing.T) {
	clearEnv(t)
	fakeRepo(t)
	t.Setenv("DISK_TAR", "/disks/disk.tar.gz")
	t.Setenv("GCE_PROJECT", "other")
	t.Setenv("GCE_ZONE", "europe-west4-b")
	t.Setenv("GCE_BUCKET", "bucket")
	var r recorder
	if err := gce(t.Context(), r.run, io.Discard, []string{"image", "test"}); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 ||
		r.calls[0] != "gcloud storage cp /disks/disk.tar.gz gs://bucket/images/blog-test.gce.tar.gz --project other" ||
		!strings.Contains(r.calls[1], " --storage-location europe-west4 ") {
		t.Errorf("got %q", r.calls)
	}
}

// Without its keys, the image would boot anything.
func TestImageWithBadCertificate(t *testing.T) {
	clearEnv(t)
	fakeRepo(t)
	for name, data := range map[string]string{
		"text": "not a certificate",
		"key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("key")})),
		"junk": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("junk")})),
	} {
		if err := os.WriteFile("bad.crt", []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CERT", "bad.crt")
		var r recorder
		if err := gce(t.Context(), r.run, io.Discard, []string{"image", "7"}); err == nil || len(r.calls) != 0 {
			t.Errorf("%s: got %v and %q, want an error", name, err, r.calls)
		}
	}
}

func TestImageStopsWhenTheUploadFails(t *testing.T) {
	clearEnv(t)
	fakeRepo(t)
	r := recorder{fail: "storage cp"}
	if err := gce(t.Context(), r.run, io.Discard, []string{"image", "7"}); err == nil || len(r.calls) != 2 {
		t.Errorf("got %v and %q", err, r.calls)
	}
}

func TestVM(t *testing.T) {
	clearEnv(t)
	r := recorder{outputs: map[string]string{
		"describe blog-ipv4":      "192.0.2.1",
		"describe blog-ipv6":      "2001:db8::1",
		"instances describe blog": "192.0.2.1\t2001:db8::1",
	}}
	var out bytes.Buffer
	if err := gce(t.Context(), r.run, &out, []string{"vm", "7"}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "192.0.2.1\t2001:db8::1\n" {
		t.Errorf("printed %q", got)
	}
	if len(r.calls) != 4 {
		t.Fatalf("got %q", r.calls)
	}
	want := "gcloud compute instances create blog --project fcuny-blog --zone us-west1-a" +
		" --machine-type e2-micro --image blog-7 --boot-disk-type pd-standard --boot-disk-size 20GB" +
		" --network-interface nic-type=GVNIC,subnet=blog-dual,stack-type=IPV4_IPV6,address=192.0.2.1," +
		"ipv6-network-tier=PREMIUM,external-ipv6-address=2001:db8::1,external-ipv6-prefix-length=96" +
		" --shielded-secure-boot --shielded-vtpm --shielded-integrity-monitoring" +
		" --tags blog --no-service-account --no-scopes"
	if r.calls[2] != want {
		t.Errorf("got  %s\nwant %s", r.calls[2], want)
	}
}

func TestVMWithoutAddress(t *testing.T) {
	clearEnv(t)
	for _, r := range []recorder{
		{fail: "blog-ipv6", outputs: map[string]string{"describe blog-ipv4": "192.0.2.1"}},
		{outputs: map[string]string{"describe blog-ipv4": "192.0.2.1"}},
	} {
		if err := gce(t.Context(), r.run, io.Discard, []string{"vm", "7"}); err == nil {
			t.Error("no error without an address")
		}
		for _, call := range r.calls {
			if strings.Contains(call, "instances create") {
				t.Errorf("made a VM without an address: %s", call)
			}
		}
	}
}

// fakeTunnel is `gcloud compute start-iap-tunnel`, with the VM at its other end. It says in a file that it was
// told to stop. Like Python, it holds back what it prints until it ends, unless PYTHONUNBUFFERED is set.
func fakeTunnel() {
	mode := os.Getenv("FAKE_TUNNEL")
	if mode == "refused" {
		fmt.Fprintln(os.Stderr, "ERROR: not authorized")
		os.Exit(1)
	}
	address := os.Args[slices.Index(os.Args, "--local-host-port")+1]
	listener, err := net.Listen("tcp", address)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "broken" {
			http.Error(w, "broken", http.StatusInternalServerError)
			return
		}
		fmt.Fprintln(w, strings.Join(os.Args[1:], " "))
	}))
	fmt.Fprintln(os.Stderr, "Testing if tunnel connection works.")
	stdout := bufio.NewWriter(os.Stdout)
	defer stdout.Flush()
	fmt.Fprintf(stdout, "Listening on port [%s].\n", address)
	if os.Getenv("PYTHONUNBUFFERED") != "" {
		stdout.Flush()
	}
	<-stop
	if err := os.WriteFile(os.Getenv("FAKE_TUNNEL_STOPPED"), nil, 0o644); err != nil {
		os.Exit(1)
	}
}

func TestStatus(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(program, filepath.Join(bin, "gcloud")); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ mode, output, err string }{
		{mode: "", output: "compute start-iap-tunnel blog 8081 --project fcuny-blog --zone us-west1-a --local-host-port localhost:"},
		{mode: "refused", err: "not authorized"},
		{mode: "broken", err: "500"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			clearEnv(t)
			listener, err := net.Listen("tcp", "localhost:0")
			if err != nil {
				t.Fatal(err)
			}
			_, port, _ := net.SplitHostPort(listener.Addr().String())
			listener.Close()
			stopped := filepath.Join(t.TempDir(), "stopped")
			t.Setenv("PATH", bin)
			t.Setenv("PORT", port)
			t.Setenv("FAKE_TUNNEL", test.mode)
			t.Setenv("FAKE_TUNNEL_STOPPED", stopped)

			var out bytes.Buffer
			err = gce(t.Context(), nil, &out, []string{"status"})
			if test.err == "" && err != nil || test.err != "" && (err == nil || !strings.Contains(err.Error(), test.err)) {
				t.Errorf("got error %v, want %q", err, test.err)
			}
			if test.output == "" && out.Len() != 0 || !strings.HasPrefix(out.String(), test.output) {
				t.Errorf("printed %q, want %q", out.String(), test.output)
			}
			if _, err := os.Stat(stopped); test.mode != "refused" && err != nil {
				t.Errorf("the tunnel wasn't told to stop: %v", err)
			}
		})
	}
}
