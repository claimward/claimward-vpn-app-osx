// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// Tests own the directories they make, so they stand in for root.
func init() { dirOwner = uint32(os.Getuid()) }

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
