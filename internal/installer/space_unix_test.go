// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"errors"
	"syscall"
	"testing"
)

func TestFreeSpaceStopsAtTheRoot(t *testing.T) {
	old := statfs
	t.Cleanup(func() { statfs = old })
	// An unreadable volume must end in an error. After 100 calls the fake
	// answers, so a walk that never stops gives a wrong answer, not a hang.
	calls := 0
	statfs = func(path string, st *syscall.Statfs_t) error {
		calls++
		if calls > 100 {
			return nil
		}
		return errors.New("no volume")
	}
	if n, err := FreeSpace("/a/b"); err == nil || calls != 3 {
		t.Errorf("unreadable: %d bytes, %v after %d calls", n, err, calls)
	}
	statfs = func(path string, st *syscall.Statfs_t) error {
		st.Bavail, st.Bsize = 5, 7
		return nil
	}
	if n, err := FreeSpace("/a"); err != nil || n != 35 {
		t.Errorf("readable: %d, %v", n, err)
	}
}
