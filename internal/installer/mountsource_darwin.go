// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin

package installer

import (
	"fmt"
	"syscall"
)

// bundleMountedFrom is the f_mntfromname of the volume holding path. App
// Translocation mounts the original bundle (nullfs) at its randomized path, so
// that is the original location. NOT VERIFIED on a macOS VM: the result is
// only used to find Claimward.app, which is checked against the pin.
func bundleMountedFrom(path string) (string, error) {
	var st syscall.Statfs_t
	if err := statfs(path, &st); err != nil {
		return "", err
	}
	var b []byte
	for _, c := range st.Mntfromname {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	if len(b) == 0 {
		return "", fmt.Errorf("%s: no mount source", path)
	}
	return string(b), nil
}
