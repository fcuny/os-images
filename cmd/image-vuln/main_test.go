// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"fcuny.net/os-images/internal/run"
)

const (
	amd64Digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	arm64Digest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	index = `{"mediaType": "application/vnd.oci.image.index.v1+json", "manifests": [
		{"digest": "` + arm64Digest + `", "platform": {"architecture": "arm64"}},
		{"digest": "` + amd64Digest + `", "platform": {"architecture": "amd64"}}]}`
	manifest = `{"mediaType": "application/vnd.oci.image.manifest.v1+json"}`

	// The parts of Syft's and grype's output that matter here.
	sbom = `{
		"files": [
			{"SPDXID": "SPDXRef-File-skopeo", "fileName": "usr/bin/skopeo"},
			{"SPDXID": "SPDXRef-File-caddy", "fileName": "/usr/bin/caddy"},
			{"SPDXID": "SPDXRef-File-status", "fileName": "usr/lib/sysimage/dpkg/status"}],
		"relationships": [
			{"spdxElementId": "SPDXRef-DOCUMENT", "relatedSpdxElement": "SPDXRef-Package-go-1", "relationshipType": "DESCRIBES"},
			{"spdxElementId": "SPDXRef-Package-go-1", "relatedSpdxElement": "SPDXRef-File-skopeo", "relationshipType": "OTHER"},
			{"spdxElementId": "SPDXRef-Package-go-2", "relatedSpdxElement": "SPDXRef-File-caddy", "relationshipType": "OTHER"},
			{"spdxElementId": "SPDXRef-Package-deb-1", "relatedSpdxElement": "SPDXRef-File-status", "relationshipType": "OTHER"}]}`
	matches = `{"matches": [
		{"vulnerability": {"id": "GO-1", "severity": "Medium", "fix": {"state": "fixed", "versions": ["1.27.5"]}},
		 "artifact": {"id": "Package-go-2", "name": "stdlib", "version": "go1.27.3", "type": "go-module"}},
		{"vulnerability": {"id": "GO-1", "severity": "Medium", "fix": {"state": "fixed", "versions": ["1.26.9", "1.27.5"]}},
		 "artifact": {"id": "Package-go-1", "name": "stdlib", "version": "go1.26.1", "type": "go-module"}},
		{"vulnerability": {"id": "GO-2", "severity": "Critical", "fix": {"state": "fixed", "versions": []}},
		 "artifact": {"id": "Package-go-1", "name": "stdlib", "version": "go1.26.1", "type": "go-module"}},
		{"vulnerability": {"id": "CVE-1", "severity": "High", "fix": {"state": "fixed", "versions": ["2.43-10"]}},
		 "artifact": {"id": "Package-deb-1", "name": "libc6", "version": "2.43-9", "type": "deb", "upstreams": [{"name": "glibc"}]}},
		{"vulnerability": {"id": "CVE-1", "severity": "High", "fix": {"state": "fixed", "versions": ["2.43-10"]}},
		 "artifact": {"id": "Package-deb-2", "name": "libc-bin", "version": "2.43-9", "type": "deb", "upstreams": [{"name": "glibc"}]}},
		{"vulnerability": {"id": "CVE-2", "severity": "Strange", "fix": {"state": "not-fixed", "versions": []}},
		 "artifact": {"id": "Package-deb-3", "name": "zlib", "version": "1.3", "type": "deb"}}]}`
)

// fakeRegistry has the images, by name and tag.
func fakeRegistry(t *testing.T, images map[string]string) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if scope := r.URL.Query().Get("scope"); !strings.HasPrefix(scope, "repository:fcuny/os-images/") {
				t.Errorf("asked for the scope %q", scope)
			}
			fmt.Fprint(w, `{"token": "secret"}`)
			return
		}
		body, ok := images[strings.TrimPrefix(r.URL.Path, "/v2/fcuny/os-images/")]
		if r.Header.Get("Authorization") != "Bearer secret" || !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// tools stands in for gh and grype.
type tools struct {
	calls       []string
	attestation string
	matches     string
	fail        map[string]error
	scanned     string // The SBOM that grype got, and where.
	path        string
}

func newTools() *tools {
	return &tools{
		attestation: `[{"verificationResult": {"statement": {"predicate": ` + sbom + `}}}]`,
		matches:     matches,
	}
}

func (f *tools) run(_ context.Context, stdout io.Writer, name string, args ...string) error {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if err := f.fail[name]; err != nil {
		return err
	}
	if name == "gh" {
		fmt.Fprint(stdout, f.attestation)
		return nil
	}
	f.path = strings.TrimPrefix(args[0], "sbom:")
	data, err := os.ReadFile(f.path)
	f.scanned = string(data)
	fmt.Fprint(stdout, f.matches)
	return err
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"blog", "base"}, {"-no-such-flag", "blog"}, {"-arch"}, {"blog:v1", "-all"}} {
		fake := newTools()
		var usage run.UsageError
		if err := imageVuln(t.Context(), fake.run, "http://unused.invalid", io.Discard, args); !errors.As(err, &usage) {
			t.Errorf("%q: got %v, want the usage", args, err)
		}
	}
	for _, image := range []string{"", ":v1", "Blog", "../other:v1", "ghcr.io/fcuny/os-images/blog", "blog:", "blog:a/b", "blog:v1?x=y"} {
		fake := newTools()
		err := imageVuln(t.Context(), fake.run, "http://unused.invalid", io.Discard, []string{image})
		if err == nil || !strings.Contains(err.Error(), "not an image of this repository") {
			t.Errorf("%q: got %v", image, err)
		}
		if len(fake.calls) != 0 {
			t.Errorf("%q: ran %q", image, fake.calls)
		}
	}
}

func TestImageVuln(t *testing.T) {
	single := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))
	url := fakeRegistry(t, map[string]string{
		"blog/manifests/v13": index, "blog/manifests/latest": index, "blog/manifests/v13-amd64": manifest,
	})
	for _, test := range []struct{ args, tag, digest string }{
		{"blog:v13", "v13", amd64Digest},
		{"blog", "latest", amd64Digest},
		{"-arch arm64 blog:v13", "v13", arm64Digest},
		{"blog:v13-amd64", "v13-amd64", single},
	} {
		t.Run(test.args, func(t *testing.T) {
			fake := newTools()
			var out bytes.Buffer
			if err := imageVuln(t.Context(), fake.run, url, &out, strings.Fields(test.args)); err != nil {
				t.Fatal(err)
			}
			if want := "ghcr.io/fcuny/os-images/blog:" + test.tag + "\n" + test.digest + "\n\n"; !strings.HasPrefix(out.String(), want) {
				t.Errorf("got\n%s\nwant it to start with\n%s", out.String(), want)
			}
			if len(fake.calls) != 2 {
				t.Fatalf("ran %q", fake.calls)
			}
			// Without the workflow, anything that can sign for the repository could have written the SBOM.
			if want := "gh attestation verify oci://ghcr.io/fcuny/os-images/blog@" + test.digest + " --repo fcuny/os-images " +
				"--signer-workflow fcuny/os-images/.github/workflows/bootc-sbom.yml " +
				"--predicate-type https://spdx.dev/Document/v2.3 --format json"; fake.calls[0] != want {
				t.Errorf("got  %s\nwant %s", fake.calls[0], want)
			}
			if want := "grype sbom:" + fake.path + " --distro debian:14 --output json"; fake.calls[1] != want {
				t.Errorf("got  %s\nwant %s", fake.calls[1], want)
			}
			if fake.scanned != sbom {
				t.Errorf("grype got another SBOM: %s", fake.scanned)
			}
			if _, err := os.Stat(fake.path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s is still there: %v", fake.path, err)
			}
		})
	}
}

func TestResolveFails(t *testing.T) {
	url := fakeRegistry(t, map[string]string{
		"blog/manifests/v1":  index,
		"blog/manifests/odd": `{"mediaType": "application/json"}`,
		"blog/manifests/bad": strings.ReplaceAll(index, amd64Digest, "latest --repo other"),
	})
	for _, test := range []struct{ tag, arch, want string }{
		{"v1", "riscv64", "no image for riscv64, only for arm64, amd64"},
		{"v2", "amd64", "404"},
		{"odd", "amd64", "not an image"},
		{"bad", "amd64", "the digest"},
	} {
		if _, err := resolve(t.Context(), url, "fcuny/os-images/blog", test.tag, test.arch); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s for %s: got %v, want %q", test.tag, test.arch, err, test.want)
		}
	}
}

// Nothing may look like a report without vulnerabilities when a step failed.
func TestImageVulnFails(t *testing.T) {
	url := fakeRegistry(t, map[string]string{"blog/manifests/latest": index})
	missing := &exec.Error{Name: "it", Err: exec.ErrNotFound}
	for name, test := range map[string]struct {
		change func(*tools)
		want   string
	}{
		"no attestation":    {func(f *tools) { f.fail = map[string]error{"gh": errors.New("404")} }, "no signed SBOM"},
		"no gh":             {func(f *tools) { f.fail = map[string]error{"gh": missing} }, "brew install"},
		"no grype":          {func(f *tools) { f.fail = map[string]error{"grype": missing} }, "brew install"},
		"grype fails":       {func(f *tools) { f.fail = map[string]error{"grype": errors.New("no database")} }, "no database"},
		"empty attestation": {func(f *tools) { f.attestation = "[]" }, "gh verified no SBOM"},
		"empty report":      {func(f *tools) { f.matches = "{}" }, "no list of matches"},
		"unknown file": {func(f *tools) { f.matches = strings.ReplaceAll(matches, "Package-go-1", "Package-go-9") },
			"doesn't say which file has stdlib go1.26.1"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newTools()
			test.change(fake)
			var out bytes.Buffer
			err := imageVuln(t.Context(), fake.run, url, &out, []string{"blog"})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("got %v, want %q", err, test.want)
			}
			if out.Len() != 0 {
				t.Errorf("wrote %q", out.String())
			}
		})
	}
}

func TestReport(t *testing.T) {
	findings, err := findingsOf([]byte(matches), []byte(sbom))
	if err != nil {
		t.Fatal(err)
	}
	const fixable = `WHERE            CRITICAL  HIGH  MEDIUM  LOW  NEGLIGIBLE  UNKNOWN
/usr/bin/skopeo  1         0     1       0    0           0
glibc (Debian)   0         1     0       0    0           0
/usr/bin/caddy   0         0     1       0    0           0
`
	const details = `
/usr/bin/skopeo
  Critical  GO-2  stdlib  go1.26.1  fixed in a newer version
  Medium    GO-1  stdlib  go1.26.1  fixed in 1.26.9, 1.27.5

glibc (Debian)
  High  CVE-1  glibc  2.43-9  fixed in 2.43-10

/usr/bin/caddy
  Medium  GO-1  stdlib  go1.27.3  fixed in 1.27.5
`
	for _, test := range []struct {
		name     string
		findings []finding
		all      bool
		want     string
	}{
		{"fixable", findings, false, fixable + details + "\n1 more have no fix. -all lists them.\n"},
		{"all", findings, true, fixable + "zlib (Debian)    0         0     0       0    0           1\n" + details +
			"\nzlib (Debian)\n  Strange  CVE-2  zlib  1.3  no fix\n"},
		{"none", nil, false, "Nothing to fix.\n"},
	} {
		var out bytes.Buffer
		if err := report(&out, test.findings, test.all); err != nil {
			t.Fatal(err)
		}
		if out.String() != test.want {
			t.Errorf("%s: got\n%s\nwant\n%s", test.name, out.String(), test.want)
		}
	}
}
