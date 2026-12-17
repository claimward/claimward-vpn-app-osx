// SPDX-License-Identifier: BSD-3-Clause

// Package safewrite writes a build output without ever writing through a link.
package safewrite

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
)

// File writes data to path with mode perm. It refuses a symlink at path, then
// renames a temporary file of the same directory onto it: the rename replaces a
// directory entry and never follows one, so even a link planted after the check
// is not written through. The temporary file is removed on failure.
func File(path string, data []byte, perm os.FileMode) error {
	fi, err := os.Lstat(path)
	switch {
	case err == nil && fi.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink: refusing to write through it", path)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	// O_EXCL: a name that exists (a link planted there included) is never opened.
	tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".safewrite-%d-%016x", os.Getpid(), rand.Uint64()))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, perm)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
