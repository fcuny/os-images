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
	// Every combination of SecureBoot, SetupMode, AuditMode and DeployedMode. The others are Unknown.
	want := map[[4]bool]Mode{
		{false, false, false, false}: Disabled,
		{false, true, false, false}:  Setup,
		{false, true, true, false}:   Audit,
		{true, false, false, false}:  User,
		{true, false, false, true}:   Deployed,
	}
	for i := range 16 {
		v := [4]bool{i&8 != 0, i&4 != 0, i&2 != 0, i&1 != 0}
		if got := mode(v[0], v[1], v[2], v[3]); got != want[v] {
			t.Errorf("%v: got %v, want %v", v, got, want[v])
		}
	}
}

func TestNames(t *testing.T) {
	for mode, want := range map[Mode]struct {
		name    string
		enabled bool
	}{
		Unknown: {"unknown", false}, Disabled: {"disabled", false}, Setup: {"setup", false}, Audit: {"audit", false},
		User: {"user", true}, Deployed: {"deployed", true}, Mode(42): {"unknown", false},
	} {
		if mode.String() != want.name || mode.Enabled() != want.enabled {
			t.Errorf("got %v, %v, want %v", mode, mode.Enabled(), want)
		}
	}
}

func TestRead(t *testing.T) {
	const off, on = "\x00", "\x01"
	for name, test := range map[string]struct {
		variables map[string]string
		want      Mode
	}{
		"user":         {map[string]string{"SecureBoot": on, "SetupMode": off, "AuditMode": off, "DeployedMode": off}, User},
		"deployed":     {map[string]string{"SecureBoot": on, "SetupMode": off, "AuditMode": off, "DeployedMode": on}, Deployed},
		"setup":        {map[string]string{"SecureBoot": off, "SetupMode": on, "AuditMode": off, "DeployedMode": off}, Setup},
		"audit":        {map[string]string{"SecureBoot": off, "SetupMode": on, "AuditMode": on, "DeployedMode": off}, Audit},
		"old firmware": {map[string]string{"SecureBoot": on, "SetupMode": off}, User},
	} {
		if got, err := Read(efivars(t, test.variables)); err != nil || got != test.want {
			t.Errorf("%s: got %v, %v, want %v", name, got, err, test.want)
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
		"no SetupMode":       {map[string]string{"SecureBoot": on}, true},
		"empty SecureBoot":   {map[string]string{"SecureBoot": "", "SetupMode": off}, false},
		"long SetupMode":     {map[string]string{"SecureBoot": on, "SetupMode": off + off}, false},
		"other AuditMode":    {map[string]string{"SecureBoot": on, "SetupMode": off, "AuditMode": "\x02"}, false},
		"empty DeployedMode": {map[string]string{"SecureBoot": on, "SetupMode": off, "DeployedMode": ""}, false},
	} {
		got, err := Read(efivars(t, test.variables))
		if err == nil || got != Unknown || errors.Is(err, fs.ErrNotExist) != test.missing {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}
