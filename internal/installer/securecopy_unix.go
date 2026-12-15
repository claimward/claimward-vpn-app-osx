// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// What the copy refuses to follow. O_NOFOLLOW makes a final symbolic link an
// error instead of its target; O_NONBLOCK keeps a file swapped for a FIFO from
// blocking the open; O_DIRECTORY makes a directory that was swapped for a file
// an error.
const (
	openFileFlags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	openDirFlags  = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_DIRECTORY
)

// budget is what is left of the bounds while a tree is copied: the bounds are
// enforced on the bytes and entries actually read, not on what an earlier walk
// saw.
type budget struct {
	files, dirs int
	bytes       int64
}

func newBudget() *budget { return &budget{maxFiles, maxFiles, maxTreeBytes} }

// copyTree copies src to dst (which must not exist), every directory 0755 and
// every file 0755 or 0644 by whether the source is executable, owned by
// root:wheel, following no link. src is opened as a root no path can leave,
// every directory is opened without following a link and every file is
// examined through its open descriptor, so a swap after ValidateApp reaches
// nothing outside src.
func (e *Env) copyTree(src, dst string) error {
	lfi, err := lstat("copy.lstat", src)
	if err != nil {
		return err
	}
	if !lfi.IsDir() {
		return fmt.Errorf("installer: %s is not a directory", src)
	}
	root, err := openRoot("copy.root", src)
	if err != nil {
		return err
	}
	defer root.Close()
	rfi, err := rootStat("copy.root.stat", root)
	if err != nil {
		return err
	}
	if !os.SameFile(lfi, rfi) {
		return fmt.Errorf("installer: %s changed while it was opened", src)
	}
	return e.copyDir(root, ".", dst, newBudget())
}

func (e *Env) copyDir(root *os.Root, rel, dst string, b *budget) error {
	if b.dirs--; b.dirs < 0 {
		return fmt.Errorf("installer: %s has too many folders to be Claimward.app", root.Name())
	}
	d, err := rootOpen("copy.dir.open", root, rel, openDirFlags)
	if err != nil {
		return err
	}
	defer d.Close()
	fi, err := statOpen("copy.dir.stat", d)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("installer: %s is not a directory", filepath.Join(root.Name(), rel))
	}
	entries, err := readDirOpen("copy.dir.read", d)
	if err != nil {
		return err
	}
	if err := mkdir("copy.mkdir", dst, 0o755); err != nil {
		return err
	}
	if err := e.own(dst); err != nil {
		return err
	}
	for _, ent := range entries {
		child, to := filepath.Join(rel, ent.Name()), filepath.Join(dst, ent.Name())
		switch {
		case ent.IsDir():
			err = e.copyDir(root, child, to, b)
		case ent.Type().IsRegular():
			err = e.copyEntry(root, child, to, b)
		default:
			err = fmt.Errorf("installer: %s is not a regular file or directory", filepath.Join(root.Name(), child))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) copyEntry(root *os.Root, rel, dst string, b *budget) error {
	in, err := rootOpen("copy.open.src", root, rel, openFileFlags)
	if err != nil {
		return err
	}
	defer in.Close()
	return e.copyOpened(in, dst, 0, b)
}

// copyFile writes a new file, which must not exist, with the given mode and
// root:wheel as its owner, from src opened without following a link.
func (e *Env) copyFile(src, dst string, mode fs.FileMode) error {
	in, err := openFile("copy.open.src", src, openFileFlags, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	return e.copyOpened(in, dst, mode, newBudget())
}

// copyOpened copies the open file in to a new dst. in must be a regular file
// (the descriptor is examined, not the path), and no more than its size, nor
// more than the budget, is read from it: a file that grows while it is copied
// is an error and not a full disk. A mode of 0 is 0755 for an executable
// source and 0644 otherwise.
func (e *Env) copyOpened(in *os.File, dst string, mode fs.FileMode, b *budget) error {
	fi, err := statOpen("copy.fstat", in)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("installer: %s is not a regular file", in.Name())
	}
	if b.files--; b.files < 0 {
		return fmt.Errorf("installer: %s has too many files to be Claimward.app", filepath.Dir(in.Name()))
	}
	size := fi.Size()
	if size > b.bytes {
		return fmt.Errorf("installer: %s is too large to be Claimward.app", in.Name())
	}
	if mode == 0 {
		mode = 0o644
		if fi.Mode()&0o111 != 0 {
			mode = 0o755
		}
	}
	out, err := openFile("copy.open.dst", dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := copyBytes("copy.write", out, io.LimitReader(in, size+1))
	if err != nil {
		out.Close()
		return err
	}
	if n != size {
		out.Close()
		return fmt.Errorf("installer: %s changed while it was copied", in.Name())
	}
	b.bytes -= n
	if err := closeFile("copy.close", out); err != nil {
		return err
	}
	if err := chmod("copy.chmod", dst, mode); err != nil {
		return err
	}
	return e.own(dst)
}

// mntRdonly is MNT_RDONLY (darwin, <sys/mount.h>) and ST_RDONLY (linux): the
// volume is mounted read-only.
const mntRdonly = 0x1

// ownerOf is the owner of a file as recorded in its inode; a test replaces it.
var ownerOf = func(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// ErrUntrustedSource is a source Claimward.app that a user without
// administrator rights can change.
var ErrUntrustedSource = errors.New("installer: Claimward.app is in a place that a user without administrator rights can change: run the installer from the mounted Claimward disk image, without copying it")

// trustSource is what the privileged modes call before they read the source.
// A test replaces it with a check that accepts.
var trustSource = checkTrusted

// checkTrusted accepts src only when nothing but root can change it: its
// volume is mounted read-only, or every entry from src down is owned by root
// and not writable by its group or by others. A process of an unprivileged user
// that never knew the administrator's password could otherwise replace the
// helper before root copies it, and root would run it.
func checkTrusted(src string) error {
	var st syscall.Statfs_t
	if err := statfs(src, &st); err != nil {
		return fmt.Errorf("installer: %s: %w", src, err)
	}
	if uint64(st.Flags)&mntRdonly != 0 {
		return nil
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := entryInfo("trust.info", d)
		if err != nil {
			return err
		}
		if uid, ok := ownerOf(fi); !ok || uid != 0 || fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%w (%s)", ErrUntrustedSource, path)
		}
		return nil
	})
}
