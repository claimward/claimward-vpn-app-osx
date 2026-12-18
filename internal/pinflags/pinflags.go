// SPDX-License-Identifier: BSD-3-Clause

// Package pinflags validates the linker flags a helper.pin file carries before
// anything passes them to a toolchain: the file comes out of a DMG built
// elsewhere, and `go build -ldflags` accepts -o, -extld and friends, so an
// unchecked pin is code execution on the host.
package pinflags

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Pkg is the import path of the package that holds the pinned variables
// (cmd/pinldflags writes the same one).
const Pkg = "github.com/claimward/claimward-vpn-app-osx/internal/installer"

// MaxBytes bounds a pin file: two flags with 64-digit digests are about 330.
const MaxBytes = 4096

var shape = regexp.MustCompile(`^-X ` + regexp.QuoteMeta(Pkg) + `\.pinnedHelper=[0-9a-f]{64}( -X ` + regexp.QuoteMeta(Pkg) + `\.pinnedConfig=[0-9a-f]{64})?$`)

// Validate returns pin, unchanged, only when it is exactly what
// cmd/pinldflags writes (one -X pinnedHelper=<64 lowercase hex>, optionally
// followed by one -X pinnedConfig=<64 lowercase hex>) and nothing else.
func Validate(pin string) (string, error) {
	if len(pin) > MaxBytes || !shape.MatchString(pin) {
		return "", fmt.Errorf("helper.pin is not the pinnedHelper/pinnedConfig -X flags cmd/pinldflags writes (%d bytes): refused", len(pin))
	}
	return pin, nil
}

// ReadFileIn reads root/rel... only when no component of it leaves root through
// a symlink and it is a regular file (not a device) of at most MaxBytes bytes.
func ReadFileIn(root string, rel ...string) ([]byte, error) {
	top, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	p := filepath.Join(append([]string{top}, rel...)...)
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil, err
	}
	if r, err := filepath.Rel(top, real); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s resolves outside %s (%s)", p, root, real)
	}
	return readFile(p)
}

// readFile is ReadFileIn's last step: p itself must not be a link.
func readFile(p string) ([]byte, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file (%v)", p, fi.Mode().Type())
	}
	// The bytes read are bounded, whatever the size stat said (the file may grow).
	var b []byte
	f, err := os.Open(p)
	if err == nil {
		defer f.Close()
		b, err = io.ReadAll(io.LimitReader(f, MaxBytes+1))
	}
	if err != nil {
		return nil, err
	}
	if len(b) > MaxBytes {
		return nil, fmt.Errorf("%s is more than %d bytes", p, MaxBytes)
	}
	return b, nil
}
