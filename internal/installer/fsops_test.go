// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"os"
	"path/filepath"
	"testing"
)

// With no fault set, a wrapper reports exactly what the real call reports: a
// real failure is never replaced by the (absent) fault's answer.
func TestWrappersReportTheRealError(t *testing.T) {
	if fault != nil {
		t.Fatal("a fault is set")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing", "child")

	if err := mkdir("t", dir, 0o755); err == nil {
		t.Error("mkdir of an existing folder")
	}
	if err := mkdirAll("t", filepath.Join(file, "sub"), 0o755); err == nil {
		t.Error("mkdirAll under a file")
	}
	if err := chmod("t", missing, 0o755); err == nil {
		t.Error("chmod of a missing path")
	}
	if err := rename("t", missing, filepath.Join(dir, "to")); err == nil {
		t.Error("rename of a missing path")
	}

	if _, err := lstat("t", missing); err == nil {
		t.Error("lstat of a missing path")
	}
	if _, err := openFile("t", missing, os.O_RDONLY, 0); err == nil {
		t.Error("open of a missing path")
	}
	if _, err := relPath("t", "/abs", "rel"); err == nil {
		t.Error("relPath of an absolute and a relative path")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatal(entries, err)
	}
	gone := filepath.Join(dir, "gone")
	if err := os.WriteFile(gone, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, d := range entries {
		if d.Name() == "gone" {
			seen = true
			if _, err := entryInfo("t", d); err == nil {
				t.Error("info of an entry that vanished")
			}
		}
	}
	if !seen {
		t.Fatal("entry not listed")
	}

	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if os.Geteuid() != 0 {
		if err := removeAll("t", filepath.Join(locked, "f")); err == nil {
			t.Error("removeAll in a folder that cannot be written")
		}
	}

	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTo("t", f, []byte("y")); err == nil {
		t.Error("write to a file opened for reading")
	}
	if err := closeFile("t", f); err != nil {
		t.Errorf("first close: %v", err)
	}
	if err := closeFile("t", f); err == nil {
		t.Error("second close")
	}
}
