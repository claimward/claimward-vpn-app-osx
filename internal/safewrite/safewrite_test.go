// SPDX-License-Identifier: BSD-3-Clause

package safewrite

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileWritesAndReplaces(t *testing.T) {
	p := filepath.Join(t.TempDir(), "out")
	for _, want := range []string{"one", "two"} {
		if err := File(p, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(p); string(got) != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".safewrite-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks:", err)
	}
	err := File(link, []byte("x"), 0o644)
	if err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("err = %v, want a symlink refusal", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("target was written through: %q", got)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
}

func TestFileRefusesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "absent")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks:", err)
	}
	if err := File(link, []byte("x"), 0o644); err == nil {
		t.Fatal("a dangling symlink was accepted")
	}
	if _, err := os.Lstat(target); err == nil {
		t.Error("the dangling target was created")
	}
}

func TestFileErrorsWhenDirectoryMissing(t *testing.T) {
	err := File(filepath.Join(t.TempDir(), "nodir", "out"), []byte("x"), 0o644)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want the missing directory", err)
	}
}

func TestFileRemovesTempWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	// a non-empty directory at path: Lstat passes (not a link), rename fails.
	p := filepath.Join(dir, "out")
	if err := os.MkdirAll(filepath.Join(p, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := File(p, []byte("x"), 0o644); err == nil {
		t.Fatal("want an error")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".safewrite-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}
