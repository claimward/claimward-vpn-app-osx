// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The name the system gives is returned whole, an empty one is refused, and a
// failing statfs is passed on as itself.
func TestBundleMountedFromReadsTheName(t *testing.T) {
	old := statfs
	t.Cleanup(func() { statfs = old })
	boom := errors.New("boom")
	for _, tc := range []struct {
		name    string
		set     string
		err     error
		want    string
		wantErr string
	}{
		{"a name", "/Volumes/Claimward", nil, "/Volumes/Claimward", ""},
		{"no name", "", nil, "", "no mount source"},
		{"an error", "/Volumes/Claimward", boom, "", "boom"},
	} {
		statfs = func(path string, st *syscall.Statfs_t) error {
			for i, c := range []byte(tc.set) {
				st.Mntfromname[i] = int8(c)
			}
			return tc.err
		}
		got, err := bundleMountedFrom("/x")
		if tc.wantErr == "" {
			if err != nil || got != tc.want {
				t.Errorf("%s: %q, %v", tc.name, got, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != "" {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
		if tc.err != nil && !errors.Is(err, tc.err) {
			t.Errorf("%s: not passed on as itself: %v", tc.name, err)
		}
	}
}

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
