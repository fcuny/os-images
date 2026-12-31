// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	ociIndex    = "application/vnd.oci.image.index.v1+json"
	ociManifest = "application/vnd.oci.image.manifest.v1+json"
)

var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// resolve is the digest of the image that a tag names. A tag such as v13 names an index, which has an image for each
// architecture. Only those have an SBOM.
func resolve(ctx context.Context, registryURL, name, tag, arch string) (string, error) {
	var token struct {
		Token string `json:"token"`
	}
	// The images are public, but ghcr.io still wants a token.
	body, err := get(ctx, registryURL+"/token?scope="+url.QueryEscape("repository:"+name+":pull"), nil)
	if err != nil {
		return "", fmt.Errorf("asking for %s: %w", name, err)
	}
	if err := json.Unmarshal(body, &token); err != nil {
		return "", fmt.Errorf("reading the registry's token: %w", err)
	}
	body, err = get(ctx, registryURL+"/v2/"+name+"/manifests/"+tag, http.Header{
		"Authorization": {"Bearer " + token.Token},
		"Accept":        {ociIndex + ", " + ociManifest},
	})
	if err != nil {
		return "", fmt.Errorf("looking for %s:%s: %w", name, tag, err)
	}

	var manifest struct {
		MediaType string `json:"mediaType"`
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return "", fmt.Errorf("reading the manifest of %s:%s: %w", name, tag, err)
	}
	switch manifest.MediaType {
	case ociManifest:
		return fmt.Sprintf("sha256:%x", sha256.Sum256(body)), nil
	case ociIndex:
	default:
		return "", fmt.Errorf("%s:%s is a %q, not an image", name, tag, manifest.MediaType)
	}
	var others []string
	for _, image := range manifest.Manifests {
		if image.Platform.Architecture != arch {
			others = append(others, image.Platform.Architecture)
			continue
		}
		if !digestPattern.MatchString(image.Digest) {
			return "", fmt.Errorf("%s:%s has an image with the digest %q", name, tag, image.Digest)
		}
		return image.Digest, nil
	}
	return "", fmt.Errorf("%s:%s has no image for %s, only for %s", name, tag, arch, strings.Join(others, ", "))
}

func get(ctx context.Context, address string, header http.Header) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	if header != nil {
		request.Header = header
	}
	client := http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the registry answers %s", response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, 4<<20))
}
