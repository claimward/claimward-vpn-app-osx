// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"path/filepath"
	"testing"
)

// The real statfs answers for a folder that exists, and says so for one that
// does not. What it answers for a translocated bundle is not testable here.
func TestBundleMountedFromAsksTheSystem(t *testing.T) {
	from, err := bundleMountedFrom(t.TempDir())
	if err != nil || from == "" {
		t.Errorf("a real folder: %q, %v", from, err)
	}
	if from, err := bundleMountedFrom(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Errorf("a missing folder: %q", from)
	}
}
