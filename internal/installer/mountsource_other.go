// SPDX-License-Identifier: BSD-3-Clause

//go:build !darwin

package installer

import "errors"

// bundleMountedFrom: App Translocation exists on macOS only.
func bundleMountedFrom(string) (string, error) {
	return "", errors.New("not a macOS system")
}
