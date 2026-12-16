// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"path/filepath"
	"syscall"
)

// statfs is replaced by a test: the volume of "/" cannot be made unreadable.
var statfs = syscall.Statfs

// FreeSpace is the bytes available to a non-root writer on the volume that
// holds dir, as the Installer shows for a destination. A folder that does not
// exist yet is measured by its nearest existing parent.
func FreeSpace(dir string) (uint64, error) {
	for {
		var st syscall.Statfs_t
		err := statfs(dir, &st)
		if err == nil {
			return uint64(st.Bavail) * uint64(st.Bsize), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return 0, err
		}
		dir = parent
	}
}
