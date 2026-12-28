// SPDX-License-Identifier: LGPL-2.1-or-later

// Package repo finds the files of this repository.
package repo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const module = "module fcuny.net/os-images\n"

// Root is the top of the repository that has the current directory in it.
func Root() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && strings.HasPrefix(string(data), module) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run this from the os-images repository")
		}
		dir = parent
	}
}
