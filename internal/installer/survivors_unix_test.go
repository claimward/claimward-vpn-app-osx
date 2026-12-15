// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errInjected }

type noSysInfo struct{ fs.FileInfo }

func (noSysInfo) Sys() any { return nil }

// Every wrapper returns the real error of the operation it wraps.
func TestWrappersReturnTheRealError(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "none")
	if _, err := openRoot("x", missing); err == nil {
		t.Error("openRoot on a missing folder")
	}
	r, err := openRoot("x", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rootOpen("x", r, "none", os.O_RDONLY); err == nil {
		t.Error("rootOpen of a missing name")
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readDirOpen("x", f); err == nil {
		t.Error("readDirOpen of a regular file")
	}
	f.Close()
	if _, err := statOpen("x", f); err == nil {
		t.Error("statOpen of a closed file")
	}
	r.Close()
	if _, err := rootStat("x", r); err == nil {
		t.Error("rootStat of a closed root")
	}
	var sink strings.Builder
	if n, err := copyBytes("x", &sink, failingReader{}); !errors.Is(err, errInjected) || n != 0 {
		t.Errorf("copyBytes: %d %v", n, err)
	}
	if n, err := copyBytes("x", &sink, strings.NewReader("abc")); err != nil || n != 3 || sink.String() != "abc" {
		t.Errorf("copyBytes: %d %v %q", n, err, sink.String())
	}
}

func TestCopyWriteFaultIsReported(t *testing.T) {
	e, src, dst := setupCopy(t)
	fault = func(op, path string) error {
		if op == "copy.write" {
			return errInjected
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := e.copyTree(src, dst); !errors.Is(err, errInjected) {
		t.Errorf("a write fault: %v", err)
	}
}

// A descriptor that is not a folder, whatever the open flags promised, is
// refused before it is listed.
func TestCopyDirRefusesADescriptorThatIsNotAFolder(t *testing.T) {
	e, src, dst := setupCopy(t)
	plain, err := os.Stat(filepath.Join(src, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	old := fstat
	fstat = func(f *os.File) (fs.FileInfo, error) {
		fi, err := old(f)
		if err == nil && fi.IsDir() {
			return plain, nil
		}
		return fi, err
	}
	defer func() { fstat = old }()
	if err := e.copyTree(src, dst); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("a destination was made")
	}
}

func TestCopyTreeOfAFileSaysSo(t *testing.T) {
	e, src, _ := setupCopy(t)
	err := e.copyTree(filepath.Join(src, "Contents", "Info.plist"), filepath.Join(t.TempDir(), "o"))
	if err == nil || !strings.Contains(err.Error(), "installer:") || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("%v", err)
	}
}

func TestOwnerOf(t *testing.T) {
	fi, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if uid, ok := ownerOf(fi); !ok || int(uid) != os.Getuid() {
		t.Errorf("real file: %d %v, want %d true", uid, ok, os.Getuid())
	}
	if uid, ok := ownerOf(noSysInfo{fi}); ok || uid != 0 {
		t.Errorf("no inode: %d %v", uid, ok)
	}
}

func TestCheckTrustedReportsAnEntryThatCannotBeRead(t *testing.T) {
	swapStatfs(t, 0, nil)
	src := writeApp(t, t.TempDir())
	fault = func(op, path string) error {
		if op == "trust.info" {
			return errInjected
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := checkTrusted(src); !errors.Is(err, errInjected) {
		t.Errorf("%v", err)
	}
}

func TestStageFailureStopsNothing(t *testing.T) {
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	fault = func(op, path string) error {
		if op == "stage.mkdir" {
			return errInjected
		}
		return nil
	}
	err := e.Install(src, nil)
	fault = nil
	if !errors.Is(err, errInjected) || len(rec.runs) != 0 {
		t.Errorf("%v %q", err, rec.runs)
	}
}

func exdev(t *testing.T) {
	t.Helper()
	old := osRename
	osRename = func(from, to string) error {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
	}
	t.Cleanup(func() { osRename = old })
}

func TestPublishFallbackReportsItsFailures(t *testing.T) {
	for _, tc := range []struct {
		op   string
		hold func(path string) bool
	}{
		{"publish.remove.side", func(string) bool { return true }},
		{"copy.mkdir", func(p string) bool { return strings.Contains(p, ".installing") }},
	} {
		var rec recorder
		e, _ := rec.env(t)
		staged := writeApp(t, t.TempDir())
		app := filepath.Join(t.TempDir(), "Applications", AppName)
		exdev(t)
		fault = func(op, path string) error {
			if op == tc.op && tc.hold(path) {
				return errInjected
			}
			return nil
		}
		err := e.publishApp(staged, app)
		fault = nil
		if !errors.Is(err, errInjected) {
			t.Errorf("%s: %v", tc.op, err)
		}
		if _, err := os.Lstat(app); err == nil {
			t.Errorf("%s: an app was published", tc.op)
		}
		if _, err := os.Lstat(filepath.Join(filepath.Dir(app), "."+AppName+".installing")); err == nil && tc.op == "copy.mkdir" {
			t.Errorf("%s: the side copy was left", tc.op)
		}
	}
}
