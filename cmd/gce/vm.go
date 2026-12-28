// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"fcuny.net/os-images/internal/run"
)

// vm starts the VM blog, an e2-micro, from the image blog-VERSION, with Secure Boot on. Its first boot makes the
// encrypted /var in the space of its 20G disk past the image's 10G. The machine and its disk fit GCP's free
// tier, which has one per month in the zone's region.
//
// It has IPv4 and IPv6: the reserved external addresses blog-ipv4 and blog-ipv6, in the subnet blog-dual, whose
// firewall lets in ports 80 and 443 for the network tag blog, and 8081 from Google's IAP tunnel. Recreating the
// VM (delete it, then this) keeps both addresses.
//
// It has no service account: nothing on it uses Google Cloud's API, and the default account can edit the whole
// project.
func vm(ctx context.Context, command run.Func, stdout io.Writer, c config, version string) error {
	ipv4, err := address(ctx, command, c, "blog-ipv4")
	if err != nil {
		return err
	}
	ipv6, err := address(ctx, command, c, "blog-ipv6")
	if err != nil {
		return err
	}
	network := strings.Join([]string{
		"nic-type=GVNIC", "subnet=blog-dual", "stack-type=IPV4_IPV6", "address=" + ipv4,
		"ipv6-network-tier=PREMIUM", "external-ipv6-address=" + ipv6, "external-ipv6-prefix-length=96",
	}, ",")
	if err := command(ctx, stdout, "gcloud", "compute", "instances", "create", "blog",
		"--project", c.project, "--zone", c.zone,
		"--machine-type", "e2-micro", "--image", "blog-"+version,
		"--boot-disk-type", "pd-standard", "--boot-disk-size", "20GB",
		"--network-interface", network,
		"--shielded-secure-boot", "--shielded-vtpm", "--shielded-integrity-monitoring",
		"--tags", "blog", "--no-service-account", "--no-scopes"); err != nil {
		return err
	}
	return command(ctx, stdout, "gcloud", "compute", "instances", "describe", "blog",
		"--project", c.project, "--zone", c.zone,
		"--format", "value(networkInterfaces[0].accessConfigs[0].natIP,networkInterfaces[0].ipv6AccessConfigs[0].externalIpv6)")
}

// address is a reserved address, by its name.
func address(ctx context.Context, command run.Func, c config, name string) (string, error) {
	var out bytes.Buffer
	if err := command(ctx, &out, "gcloud", "compute", "addresses", "describe", name,
		"--project", c.project, "--region", c.region(), "--format", "value(address)"); err != nil {
		return "", err
	}
	address := strings.TrimSpace(out.String())
	if address == "" {
		return "", fmt.Errorf("%s has no address", name)
	}
	return address, nil
}
