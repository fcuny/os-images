// SPDX-License-Identifier: LGPL-2.1-or-later

package siteimage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func write(t *testing.T, dir string, names ...string) {
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "site_9.raw", "site_10.raw", "site_20261228203321.raw", "site_20261227000000.raw", "site_1.2.raw",
		"site_1.10.raw", "site_1.raw", "current.raw", "refused", "site_3.raw.tmp", "other_99.raw", "sites_5.raw")
	got, err := List(dir, "site")
	want := []string{"site_20261228203321.raw", "site_20261227000000.raw", "site_10.raw", "site_9.raw",
		"site_1.10.raw", "site_1.2.raw", "site_1.raw"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got  %q, %v\nwant %q", got, err, want)
	}
	if _, err := List(filepath.Join(dir, "missing"), "site"); err == nil {
		t.Error("no error without the directory")
	}
}

func TestVersion(t *testing.T) {
	if got := Version("cpuids_20261228203321.raw", "cpuids"); got != "20261228203321" {
		t.Errorf("got %q", got)
	}
}

func TestSame(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, ".", "a", "b")
	if err := os.Link("a", "hard"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", "soft"); err != nil {
		t.Fatal(err)
	}
	for other, want := range map[string]bool{"a": true, "hard": true, "soft": true, "b": false, "missing": false} {
		if got := Same("a", other); got != want {
			t.Errorf("a and %s: got %v", other, got)
		}
	}
	if Same("missing", "missing") {
		t.Error("two missing files are the same")
	}
}
