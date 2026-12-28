// SPDX-License-Identifier: LGPL-2.1-or-later

package repo

import (
	"os"
	"path/filepath"
	"testing"
)

// The tests run in this package's directory, so this also checks that module is the one in go.mod.
func TestRoot(t *testing.T) {
	root, err := Root()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "repo", "repo.go")); err != nil {
		t.Errorf("%s isn't the top of the repository: %v", root, err)
	}
}

func TestRootOutside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if root, err := Root(); err == nil {
		t.Errorf("found %s from another module", root)
	}
}
