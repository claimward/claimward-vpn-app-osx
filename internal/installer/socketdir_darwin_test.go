// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"testing"

	"github.com/claimward/claimward-vpn-client/pkg/hproto"
)

// The installer removes the directory the helper creates; the two must name
// the same one.
func TestSocketDirIsTheClients(t *testing.T) {
	if socketDir != hproto.ManagedSocketDir {
		t.Errorf("socketDir = %q, the client's ManagedSocketDir = %q", socketDir, hproto.ManagedSocketDir)
	}
}
