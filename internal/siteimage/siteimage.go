// SPDX-License-Identifier: LGPL-2.1-or-later

// Package siteimage reads the directories where the blog's machine keeps the images of a site or of its server.
// systemd-sysupdate downloads them there as NAME_VERSION.raw, the name they are published under, and current.raw is
// the one in use.
package siteimage

import (
	"os"
	"slices"
	"strings"
)

// Current is the image in use: a symbolic link for a site, and a hard link for the server.
const Current = "current.raw"

// Used starts the name of a second hard link to an image that current.raw is or was a hard link to. systemd-sysupdate
// deletes old images by name, also the one in use, whose version would then be lost.
const Used = "used_"

// List is the files of the images called name in dir, newest first.
func List(dir, name string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), name+"_") && strings.HasSuffix(entry.Name(), ".raw") {
			files = append(files, entry.Name())
		}
	}
	Sort(files, name)
	return files, nil
}

// Sort puts the files of images called name in order, newest first.
func Sort(files []string, name string) {
	slices.SortFunc(files, func(a, b string) int { return compare(Version(b, name), Version(a, name)) })
}

// Version is the version in the file name of an image called name.
func Version(file, name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(file, name+"_"), ".raw")
}

// Same says if two paths lead to the same file. It's false if one of them doesn't exist.
func Same(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// Newer says if the version a is newer than b.
func Newer(a, b string) bool { return compare(a, b) > 0 }

// compare orders versions like sort -V does: the numbers in them by their value, and the rest as text.
func compare(a, b string) int {
	restA, restB := a, b
	for restA != "" && restB != "" {
		var x, y string
		x, restA = cut(restA, false)
		y, restB = cut(restB, false)
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
		x, restA = cut(restA, true)
		y, restB = cut(restB, true)
		x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
		if len(x) != len(y) {
			return len(x) - len(y)
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	if c := len(restA) - len(restB); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// cut splits s after its first characters that are all digits, or all something else.
func cut(s string, digits bool) (first, rest string) {
	i := strings.IndexFunc(s, func(r rune) bool { return (r >= '0' && r <= '9') != digits })
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}
