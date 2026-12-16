// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPrecheckSource(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Claimward.app")
	macos := filepath.Join(app, "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(macos, helperName), []byte("the helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("the helper"))
	good := Pin{Helper: hex.EncodeToString(sum[:])}
	if err := PrecheckSource(app, good); err != nil {
		t.Fatalf("the pinned helper was refused: %v", err)
	}
	other := sha256.Sum256([]byte("another"))
	if err := PrecheckSource(app, Pin{Helper: hex.EncodeToString(other[:])}); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("a different helper: %v, want ErrPinMismatch", err)
	}
	if err := PrecheckSource(app, Pin{}); !errors.Is(err, ErrNoPin) {
		t.Fatalf("no pin: %v, want ErrNoPin", err)
	}
	if err := PrecheckSource(filepath.Join(app, "missing"), good); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no helper: %v, want a not-exist error", err)
	}
}
