// SPDX-License-Identifier: BSD-3-Clause

//go:build e2e

package main

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
	"github.com/claimward/claimward-vpn-client/pkg/helperclient"
)

// TestE2EGUIBackend drives what the window drives, with no window: the real
// placeApp (unprivileged copy and pin check) and startPrivileged (the real
// AuthorizationExecuteWithPrivileges re-execution of the installer binary), in
// the Controller the window uses. It is meant for the throwaway VM of
// e2e/installer_e2e_test.go, which builds it with the installer's pin and runs
// it there; it does nothing anywhere else.
//
//	E2E_INSTALLER_EXE  the installer executable to act as (inside its .app)
//	E2E_DEST           the destination folder (a folder of the person's)
//	E2E_MODE           install | uninstall | place
func TestE2EGUIBackend(t *testing.T) {
	exe, dest, mode := os.Getenv("E2E_INSTALLER_EXE"), os.Getenv("E2E_DEST"), os.Getenv("E2E_MODE")
	if exe == "" || dest == "" || mode == "" {
		t.Skip("not run by the installer end-to-end test (E2E_INSTALLER_EXE, E2E_DEST, E2E_MODE unset)")
	}
	osExecutable = func() (string, error) { return exe, nil }
	ctl := &installer.Controller{
		Start:     startPrivileged,
		PlaceApp:  placeApp(exe),
		RemoveApp: installer.RemoveApp,
		Available: func() bool { return helperclient.New("").Available() },
		Wait:      10 * time.Second,
		Every:     500 * time.Millisecond,
		Sleep:     time.Sleep,
		Step:      func(s string) { fmt.Println("E2E_STEP", s) },
	}
	var err error
	switch mode {
	case "install":
		err = ctl.Install(dest)
	case "uninstall":
		err = ctl.Uninstall(dest)
	case "place":
		err = placeApp(exe)(dest)
	default:
		t.Fatalf("unknown E2E_MODE %q", mode)
	}
	fmt.Printf("E2E_RESULT mode=%s err=%v\n", mode, err)
	fmt.Printf("E2E_FLAGS pinmismatch=%v notlistening=%v nopin=%v\n",
		errors.Is(err, installer.ErrPinMismatch), errors.Is(err, installer.ErrNotListening), errors.Is(err, installer.ErrNoPin))
	if err != nil {
		t.Fatal(err)
	}
}
