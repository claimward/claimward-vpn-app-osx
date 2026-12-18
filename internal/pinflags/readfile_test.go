// SPDX-License-Identifier: BSD-3-Clause

package pinflags

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileIn(t *testing.T) {
	d := t.TempDir()
	outside := t.TempDir()
	put := func(dir, name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if b, err := ReadFileIn(d, "x"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %q, %v; want ErrNotExist", b, err)
	}
	if b, err := readFile(filepath.Join(d, "x")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("readFile of a missing file: %q, %v; want ErrNotExist", b, err)
	}
	put(d, "ok", "abc")
	if b, err := ReadFileIn(d, "ok"); err != nil || string(b) != "abc" {
		t.Errorf("ok = %q, %v", b, err)
	}
	put(d, "max", strings.Repeat("a", MaxBytes))
	if b, err := ReadFileIn(d, "max"); err != nil || len(b) != MaxBytes {
		t.Errorf("exactly the bound = %d bytes, %v", len(b), err)
	}
	put(d, "big", strings.Repeat("a", MaxBytes+1))
	if _, err := ReadFileIn(d, "big"); err == nil {
		t.Error("an oversized file was read")
	}
	secret := put(outside, "secret", "host file")
	if err := os.Symlink(secret, filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadFileIn(d, "link"); err == nil {
		t.Errorf("a symlink to a host file was followed: %q", b)
	}
	// A link inside root to another file of root is still refused: the pin must
	// be the file itself.
	if err := os.Symlink("ok", filepath.Join(d, "inner")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileIn(d, "inner"); err == nil {
		t.Error("a symlink was followed")
	}
	// A directory component that is a link out of root.
	if err := os.Symlink(outside, filepath.Join(d, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadFileIn(d, "dirlink", "secret"); err == nil {
		t.Errorf("a directory link out of root was followed: %q", b)
	}
	if err := os.Symlink("/dev/zero", filepath.Join(d, "zero")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileIn(d, "zero"); err == nil {
		t.Error("a device through a link was read")
	}
	if _, err := ReadFileIn(d, "."); err == nil {
		t.Error("a directory was read")
	}
	// pinflags.go exists beside this test: a root that cannot be resolved must not
	// fall back to the working directory.
	if b, err := ReadFileIn(filepath.Join(d, "missing"), "pinflags.go"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing root: %d bytes, %v; want ErrNotExist", len(b), err)
	}
	if _, err := ReadFileIn(filepath.Join(d, "missing"), "x"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing root: %v; want ErrNotExist", err)
	}
	// A root that is gone while its file name still resolves cannot be built;
	// a root that is a file has no children.
	if _, err := ReadFileIn(filepath.Join(d, "ok"), "x"); err == nil {
		t.Error("a file as root was accepted")
	}
	// A root that is itself a link is fine: the files are compared resolved.
	rootLink := filepath.Join(outside, "root")
	if err := os.Symlink(d, rootLink); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadFileIn(rootLink, "ok"); err != nil || string(b) != "abc" {
		t.Errorf("through a linked root = %q, %v", b, err)
	}
	// open fails on a file without permission.
	p := put(d, "noperm", "x")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		if _, err := ReadFileIn(d, "noperm"); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("an unreadable file: %v; want ErrPermission", err)
		}
	}
}
