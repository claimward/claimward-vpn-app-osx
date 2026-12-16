// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
)

// The two digests the installer was built with, set at link time by
// `task dmg:installer` from the helper it embeds:
//
//	-X <this package>.pinnedHelper=<hex SHA-256 of Contents/MacOS/claimward-helper>
//	-X <this package>.pinnedConfig=<hex SHA-256 of Resources/helper.json, or empty>
var (
	pinnedHelper string
	pinnedConfig string
)

// Pin is the trust anchor of an installation: what root accepts to install is
// the helper (and the helper.json) whose SHA-256 is baked into the installer
// executable, whatever path it came from, whoever could write to that path, and
// whatever volume it is on. Both are hexadecimal.
type Pin struct {
	// Helper is the SHA-256 of the helper executable. It must be set: an
	// installer built without it installs nothing.
	Helper string
	// Config is the SHA-256 of the bundled Resources/helper.json. Empty means
	// that the installer ships none, and one that is found is refused.
	Config string
}

// BuiltPin is the pin the installer was linked with.
func BuiltPin() Pin { return Pin{Helper: pinnedHelper, Config: pinnedConfig} }

// ErrNoPin is an installer built without the digest of its helper.
var ErrNoPin = errors.New("installer: this installer was built without the digest of its helper and installs nothing; build it with `task dmg:installer`")

// ErrPinMismatch is a helper or a configuration that is not the one this
// installer was built with: it was changed after the installer was built.
var ErrPinMismatch = errors.New("installer: the helper or its configuration is not the one this installer was built with; nothing was installed")

// digest decodes a pin to the 32 bytes of a SHA-256.
func digest(h string) ([]byte, error) {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("installer: the built-in digest %q is not a SHA-256", h)
	}
	return b, nil
}

// checkHelper compares the digest of the staged helper with the pin, in
// constant time.
func (p Pin) checkHelper(sum []byte) error {
	if p.Helper == "" {
		return ErrNoPin
	}
	want, err := digest(p.Helper)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(want, sum) != 1 {
		return fmt.Errorf("%w (helper)", ErrPinMismatch)
	}
	return nil
}

// checkConfig compares the staged helper.json (present or not) with the pin.
func (p Pin) checkConfig(present bool, sum []byte) error {
	if p.Config == "" {
		if present {
			return fmt.Errorf("%w (helper.json was not part of the build)", ErrPinMismatch)
		}
		return nil
	}
	if !present {
		return fmt.Errorf("%w (helper.json is missing)", ErrPinMismatch)
	}
	want, err := digest(p.Config)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(want, sum) != 1 {
		return fmt.Errorf("%w (helper.json)", ErrPinMismatch)
	}
	return nil
}
