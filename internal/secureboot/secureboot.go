// SPDX-License-Identifier: LGPL-2.1-or-later

// Package secureboot tells which Secure Boot mode the machine's firmware is in.
//
// It only uses the standard library, and mode doesn't depend on how the variables are read, so that it can move to
// go-uefi (https://github.com/Foxboron/go-uefi/issues/26).
package secureboot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Mode is one of the modes in the UEFI specification, section 32.3, or Disabled.
type Mode int

const (
	// Unknown is a combination of variables that the specification doesn't have.
	Unknown Mode = iota
	// Disabled is Secure Boot turned off, with a platform key. The specification has no name for it.
	Disabled
	// Setup has no platform key: anyone can enroll keys, and the firmware runs unsigned programs.
	Setup
	// Audit is Setup, but the firmware also records which programs it would have refused.
	Audit
	// User has a platform key: the firmware checks signatures, and only takes signed changes to its keys.
	User
	// Deployed is User, but harder to leave.
	Deployed
)

func (m Mode) String() string {
	switch m {
	case Disabled:
		return "disabled"
	case Setup:
		return "setup"
	case Audit:
		return "audit"
	case User:
		return "user"
	case Deployed:
		return "deployed"
	}
	return "unknown"
}

// Enabled says whether the firmware refuses programs that aren't signed.
func (m Mode) Enabled() bool { return m == User || m == Deployed }

const (
	// Efivars is where Linux shows the firmware's variables.
	Efivars = "/sys/firmware/efi/efivars"
	// global is the vendor of the variables that the specification defines.
	global = "8be4df61-93ca-11d2-aa0d-00e098032b8c"
)

// Read is the mode, from the variables in dir. The error is fs.ErrNotExist without UEFI or Secure Boot.
func Read(dir string) (Mode, error) {
	secureBoot, err := flag(dir, "SecureBoot")
	if err != nil {
		return Unknown, err
	}
	// Without this one, Setup could pass for something else.
	setupMode, err := flag(dir, "SetupMode")
	if err != nil {
		return Unknown, err
	}
	// Firmware from before UEFI 2.5 doesn't have these two, nor their modes.
	auditMode, err := flag(dir, "AuditMode")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Unknown, err
	}
	deployedMode, err := flag(dir, "DeployedMode")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Unknown, err
	}
	return mode(secureBoot, setupMode, auditMode, deployedMode), nil
}

func mode(secureBoot, setupMode, auditMode, deployedMode bool) Mode {
	type variables struct{ secureBoot, setupMode, auditMode, deployedMode bool }
	switch (variables{secureBoot, setupMode, auditMode, deployedMode}) {
	case variables{}:
		return Disabled
	case variables{setupMode: true}:
		return Setup
	case variables{setupMode: true, auditMode: true}:
		return Audit
	case variables{secureBoot: true}:
		return User
	case variables{secureBoot: true, deployedMode: true}:
		return Deployed
	}
	return Unknown
}

// flag reads a variable that is 0 or 1. Linux puts four bytes with its attributes first.
func flag(dir, name string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, name+"-"+global))
	if err != nil {
		return false, err
	}
	if len(data) != 5 || data[4] > 1 {
		return false, fmt.Errorf("%s isn't 0 or 1: %x", name, data)
	}
	return data[4] == 1, nil
}
