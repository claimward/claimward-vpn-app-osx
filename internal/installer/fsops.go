// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// fault is nil outside tests. A test sets it to make one named filesystem
// operation report a failure, which is how every error branch of the installer
// is held: the real calls cannot be made to fail on demand (a full disk, a file
// that vanishes between two calls, a root-only path).
//
// Every wrapper does the real operation first and reports the fault after it,
// with the real result alongside: a caller that ignores the error carries on
// with a working value, so dropping a check is a silent success and not a crash
// or a failure further down that would hide it.
var fault func(op, path string) error

func failed(op, path string) error {
	if fault == nil {
		return nil
	}
	return fault(op, path)
}

func lstat(op, path string) (fs.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return fi, err
	}
	return fi, failed(op, path)
}

func openFile(op, path string, flag int, perm fs.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag, perm)
	if err != nil {
		return f, err
	}
	return f, failed(op, path)
}

func mkdir(op, path string, perm fs.FileMode) error {
	if err := os.Mkdir(path, perm); err != nil {
		return err
	}
	return failed(op, path)
}

func mkdirAll(op, path string, perm fs.FileMode) error {
	if err := os.MkdirAll(path, perm); err != nil {
		return err
	}
	return failed(op, path)
}

func chmod(op, path string, mode fs.FileMode) error {
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return failed(op, path)
}

func removeAll(op, path string) error {
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return failed(op, path)
}

func rename(op, from, to string) error {
	if err := osRename(from, to); err != nil {
		return err
	}
	return failed(op, to)
}

// closeFile closes f; a fault is reported after the close, as a late write
// error would be.
func closeFile(op string, f *os.File) error {
	if err := f.Close(); err != nil {
		return err
	}
	return failed(op, f.Name())
}

func writeTo(op string, f *os.File, b []byte) error {
	if _, err := f.Write(b); err != nil {
		return err
	}
	return failed(op, f.Name())
}

// osRename is replaced by a test to make a rename cross a volume.
var osRename = os.Rename

// openRoot opens dir as a root that no path inside it can leave.
func openRoot(op, dir string) (*os.Root, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	return r, failed(op, dir)
}

// rootStat is the root's own directory, as the opened descriptor sees it.
func rootStat(op string, r *os.Root) (fs.FileInfo, error) {
	fi, err := r.Stat(".")
	if err != nil {
		return fi, err
	}
	return fi, failed(op, r.Name())
}

// rootOpen opens name inside r; a path that leaves r is an error.
func rootOpen(op string, r *os.Root, name string, flag int) (*os.File, error) {
	f, err := r.OpenFile(name, flag, 0)
	if err != nil {
		return f, err
	}
	return f, failed(op, f.Name())
}

// fstat is replaced by a test, to make a descriptor report what the kernel
// never lets an O_DIRECTORY open report.
var fstat = (*os.File).Stat

// statOpen is fstat: the file the descriptor is, whatever the path now names.
func statOpen(op string, f *os.File) (fs.FileInfo, error) {
	fi, err := fstat(f)
	if err != nil {
		return fi, err
	}
	return fi, failed(op, f.Name())
}

func readDirOpen(op string, f *os.File) ([]fs.DirEntry, error) {
	es, err := f.ReadDir(-1)
	if err != nil {
		return es, err
	}
	return es, failed(op, f.Name())
}

// copyBytes is io.Copy; its error is the copy's, and a fault is reported after
// the bytes were written.
func copyBytes(op string, dst io.Writer, src io.Reader) (int64, error) {
	n, err := io.Copy(dst, src)
	if err != nil {
		return n, err
	}
	return n, failed(op, "copy")
}

func entryInfo(op string, d fs.DirEntry) (fs.FileInfo, error) {
	fi, err := d.Info()
	if err != nil {
		return fi, err
	}
	return fi, failed(op, d.Name())
}

// walkDir is filepath.WalkDir. A fault is what the walk reports for its root,
// after the walk has been made to the end: a callback that ignores it has seen
// every file.
func walkDir(op, root string, fn fs.WalkDirFunc) error {
	werr := filepath.WalkDir(root, fn)
	if werr != nil {
		return werr
	}
	if err := failed(op, root); err != nil {
		return fn(root, rootEntry{}, err)
	}
	return nil
}

// rootEntry stands for the walk's root when a fault is injected into the walk
// itself.
type rootEntry struct{}

func (rootEntry) Name() string               { return "" }
func (rootEntry) IsDir() bool                { return true }
func (rootEntry) Type() fs.FileMode          { return fs.ModeDir }
func (rootEntry) Info() (fs.FileInfo, error) { return nil, nil }
