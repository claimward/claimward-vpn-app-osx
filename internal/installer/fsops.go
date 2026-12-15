// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"io/fs"
	"os"
	"path/filepath"
)

// fault is nil outside tests. A test sets it to make one named filesystem
// operation fail, which is how every error branch of the installer is held: the
// real calls cannot be made to fail on demand (a full disk, a file that
// vanishes between two calls, a root-only path).
var fault func(op, path string) error

func failed(op, path string) error {
	if fault == nil {
		return nil
	}
	return fault(op, path)
}

func lstat(op, path string) (fs.FileInfo, error) {
	if err := failed(op, path); err != nil {
		return nil, err
	}
	return os.Lstat(path)
}

func openFile(op, path string, flag int, perm fs.FileMode) (*os.File, error) {
	if err := failed(op, path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, flag, perm)
}

func mkdir(op, path string, perm fs.FileMode) error {
	if err := failed(op, path); err != nil {
		return err
	}
	return os.Mkdir(path, perm)
}

func mkdirAll(op, path string, perm fs.FileMode) error {
	if err := failed(op, path); err != nil {
		return err
	}
	return os.MkdirAll(path, perm)
}

func chmod(op, path string, mode fs.FileMode) error {
	if err := failed(op, path); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

func removeAll(op, path string) error {
	if err := failed(op, path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func rename(op, from, to string) error {
	if err := failed(op, to); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// closeFile closes f; a fault is reported after the close, as a late write
// error would be.
func closeFile(op string, f *os.File) error {
	err := f.Close()
	if fe := failed(op, f.Name()); fe != nil {
		return fe
	}
	return err
}

func writeTo(op string, f *os.File, b []byte) error {
	if err := failed(op, f.Name()); err != nil {
		return err
	}
	_, err := f.Write(b)
	return err
}

func relPath(op, base, target string) (string, error) {
	if err := failed(op, target); err != nil {
		return "", err
	}
	return filepath.Rel(base, target)
}

func entryInfo(op string, d fs.DirEntry) (fs.FileInfo, error) {
	if err := failed(op, d.Name()); err != nil {
		return nil, err
	}
	return d.Info()
}

// rootEntry stands for the walk's root when a fault is injected into the walk
// itself.
type rootEntry struct{}

func (rootEntry) Name() string               { return "" }
func (rootEntry) IsDir() bool                { return true }
func (rootEntry) Type() fs.FileMode          { return fs.ModeDir }
func (rootEntry) Info() (fs.FileInfo, error) { return nil, nil }

// walkDir is filepath.WalkDir; a fault is what the walk reports for its root.
func walkDir(op, root string, fn fs.WalkDirFunc) error {
	if err := failed(op, root); err != nil {
		return fn(root, rootEntry{}, err)
	}
	return filepath.WalkDir(root, fn)
}
