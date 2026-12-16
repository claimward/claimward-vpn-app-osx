// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// ownedBy makes every directory the installer examines look as if uid owned it,
// for the one test: a test cannot make a directory that root owns, and the
// installer's own value (rootUID) stays what production uses.
func ownedBy(t *testing.T, uid uint32) {
	t.Helper()
	old := ownerOf
	ownerOf = func(fs.FileInfo) (uint32, bool) { return uid, true }
	t.Cleanup(func() { ownerOf = old })
}

// makeSocket makes a real unix socket file at p. A socket path is limited to
// about 104 bytes, longer than a test directory, so it is bound by a relative
// name from inside its directory.
func makeSocket(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(wd); err != nil {
			t.Fatal(err)
		}
	}()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Base(p), Net: "unix"})
	if err != nil {
		t.Skipf("cannot bind a unix socket here: %v", err)
	}
	l.SetUnlinkOnClose(false)
	l.Close()
	if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("%s is not a socket: %v", p, err)
	}
}

// Off macOS there is no managed directory: SocketDir is "", and an uninstall
// must neither look at nor remove the root it would otherwise have named.
func TestNoManagedSocketDir(t *testing.T) {
	old := managedSocketDir
	managedSocketDir = func() string { return "" }
	t.Cleanup(func() { managedSocketDir = old })
	rec := &recorder{}
	e, _ := rec.env(t)
	if got := e.Paths.SocketDir(); got != "" {
		t.Fatalf("SocketDir() = %q, want empty", got)
	}
	keep := filepath.Join(e.Paths.Root, "keep")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fault = func(op, path string) error {
		if op == "uninstall.lstat" && (path == e.Paths.Root || path == "") {
			return fs.ErrPermission
		}
		return nil
	}
	defer func() { fault = nil }()
	if err := e.Uninstall(); err != nil {
		t.Fatalf("an uninstall without a managed directory looked at the root: %v", err)
	}
	if _, err := os.Lstat(keep); err != nil {
		t.Errorf("the root's content was touched: %v", err)
	}
}

// ownerOf reads the uid from the system's stat, and says so when it cannot.
func TestOwnerOf(t *testing.T) {
	fi, err := os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if uid, ok := ownerOf(fi); !ok || uid != uint32(os.Getuid()) {
		t.Errorf("ownerOf = %d, %v; want %d, true", uid, ok, os.Getuid())
	}
	if _, ok := ownerOf(noSys{fi}); ok {
		t.Error("a FileInfo without a system stat was read as owned")
	}
}

// A directory whose owner cannot be read is left in place: the guard fails
// closed. The owner reported alongside is root's, so only the `ok` can refuse.
func TestSocketDirUnreadableOwnerIsKept(t *testing.T) {
	if socketDir == "" {
		t.Skip("no managed socket directory off macOS")
	}
	old := ownerOf
	ownerOf = func(fs.FileInfo) (uint32, bool) { return rootUID, false }
	t.Cleanup(func() { ownerOf = old })
	rec := &recorder{}
	e, _ := rec.env(t)
	if err := os.MkdirAll(e.Paths.SocketDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(e.Paths.SocketDir()); err != nil {
		t.Errorf("a directory with an unreadable owner was removed: %v", err)
	}
}

type noSys struct{ fs.FileInfo }

func (noSys) Sys() any { return nil }
