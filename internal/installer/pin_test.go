// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// testHelper is what writeApp puts in the helper executable.
const testHelper = "x:Contents/MacOS/claimward-helper"

func hexSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func sumOf(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func TestBuiltPinIsWhatWasLinked(t *testing.T) {
	oh, oc := pinnedHelper, pinnedConfig
	defer func() { pinnedHelper, pinnedConfig = oh, oc }()
	pinnedHelper, pinnedConfig = "aa", "bb"
	if p := BuiltPin(); p.Helper != "aa" || p.Config != "bb" {
		t.Errorf("%+v", p)
	}
}

func TestCheckHelper(t *testing.T) {
	ok := Pin{Helper: hexSum("h")}
	if err := ok.checkHelper(sumOf("h")); err != nil {
		t.Errorf("the pinned helper: %v", err)
	}
	if err := ok.checkHelper(sumOf("h2")); !errors.Is(err, ErrPinMismatch) {
		t.Errorf("another helper: %v", err)
	}
	if err := (Pin{}).checkHelper(sumOf("h")); !errors.Is(err, ErrNoPin) {
		t.Errorf("no pin: %v", err)
	}
	for _, bad := range []string{"zz", "abcd", hexSum("h") + "00"} {
		err := Pin{Helper: bad}.checkHelper(sumOf("h"))
		if err == nil || errors.Is(err, ErrPinMismatch) || errors.Is(err, ErrNoPin) {
			t.Errorf("a malformed pin %q: %v", bad, err)
		}
	}
}

func TestCheckConfig(t *testing.T) {
	withCfg := Pin{Config: hexSum("c")}
	if err := withCfg.checkConfig(true, sumOf("c")); err != nil {
		t.Errorf("the pinned config: %v", err)
	}
	if err := withCfg.checkConfig(true, sumOf("c2")); !errors.Is(err, ErrPinMismatch) {
		t.Errorf("another config: %v", err)
	}
	if err := withCfg.checkConfig(false, nil); !errors.Is(err, ErrPinMismatch) || !strings.Contains(err.Error(), "missing") {
		t.Errorf("a missing config: %v", err)
	}
	none := Pin{}
	if err := none.checkConfig(false, sumOf("")); err != nil {
		t.Errorf("no config, none pinned: %v", err)
	}
	if err := none.checkConfig(true, sumOf("c")); !errors.Is(err, ErrPinMismatch) {
		t.Errorf("a config nobody pinned: %v", err)
	}
	err := Pin{Config: "zz"}.checkConfig(true, sumOf("c"))
	if err == nil || errors.Is(err, ErrPinMismatch) {
		t.Errorf("a malformed pin: %v", err)
	}
}
