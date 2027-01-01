// SPDX-License-Identifier: LGPL-2.1-or-later

package secureboot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// efivars makes a directory with the variables, as Linux shows them.
func efivars(t *testing.T, variables map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, value := range variables {
		if err := os.WriteFile(filepath.Join(dir, name+"-"+global), []byte("\x06\x00\x00\x00"+value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestMode(t *testing.T) {
	// Every combination of SetupMode, AuditMode and DeployedMode. The others are Unknown.
	want := map[[3]bool]Mode{
		{true, false, false}:  Setup,
		{true, true, false}:   Audit,
		{false, false, false}: User,
		{false, false, true}:  Deployed,
	}
	for i := range 8 {
		v := [3]bool{i&4 != 0, i&2 != 0, i&1 != 0}
		if got := mode(v[0], v[1], v[2]); got != want[v] {
			t.Errorf("%v: got %v, want %v", v, got, want[v])
		}
	}
}

func TestRead(t *testing.T) {
	const off, on = "\x00", "\x01"
	for want, variables := range map[string]map[string]string{
		"enabled (user)":     {"SecureBoot": on, "SetupMode": off, "AuditMode": off, "DeployedMode": off},
		"enabled (deployed)": {"SecureBoot": on, "SetupMode": off, "AuditMode": off, "DeployedMode": on},
		"disabled (setup)":   {"SecureBoot": off, "SetupMode": on, "AuditMode": off, "DeployedMode": off},
		"disabled (audit)":   {"SecureBoot": off, "SetupMode": on, "AuditMode": on, "DeployedMode": off},
		// Turned off, or keys enrolled since the boot.
		"disabled (user)": {"SecureBoot": off, "SetupMode": off, "AuditMode": off, "DeployedMode": off},
		// The platform key removed since the boot.
		"enabled (setup)":   {"SecureBoot": on, "SetupMode": on, "AuditMode": off, "DeployedMode": off},
		"enabled (unknown)": {"SecureBoot": on, "SetupMode": on, "AuditMode": off, "DeployedMode": on},
	} {
		if got, err := Read(efivars(t, variables)); err != nil || got.String() != want {
			t.Errorf("got %v, %v, want %s", got, err, want)
		}
	}
	// Firmware from before UEFI 2.5.
	for want, variables := range map[string]map[string]string{
		"enabled (user)":   {"SecureBoot": on, "SetupMode": off},
		"disabled (setup)": {"SecureBoot": off, "SetupMode": on},
	} {
		if got, err := Read(efivars(t, variables)); err != nil || got.String() != want {
			t.Errorf("old firmware: got %v, %v, want %s", got, err, want)
		}
	}
}

func TestReadErrors(t *testing.T) {
	const off, on = "\x00", "\x01"
	for name, test := range map[string]struct {
		variables map[string]string
		missing   bool
	}{
		"no variables":       {nil, true},
		"no SecureBoot":      {map[string]string{"SetupMode": off}, true},
		"no SetupMode":       {map[string]string{"SecureBoot": on}, true},
		"empty SecureBoot":   {map[string]string{"SecureBoot": "", "SetupMode": off}, false},
		"long SetupMode":     {map[string]string{"SecureBoot": on, "SetupMode": off + off}, false},
		"other AuditMode":    {map[string]string{"SecureBoot": on, "SetupMode": off, "AuditMode": "\x02"}, false},
		"empty DeployedMode": {map[string]string{"SecureBoot": on, "SetupMode": off, "DeployedMode": ""}, false},
	} {
		got, err := Read(efivars(t, test.variables))
		if err == nil || got != (State{}) || errors.Is(err, fs.ErrNotExist) != test.missing {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}
