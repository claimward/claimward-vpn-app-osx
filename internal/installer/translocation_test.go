// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"errors"
	"testing"
)

const translocatedExe = "/private/var/folders/ab/cd/X/AppTranslocation/4A9C/d/Install Claimward.app/Contents/MacOS/claimward-installer"

func fakeMount(t *testing.T, from string, err error) *string {
	t.Helper()
	var asked string
	old := mountSource
	mountSource = func(bundle string) (string, error) {
		asked = bundle
		return from, err
	}
	t.Cleanup(func() { mountSource = old })
	return &asked
}

// A translocated launch finds Claimward.app where the person opened the
// installer from.
func TestSourceAppFromATranslocatedLaunch(t *testing.T) {
	for _, tc := range []struct {
		name, from, want string
	}{
		{"the bundle itself", "/Volumes/Claimward/Install Claimward.app", "/Volumes/Claimward/Claimward.app"},
		{"a folder", "/Users/me/Downloads", "/Users/me/Downloads/Claimward.app"},
		{"a disk image", "/Volumes/Claimward", "/Volumes/Claimward/Claimward.app"},
		{"a name like the marker", "/Volumes/AppTranslocationX/Install Claimward.app", "/Volumes/AppTranslocationX/Claimward.app"},
	} {
		asked := fakeMount(t, tc.from, nil)
		got, err := SourceApp(translocatedExe)
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v, want %q", tc.name, got, err, tc.want)
		}
		if want := "/private/var/folders/ab/cd/X/AppTranslocation/4A9C/d/Install Claimward.app"; *asked != want {
			t.Errorf("%s: asked about %q", tc.name, *asked)
		}
	}
}

// An answer that cannot be trusted as a place is a refusal that tells what to do.
func TestSourceAppRefusesAnUnusableOriginalLocation(t *testing.T) {
	for _, tc := range []struct {
		name, from string
		err        error
	}{
		{"no answer", "", errors.New("statfs: no")},
		{"an answer with an error", "/Volumes/Claimward", errors.New("statfs: no")},
		{"empty", "", nil},
		{"relative", "Downloads", nil},
		{"unclean", "/Users/me/../you", nil},
		{"itself translocated", "/private/var/folders/ab/AppTranslocation/1/d/Install Claimward.app", nil},
	} {
		fakeMount(t, tc.from, tc.err)
		got, err := SourceApp(translocatedExe)
		if !errors.Is(err, ErrTranslocated) {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
	}
}

// Outside a translocation the system is not asked.
func TestSourceAppDoesNotAskOutsideATranslocation(t *testing.T) {
	asked := fakeMount(t, "/elsewhere", nil)
	got, err := SourceApp("/Volumes/Claimward/Install Claimward.app/Contents/MacOS/claimward-installer")
	if err != nil || got != "/Volumes/Claimward/Claimward.app" || *asked != "" {
		t.Errorf("%q %v asked=%q", got, err, *asked)
	}
}
