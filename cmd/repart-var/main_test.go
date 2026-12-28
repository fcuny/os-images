// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestRepart(t *testing.T) {
	outputs := map[string]string{"findmnt": "/dev/sda2", "lsblk": "sda"}
	want := []string{
		"findmnt -fno SOURCE /sysroot",
		"lsblk -no PKNAME /dev/sda2",
		"systemd-repart --dry-run=no --tpm2-device=auto --tpm2-pcrs=7+12" +
			" --tpm2-public-key=/run/systemd/tpm2-pcr-public-key.pem --tpm2-public-key-pcrs=11 /dev/sda",
	}
	for _, test := range []struct {
		fail, empty string
		calls       int
	}{
		{calls: 3}, {fail: "findmnt", calls: 1}, {empty: "findmnt", calls: 1},
		{fail: "lsblk", calls: 2}, {empty: "lsblk", calls: 2}, {fail: "systemd-repart", calls: 3},
	} {
		var calls []string
		err := repart(t.Context(), func(_ context.Context, stdout io.Writer, name string, args ...string) error {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if name == test.fail {
				return errors.New("failed")
			}
			if name != test.empty {
				fmt.Fprintln(stdout, outputs[name])
			}
			return nil
		}, io.Discard)
		if (err != nil) != (test.fail+test.empty != "") {
			t.Errorf("%+v: got error %v", test, err)
		}
		if !slices.Equal(calls, want[:test.calls]) {
			t.Errorf("%+v: got  %q\nwant %q", test, calls, want[:test.calls])
		}
	}
}
