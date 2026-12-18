// SPDX-License-Identifier: BSD-3-Clause

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// privateCopy streams src once into a new file in dir and returns that path and
// the sha256 of the bytes written. dir must not exist (it is created 0700, so
// nobody else could have prepared it) and the file is created exclusively with
// O_NOFOLLOW, so a symlink planted in its place is never written through. A
// failure after dir was created removes it again.
func privateCopy(src, dir string) (path, sum string, err error) {
	in, err := os.Open(src)
	if err != nil {
		return "", "", err
	}
	defer in.Close()
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	path = filepath.Join(dir, "in.dmg")
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		_ = out.Close()
		return "", "", err
	}
	if err := out.Close(); err != nil {
		return "", "", err
	}
	return path, hex.EncodeToString(h.Sum(nil)), nil
}

func TestPrivateCopy(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src.dmg")
	if err := os.WriteFile(src, []byte("dmg bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "copy")
	path, sum, err := privateCopy(src, dir)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256([]byte("dmg bytes"))
	if sum != hex.EncodeToString(s[:]) {
		t.Errorf("sum = %s", sum)
	}
	if b, _ := os.ReadFile(path); string(b) != "dmg bytes" {
		t.Errorf("copy holds %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", fi.Mode().Perm())
	}
}

// A directory that already exists (even one an attacker prepared) is refused and
// left as it was; a missing source creates nothing.
func TestPrivateCopyRefusesAnExistingDirectory(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src.dmg")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "copy")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep"), []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := privateCopy(src, dir); err == nil {
		t.Error("an existing directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep")); err != nil {
		t.Errorf("the existing directory was removed: %v", err)
	}
	gone := filepath.Join(base, "gone")
	if _, _, err := privateCopy(filepath.Join(base, "missing.dmg"), gone); err == nil {
		t.Error("a missing source was accepted")
	}
	if _, err := os.Lstat(gone); err == nil {
		t.Error("a missing source left a directory behind")
	}
}
