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

func swapStatfs(t *testing.T, flags uint32, err error) {
	t.Helper()
	old := statfs
	statfs = func(path string, st *syscall.Statfs_t) error {
		st.Flags = flags
		return err
	}
	t.Cleanup(func() { statfs = old })
}

func swapOwner(t *testing.T, f func(path string, fi fs.FileInfo) uint32) {
	t.Helper()
	old := ownerOf
	// The seam gets only the info; the name is the key of a test's own map.
	ownerOf = func(fi fs.FileInfo) (uint32, bool) { return f(fi.Name(), fi), true }
	t.Cleanup(func() { ownerOf = old })
}

func TestCheckTrusted(t *testing.T) {
	src := writeApp(t, t.TempDir())
	// A tree that only root owns, and nobody else may write.
	if err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o755)
		}
		return os.Chmod(p, 0o644)
	}); err != nil {
		t.Fatal(err)
	}
	root := func(string, fs.FileInfo) uint32 { return 0 }

	// A read-only volume is trusted whoever owns what is on it.
	swapStatfs(t, mntRdonly, nil)
	swapOwner(t, func(string, fs.FileInfo) uint32 { return 501 })
	if err := checkTrusted(src); err != nil {
		t.Errorf("a read-only volume: %v", err)
	}

	// Writable volume: everything root-owned and not group/other-writable.
	swapStatfs(t, 0, nil)
	swapOwner(t, root)
	if err := checkTrusted(src); err != nil {
		t.Errorf("a root-owned tree: %v", err)
	}

	// The app owned by the user.
	swapOwner(t, func(string, fs.FileInfo) uint32 { return 501 })
	if err := checkTrusted(src); !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("a user-owned tree: %v", err)
	}
	// One user-owned file deep in a root-owned tree.
	swapOwner(t, func(name string, fi fs.FileInfo) uint32 {
		if name == helperName {
			return 501
		}
		return 0
	})
	if err := checkTrusted(src); !errors.Is(err, ErrUntrustedSource) || !strings.Contains(err.Error(), helperName) {
		t.Errorf("a user-owned helper: %v", err)
	}
	// An owner that cannot be read is not root.
	old := ownerOf
	ownerOf = func(fs.FileInfo) (uint32, bool) { return 0, false }
	if err := checkTrusted(src); !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("an unreadable owner: %v", err)
	}
	ownerOf = old

	// Group- and other-writable entries, one bit at a time, are refused; the
	// owner's own write bit and the read and execute bits are not.
	swapOwner(t, root)
	helper := filepath.Join(src, "Contents", "MacOS", helperName)
	for _, c := range []struct {
		mode fs.FileMode
		ok   bool
	}{
		{0o755, true}, {0o700, true}, {0o555, true}, {0o775, false}, {0o757, false}, {0o720, false}, {0o702, false},
	} {
		if err := os.Chmod(helper, c.mode); err != nil {
			t.Fatal(err)
		}
		if err := checkTrusted(src); (err == nil) != c.ok {
			t.Errorf("mode %v: %v, want ok=%v", c.mode, err, c.ok)
		}
	}
	// A writable directory is as bad as a writable file.
	if err := os.Chmod(helper, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(src, "Contents", "Resources")
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkTrusted(src); !errors.Is(err, ErrUntrustedSource) {
		t.Errorf("a writable folder: %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// A volume that cannot be examined, and a source that is not there.
	swapStatfs(t, 0, errInjected)
	if err := checkTrusted(src); !errors.Is(err, errInjected) {
		t.Errorf("statfs failure: %v", err)
	}
	swapStatfs(t, 0, nil)
	if err := checkTrusted(filepath.Join(src, "missing")); err == nil {
		t.Error("a missing source was trusted")
	}
}

func TestInstallRefusesAnUntrustedSource(t *testing.T) {
	for _, mode := range []string{"Install", "InstallHelper"} {
		var rec recorder
		e, _ := rec.env(t)
		trustSource = checkTrusted // the real check, not the accepting stub
		swapStatfs(t, 0, nil)
		swapOwner(t, func(string, fs.FileInfo) uint32 { return 501 })
		src := writeApp(t, t.TempDir())
		var err error
		if mode == "Install" {
			err = e.Install(src, nil)
		} else {
			err = e.InstallHelper(src, nil)
		}
		if !errors.Is(err, ErrUntrustedSource) {
			t.Errorf("%s: %v", mode, err)
		}
		if len(rec.runs) != 0 || len(rec.chowns) != 0 {
			t.Errorf("%s: a refused source still ran %q %q", mode, rec.runs, rec.chowns)
		}
		if _, err := os.Lstat(e.Paths.Staging()); err == nil {
			t.Errorf("%s: a refused source was staged", mode)
		}
		if _, err := os.Lstat(e.Paths.Helper()); err == nil {
			t.Errorf("%s: a refused source was installed", mode)
		}

		// The same tree, on a read-only volume, is installed.
		swapStatfs(t, mntRdonly, nil)
		if mode == "Install" {
			err = e.Install(src, nil)
		} else {
			err = e.InstallHelper(src, nil)
		}
		if err != nil {
			t.Errorf("%s on a read-only volume: %v", mode, err)
		}
		if _, err := os.Lstat(e.Paths.Helper()); err != nil {
			t.Errorf("%s: helper missing: %v", mode, err)
		}
	}
}

func TestSourceAppRefusesTranslocation(t *testing.T) {
	_, err := SourceApp("/private/var/folders/xx/T/AppTranslocation/ABC-123/d/Install Claimward.app/Contents/MacOS/claimward-installer")
	if !errors.Is(err, ErrTranslocated) {
		t.Errorf("translocated: %v", err)
	}
	if got, err := SourceApp("/Volumes/AppTranslocationX/Install.app/Contents/MacOS/x"); err != nil || got != "/Volumes/AppTranslocationX/Claimward.app" {
		t.Errorf("a name that only resembles it: %q %v", got, err)
	}
}

func setupCopy(t *testing.T) (e *Env, src, dst string) {
	t.Helper()
	var rec recorder
	e, _ = rec.env(t)
	return e, writeApp(t, t.TempDir()), filepath.Join(t.TempDir(), "out")
}

func TestCopyTreeCopiesAndModes(t *testing.T) {
	e, src, dst := setupCopy(t)
	if err := e.copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]fs.FileMode{
		"Contents":                           0o755,
		"Contents/Info.plist":                0o644,
		"Contents/MacOS/" + appExecName:      0o755,
		"Contents/MacOS/" + helperName:       0o755,
		"Contents/Resources/AppIcon.icns":    0o644,
		"Contents/_CodeSignature/CodeResour": 0o644,
	} {
		fi, err := os.Lstat(filepath.Join(dst, rel))
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", rel, fi, err, want)
		}
	}
	b, err := os.ReadFile(filepath.Join(dst, "Contents", "Info.plist"))
	if err != nil || string(b) != "x:Contents/Info.plist" {
		t.Errorf("content %q %v", b, err)
	}
	// A destination that exists is not written into.
	if err := e.copyTree(src, dst); err == nil {
		t.Error("an existing destination was written into")
	}
	// A file is not a source.
	if err := e.copyTree(filepath.Join(src, "Contents", "Info.plist"), filepath.Join(t.TempDir(), "o")); err == nil {
		t.Error("a file was copied as a tree")
	}
}

// A file swapped for a link after the folder was listed is not followed.
func TestCopyTreeDoesNotFollowASwappedFile(t *testing.T) {
	e, src, dst := setupCopy(t)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("TOPSECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapped := false
	fault = func(op, path string) error {
		if op == "copy.dir.read" && strings.HasSuffix(path, filepath.Join("Contents", "MacOS")) && !swapped {
			swapped = true
			target := filepath.Join(path, helperName)
			if err := os.Remove(target); err != nil {
				return err
			}
			return os.Symlink(secret, target)
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := e.copyTree(src, dst); err == nil {
		t.Error("a swapped link was followed")
	}
	if !swapped {
		t.Fatal("the swap never ran")
	}
	assertNoSecret(t, dst)
}

// A folder swapped for a link to somewhere else is not entered.
func TestCopyTreeDoesNotFollowASwappedFolder(t *testing.T) {
	e, src, dst := setupCopy(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "Info.plist"), []byte("TOPSECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapped := false
	fault = func(op, path string) error {
		// The first folder listed is the source itself.
		if op == "copy.dir.read" && !swapped {
			swapped = true
			contents := filepath.Join(src, "Contents")
			if err := os.RemoveAll(contents); err != nil {
				return err
			}
			return os.Symlink(outside, contents)
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := e.copyTree(src, dst); err == nil {
		t.Error("a swapped folder link was followed")
	}
	if !swapped {
		t.Fatal("the swap never ran")
	}
	assertNoSecret(t, dst)
}

// The source folder itself swapped between the lstat and the open.
func TestCopyTreeRefusesARootThatChanged(t *testing.T) {
	e, src, dst := setupCopy(t)
	other := writeApp(t, t.TempDir())
	fault = func(op, path string) error {
		if op == "copy.lstat" {
			// The path now names another directory than the one that was examined.
			if err := os.Rename(src, src+".old"); err != nil {
				return err
			}
			return os.Rename(other, src)
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := e.copyTree(src, dst); err == nil || !strings.Contains(err.Error(), "changed while it was opened") {
		t.Errorf("a swapped root: %v", err)
	}
}

func TestCopyTreeRefusesAFifo(t *testing.T) {
	e, src, dst := setupCopy(t)
	if err := syscall.Mkfifo(filepath.Join(src, "Contents", "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.copyTree(src, dst); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a FIFO: %v", err)
	}
	// A FIFO swapped in for a regular file after the listing: opened without
	// blocking, and refused through its descriptor.
	e, src, dst = setupCopy(t)
	fault = func(op, path string) error {
		if op == "copy.dir.read" && strings.HasSuffix(path, filepath.Join("Contents", "MacOS")) {
			target := filepath.Join(path, helperName)
			if err := os.Remove(target); err != nil {
				return err
			}
			return syscall.Mkfifo(target, 0o644)
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := e.copyTree(src, dst); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a swapped FIFO: %v", err)
	}
}

// A file that grows or shrinks while it is copied is an error, and a file that
// grows does not fill the disk.
func TestCopyTreeRefusesAFileThatChangesSize(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(path string) error
	}{
		{"grows", func(p string) error {
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = f.Write([]byte(strings.Repeat("y", 4096)))
			return err
		}},
		{"shrinks", func(p string) error { return os.Truncate(p, 1) }},
	} {
		e, src, dst := setupCopy(t)
		changed := false
		fault = func(op, path string) error {
			if op == "copy.fstat" && filepath.Base(path) == "Info.plist" && !changed {
				changed = true
				return c.change(path)
			}
			return nil
		}
		err := e.copyTree(src, dst)
		fault = nil
		if !changed {
			t.Fatalf("%s: the change never ran", c.name)
		}
		if err == nil || !strings.Contains(err.Error(), "changed while it was copied") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestCopyBudgetIsEnforcedWhileCopying(t *testing.T) {
	e, src, _ := setupCopy(t)
	open := func(b *budget) error {
		root, err := os.OpenRoot(src)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		return e.copyDir(root, ".", filepath.Join(t.TempDir(), "o"), b)
	}
	// writeApp has 5 files, 4 folders (root, Contents, MacOS, Resources,
	// _CodeSignature: 5), and a few dozen bytes.
	if err := open(&budget{files: 5, dirs: 5, bytes: 1 << 20}); err != nil {
		t.Errorf("a budget that is just enough: %v", err)
	}
	if err := open(&budget{files: 4, dirs: 5, bytes: 1 << 20}); err == nil || !strings.Contains(err.Error(), "too many files") {
		t.Errorf("one file too many: %v", err)
	}
	if err := open(&budget{files: 5, dirs: 4, bytes: 1 << 20}); err == nil || !strings.Contains(err.Error(), "too many folders") {
		t.Errorf("one folder too many: %v", err)
	}
	// "x:Contents/Info.plist" and the others: the largest is below 40 bytes, the
	// sum above 100.
	if err := open(&budget{files: 5, dirs: 5, bytes: 39}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("too many bytes: %v", err)
	}
	if err := open(&budget{files: 5, dirs: 5, bytes: 1000}); err != nil {
		t.Errorf("enough bytes: %v", err)
	}
	if b := newBudget(); b.files != maxFiles || b.dirs != maxFiles || b.bytes != maxTreeBytes {
		t.Errorf("newBudget = %+v", *b)
	}
}

func assertNoSecret(t *testing.T, dst string) {
	t.Helper()
	_ = filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "TOPSECRET") {
				t.Errorf("the secret reached %s", p)
			}
		}
		return nil
	})
}

func TestStageIsPrivateAndCleaned(t *testing.T) {
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	staged, err := e.stageApp(src)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(e.Paths.Staging())
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("staging dir: %v %v", fi, err)
	}
	if staged != filepath.Join(e.Paths.Staging(), AppName) {
		t.Errorf("staged = %s", staged)
	}
	if _, err := os.Stat(filepath.Join(staged, "Contents", "Info.plist")); err != nil {
		t.Error(err)
	}
	found := false
	for _, c := range rec.chowns {
		found = found || c == e.Paths.Staging()
	}
	if !found {
		t.Errorf("the staging dir was not given to root: %q", rec.chowns)
	}
	// A leftover of an earlier run is replaced, not merged.
	if err := os.WriteFile(filepath.Join(e.Paths.Staging(), "old"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.stageApp(src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(e.Paths.Staging(), "old")); err == nil {
		t.Error("an earlier staging was kept")
	}
	e.unstage()
	if _, err := os.Lstat(e.Paths.Staging()); err == nil {
		t.Error("unstage left the folder")
	}
	// A failed copy leaves nothing staged.
	fault = func(op, path string) error {
		if op == "copy.open.src" {
			return errInjected
		}
		return nil
	}
	_, err = e.stageApp(src)
	fault = nil
	if !errors.Is(err, errInjected) {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(e.Paths.Staging()); err == nil {
		t.Error("a failed copy was left staged")
	}
}

func TestInstallStagesThenPublishes(t *testing.T) {
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	if err := e.Install(src, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.Paths.App(), "Contents", "Info.plist")); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(e.Paths.Staging()); err == nil {
		t.Error("the staging folder survived the install")
	}
}

// A rename that cannot cross volumes falls back to a copy beside the target.
func TestPublishFallsBackOnEXDEV(t *testing.T) {
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	old := osRename
	osRename = func(from, to string) error {
		if strings.Contains(from, ".staging") {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
		}
		return old(from, to)
	}
	defer func() { osRename = old }()
	if err := e.Install(src, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.Paths.App(), "Contents", "MacOS", helperName)); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(e.Paths.App()), "."+AppName+".installing")); err == nil {
		t.Error("the side copy was left")
	}
	// Any other rename error is the error.
	osRename = func(from, to string) error { return errInjected }
	e2, _ := (&recorder{}).env(t)
	if err := e2.publishApp(src, e2.Paths.App()); !errors.Is(err, errInjected) {
		t.Errorf("a plain rename error: %v", err)
	}
}

// A failure after the daemon was stopped starts the previous one again, and the
// error that caused it is the one returned.
func TestFailedUpgradeRestartsTheHelper(t *testing.T) {
	for _, op := range []string{"publish.rename", "replace.rename"} {
		var rec recorder
		e, _ := rec.env(t)
		src := writeApp(t, t.TempDir())
		fault = func(o, path string) error {
			if o == op {
				return errInjected
			}
			return nil
		}
		err := e.Install(src, nil)
		fault = nil
		if !errors.Is(err, errInjected) {
			t.Errorf("%s: %v", op, err)
		}
		boot, again := -1, -1
		for i, r := range rec.runs {
			switch {
			case strings.Contains(r, "bootout"):
				boot = i
			case strings.Contains(r, "bootstrap") && boot >= 0:
				again = i
			}
		}
		if boot < 0 || again < boot {
			t.Errorf("%s: the helper was not started again: %q", op, rec.runs)
		}
		if _, err := os.Lstat(e.Paths.Staging()); err == nil {
			t.Errorf("%s: the staging folder survived", op)
		}
	}
	// The helper-only install does the same.
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	fault = func(o, path string) error {
		if o == "replace.rename" {
			return errInjected
		}
		return nil
	}
	err := e.InstallHelper(src, nil)
	fault = nil
	if !errors.Is(err, errInjected) || len(rec.runs) < 2 || !strings.Contains(rec.runs[len(rec.runs)-2], "bootstrap") && !strings.Contains(rec.runs[len(rec.runs)-1], "enable") {
		t.Errorf("InstallHelper: %v %q", err, rec.runs)
	}
	// A refused source stops nothing.
	var rec2 recorder
	e2, _ := rec2.env(t)
	if err := e2.Install(filepath.Join(t.TempDir(), "none"), nil); err == nil || len(rec2.runs) != 0 {
		t.Errorf("a refused source: %v %q", err, rec2.runs)
	}
}

// The app in /Applications is left alone when only the helper is uninstalled.
func TestUninstallHelperKeepsTheApp(t *testing.T) {
	var rec recorder
	e, _ := rec.env(t)
	for _, p := range []string{e.Paths.Plist(), e.Paths.Helper(), e.Paths.Socket(), filepath.Join(e.Paths.App(), "Contents", "x")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.UninstallHelper(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{e.Paths.Plist(), e.Paths.Helper(), e.Paths.Socket()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was kept", p)
		}
	}
	if _, err := os.Stat(e.Paths.App()); err != nil {
		t.Errorf("the app in /Applications was removed: %v", err)
	}
	if err := e.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(e.Paths.App()); err == nil {
		t.Error("Uninstall kept the app")
	}
	if code := RunPrivileged([]string{ActionUninstallHelper}, "/x/X.app/Contents/MacOS/x", 501, e); code != 1 {
		t.Errorf("as a user: %d", code)
	}
	if code := RunPrivileged([]string{ActionUninstallHelper}, "/x/X.app/Contents/MacOS/x", 0, e); code != 0 {
		t.Errorf("as root: %d", code)
	}
}
