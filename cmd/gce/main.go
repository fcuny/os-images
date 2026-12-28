// SPDX-License-Identifier: LGPL-2.1-or-later

// Command gce runs the blog on Google Cloud. It uses gcloud, as the account that gcloud is logged in with.
//
//	gce image VERSION   make the GCE image blog-VERSION
//	gce vm VERSION      start the VM blog from it, and print its addresses
//	gce status          print what runs on the VM, and what its last update checks found
//
// The defaults are the blog's own project. Set these to use another:
//
//	GCE_PROJECT  the project (fcuny-blog)
//	GCE_ZONE     the VM's zone (us-west1-a)
//	GCE_BUCKET   a private bucket, for uploading the image (fcuny-blog-images)
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"fcuny.net/os-images/internal/run"
)

const usage = run.UsageError(`gce COMMAND
  image VERSION   make the GCE image blog-VERSION
  vm VERSION      start the VM blog from it, and print its addresses
  status          print what runs on the VM, and what its last update checks found`)

func main() {
	run.Main("gce", func(ctx context.Context, args []string) error {
		return gce(ctx, run.Command, os.Stdout, args)
	})
}

func gce(ctx context.Context, command run.Func, stdout io.Writer, args []string) error {
	if len(args) == 0 {
		return usage
	}
	c := configFromEnv()
	name, args := args[0], args[1:]
	switch {
	case name == "status" && len(args) == 0:
		return status(ctx, stdout, c)
	case (name == "image" || name == "vm") && len(args) == 1:
		// It becomes part of a GCE image's name, and of a directory that image replaces.
		if !versionPattern.MatchString(args[0]) {
			return fmt.Errorf("not a version: %q (lowercase letters, digits and dashes)", args[0])
		}
		if name == "image" {
			return image(ctx, command, stdout, c, args[0])
		}
		return vm(ctx, command, stdout, c, args[0])
	}
	return usage
}

var versionPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

type config struct {
	project, zone, bucket string
}

func configFromEnv() config {
	return config{
		project: cmp.Or(os.Getenv("GCE_PROJECT"), "fcuny-blog"),
		zone:    cmp.Or(os.Getenv("GCE_ZONE"), "us-west1-a"),
		bucket:  cmp.Or(os.Getenv("GCE_BUCKET"), "fcuny-blog-images"),
	}
}

// region is the zone's: us-west1 for us-west1-a.
func (c config) region() string {
	if i := strings.LastIndex(c.zone, "-"); i >= 0 {
		return c.zone[:i]
	}
	return c.zone
}
