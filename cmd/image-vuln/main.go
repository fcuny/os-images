// SPDX-License-Identifier: LGPL-2.1-or-later

// Command image-vuln lists the known vulnerabilities of a published image, and the program or the Debian package
// that has each one. It reads the image's signed SBOM, so it doesn't download the image. It needs gh, logged in,
// and grype.
//
//	image-vuln [-all] [-arch ARCH] NAME[:TAG]
//
// NAME is an image of this repository, such as blog. It lists the vulnerabilities that have a fix; -all adds the
// others. ARCH is amd64 unless you say otherwise, and changes nothing for a tag that has only one image.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"fcuny.net/os-images/internal/run"
)

const (
	registry   = "ghcr.io"
	repository = "fcuny/os-images"

	// The Debian release of images/base. forky's os-release has no version yet, and without one grype uses the
	// data of every release.
	distro = "debian:14"
)

const usage = run.UsageError(`image-vuln [-all] [-arch ARCH] NAME[:TAG]
  NAME[:TAG]   an image of this repository, such as blog:v13; TAG is latest by default
  -all         also list the vulnerabilities that have no fix
  -arch ARCH   the architecture of the image (amd64)`)

func main() {
	run.Main("image-vuln", func(ctx context.Context, args []string) error {
		return imageVuln(ctx, run.Command, "https://"+registry, os.Stdout, args)
	})
}

var imagePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*)(?::([A-Za-z0-9_][A-Za-z0-9_.-]{0,127}))?$`)

// imageVuln asks the registry at registryURL which image the arguments mean, and writes the report on it.
func imageVuln(ctx context.Context, command run.Func, registryURL string, stdout io.Writer, args []string) error {
	flags := flag.NewFlagSet("image-vuln", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	all := flags.Bool("all", false, "")
	arch := flags.String("arch", "amd64", "")
	if flags.Parse(args) != nil || flags.NArg() != 1 {
		return usage
	}
	parts := imagePattern.FindStringSubmatch(flags.Arg(0))
	if parts == nil {
		return fmt.Errorf("not an image of this repository: %q (use a name such as blog:v13)", flags.Arg(0))
	}
	name, tag := repository+"/"+parts[1], parts[2]
	if tag == "" {
		tag = "latest"
	}

	digest, err := resolve(ctx, registryURL, name, tag, *arch)
	if err != nil {
		return err
	}
	sbom, err := signedSBOM(ctx, command, registry+"/"+name+"@"+digest)
	if err != nil {
		return err
	}
	matches, err := scan(ctx, command, sbom)
	if err != nil {
		return err
	}
	findings, err := findingsOf(matches, sbom)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s/%s:%s\n%s\n\n", registry, name, tag, digest)
	return report(stdout, findings, *all)
}

// signedSBOM is the SBOM of an image, in SPDX, once gh has checked that this repository's workflow signed it.
func signedSBOM(ctx context.Context, command run.Func, image string) ([]byte, error) {
	var out bytes.Buffer
	err := command(ctx, &out, "gh", "attestation", "verify", "oci://"+image, "--repo", repository,
		"--signer-workflow", repository+"/.github/workflows/bootc-sbom.yml",
		"--predicate-type", "https://spdx.dev/Document/v2.3", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("no signed SBOM for %s (the oldest images have none): %w", image, install(err))
	}
	var attestations []struct {
		VerificationResult struct {
			Statement struct {
				Predicate json.RawMessage `json:"predicate"`
			} `json:"statement"`
		} `json:"verificationResult"`
	}
	if err := json.Unmarshal(out.Bytes(), &attestations); err != nil {
		return nil, fmt.Errorf("reading what gh verified: %w", err)
	}
	if len(attestations) == 0 || len(attestations[0].VerificationResult.Statement.Predicate) == 0 {
		return nil, errors.New("gh verified no SBOM")
	}
	return attestations[0].VerificationResult.Statement.Predicate, nil
}

// scan is what grype says about an SBOM, in JSON.
func scan(ctx context.Context, command run.Func, sbom []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "image-vuln-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "sbom.spdx.json")
	if err := os.WriteFile(path, sbom, 0o600); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := command(ctx, &out, "grype", "sbom:"+path, "--distro", distro, "--output", "json"); err != nil {
		return nil, install(err)
	}
	return out.Bytes(), nil
}

// install adds what to do about a program that isn't there.
func install(err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w; on macOS, install it with: brew install gh grype", err)
	}
	return err
}
