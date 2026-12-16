// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SystemApplications is the default destination: root-owned, for every user,
// installed by the privileged part. Any other destination is a folder of the
// person's, filled by their own unprivileged process.
const SystemApplications = appDir

// Destination is one place the person may choose to put Claimward.app.
type Destination struct {
	Name string
	Dir  string
}

// Destinations lists the choices: the system's Applications folder and, when
// it exists (a new account has none), the one in the person's home. A third,
// "another folder", is typed in.
func Destinations(home string) []Destination {
	ds := []Destination{{"Applications (all users)", SystemApplications}}
	if home != "" {
		mine := filepath.Join(home, "Applications")
		if fi, err := os.Lstat(mine); err == nil && fi.IsDir() {
			ds = append(ds, Destination{"Applications in your home folder", mine})
		}
	}
	return ds
}

// ValidateDestination accepts a folder to put the app in: an absolute, clean
// path of an existing directory, none of whose components is a symbolic link.
// The check is on the path as written, so what is validated is what is used.
func ValidateDestination(dir string) error {
	switch {
	case dir == "" || !filepath.IsAbs(dir):
		return fmt.Errorf("installer: destination %q is not an absolute path", dir)
	case strings.ContainsRune(dir, 0):
		return errors.New("installer: destination holds a NUL byte")
	case filepath.Clean(dir) != dir:
		return fmt.Errorf("installer: destination %q is not a clean path", dir)
	case dir == "/":
		return errors.New("installer: the root of the disk is not a destination")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("installer: destination: %w", err)
	}
	if real != dir {
		return fmt.Errorf("installer: destination %q goes through a symbolic link (%s)", dir, real)
	}
	fi, err := lstat("dest.lstat", dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("installer: destination %q is not a folder", dir)
	}
	return nil
}

// InstallApp copies src, a validated Claimward.app, into dir as the person
// running this process: nothing is made root's, so nothing here can be turned
// into a root-run file. It returns where the app now is.
func InstallApp(src, dir string) (string, error) {
	if err := ValidateDestination(dir); err != nil {
		return "", err
	}
	if err := ValidateApp(src); err != nil {
		return "", err
	}
	e := &Env{NoChown: true}
	app := filepath.Join(dir, AppName)
	if err := e.placeApp(src, app); err != nil {
		return "", err
	}
	return app, nil
}

// RemoveApp removes the Claimward.app in dir, as the person; a missing one is
// not an error.
func RemoveApp(dir string) error {
	if err := ValidateDestination(dir); err != nil {
		return err
	}
	return removeAll("remove.app", filepath.Join(dir, AppName))
}
