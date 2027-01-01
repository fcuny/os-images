// SPDX-License-Identifier: LGPL-2.1-or-later

// Package secureboot tells the state of Secure Boot on this machine: which mode the firmware is in, and whether it
// checks signatures. The mode doesn't say the second one.
package secureboot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Mode is one of the modes in the UEFI specification, section 32.3. It can change while the machine runs: enrolling a
// platform key ends Setup at once.
type Mode int

const (
	// Unknown is a combination of variables that the specification doesn't have.
	Unknown Mode = iota
	// Setup has no platform key: anyone can enroll keys.
	Setup
	// Audit has no platform key either, and the firmware records which programs it would have refused.
	Audit
	// User has a platform key: the firmware only takes signed changes to its keys.
	User
	// Deployed is User, but harder to leave.
	Deployed
)

func (m Mode) String() string {
	switch m {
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

// State is what the firmware says about Secure Boot.
type State struct {
	// Enabled says whether the firmware checks signatures during this boot. A change of the keys doesn't change it
	// until the next one, so it can be true in Setup, and false in User.
	Enabled bool
	Mode    Mode
}

// String is the state in the style of bootctl, such as "enabled (user)".
func (s State) String() string {
	if s.Enabled {
		return "enabled (" + s.Mode.String() + ")"
	}
	return "disabled (" + s.Mode.String() + ")"
}

const (
	// Efivars is where Linux shows the firmware's variables.
	Efivars = "/sys/firmware/efi/efivars"
	// global is EFI_GLOBAL_VARIABLE, the vendor GUID that the specification gives the variables it defines
	// (section 3.3). Linux adds it to the name of their files.
	global = "8be4df61-93ca-11d2-aa0d-00e098032b8c"
)

// Read is the state, from the variables in dir. The error is fs.ErrNotExist without UEFI or Secure Boot.
func Read(dir string) (State, error) {
	enabled, err := flag(dir, "SecureBoot")
	if err != nil {
		return State{}, err
	}
	// Without this one, Setup could pass for User.
	setupMode, err := flag(dir, "SetupMode")
	if err != nil {
		return State{}, err
	}
	// Firmware from before UEFI 2.5 doesn't have these two, nor their modes.
	auditMode, err := flag(dir, "AuditMode")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}
	deployedMode, err := flag(dir, "DeployedMode")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}
	return State{Enabled: enabled, Mode: mode(setupMode, auditMode, deployedMode)}, nil
}

func mode(setupMode, auditMode, deployedMode bool) Mode {
	type variables struct{ setupMode, auditMode, deployedMode bool }
	switch (variables{setupMode, auditMode, deployedMode}) {
	case variables{setupMode: true}:
		return Setup
	case variables{setupMode: true, auditMode: true}:
		return Audit
	case variables{}:
		return User
	case variables{deployedMode: true}:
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
