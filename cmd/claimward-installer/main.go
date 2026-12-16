// SPDX-License-Identifier: BSD-3-Clause
//
// claimward-installer installs Claimward.app and the root helper from a
// window. Run normally it shows the window; asked for the system's
// authorization it re-runs itself as root with one hidden argument (see
// internal/installer for what that mode accepts and refuses).

// Command claimward-installer is the graphical installer.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
	"github.com/claimward/claimward-vpn-app-osx/internal/ui"
	"github.com/claimward/claimward-vpn-client/pkg/helperclient"
	"github.com/go-macos/authorization"
	"github.com/go-widgets/application"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

var osExit = os.Exit

// guiFunc opens the window; tests replace it so no window is ever opened.
var guiFunc = gui

func main() { osExit(run(os.Args[1:], os.Geteuid(), os.Stdout, os.Stderr)) }

func run(args []string, euid int, stdout, stderr io.Writer) int {
	if len(args) > 0 && strings.HasPrefix(args[0], "--privileged") {
		exe, err := executable()
		if err != nil {
			fmt.Fprintln(stdout, installer.ErrorPrefix+err.Error())
			return 1
		}
		env := &installer.Env{
			// The digests of the helper this installer was built with.
			Pin:   installer.BuiltPin(),
			Chown: os.Lchown,
			Run: func(prog string, a ...string) ([]byte, error) {
				return exec.Command(prog, a...).CombinedOutput()
			},
			Out: stdout,
		}
		return installer.RunPrivileged(args, exe, euid, env)
	}
	if len(args) > 0 {
		fmt.Fprintf(stderr, "usage: claimward-installer\n")
		return 2
	}
	if err := guiFunc(); err != nil {
		fmt.Fprintln(stderr, "claimward-installer:", err)
		return 1
	}
	return 0
}

// executable is this program's own path with links resolved: the privileged
// mode derives where Claimward.app is from it, never from an argument.
func executable() (string, error) {
	exe, err := osExecutable()
	if err != nil {
		return "", err
	}
	return evalSymlinks(exe)
}

// Seams: tests replace them, so neither the system dialog nor a window is
// ever opened by a test.
var (
	osExecutable = os.Executable
	authNew      = authorization.New
	evalSymlinks = filepath.EvalSymlinks
	newAuth      = func() (authRef, error) {
		r, err := authNew()
		if err != nil {
			return nil, err
		}
		return r, nil
	}
	runApp = func(spec application.Spec, cfg application.Config, h application.Handler) error {
		return application.Run(spec, cfg, h, nil)
	}
)

// authRef is the part of *authorization.Ref the installer uses.
type authRef interface {
	AcquireAdmin() error
	Free()
	Run(tool string, args ...string) (authorization.Pipe, error)
}

// pipe frees the authorization when the privileged tool's pipe is closed.
type pipe struct {
	io.ReadWriteCloser
	ref authRef
}

func (p pipe) Close() error {
	err := p.ReadWriteCloser.Close()
	p.ref.Free()
	return err
}

func startPrivileged(action string) (io.ReadCloser, error) {
	exe, err := executable()
	if err != nil {
		return nil, err
	}
	ref, err := newAuth()
	if err != nil {
		return nil, err
	}
	if err := ref.AcquireAdmin(); err != nil {
		ref.Free()
		return nil, err
	}
	p, err := ref.Run(exe, action)
	if err != nil {
		ref.Free()
		return nil, err
	}
	return pipe{p, ref}, nil
}

func gui() error {
	queue := &ui.Queue{}
	var w *window
	exe, err := executable()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	ctl := &installer.Controller{
		Start: startPrivileged,
		// A folder of the person's is filled by this unprivileged process, from
		// the Claimward.app beside the installer; the privileged part never
		// receives a path.
		PlaceApp:  placeApp(exe),
		RemoveApp: installer.RemoveApp,
		Available: func() bool { return helperclient.New("").Available() },
		Wait:      15 * time.Second,
		Every:     500 * time.Millisecond,
		Sleep:     time.Sleep,
		Step:      func(s string) { w.Step(s) },
	}
	w = newWindow(ctl, func() { osExit(0) }, queue, Options{Home: home})
	spec := application.Spec{Name: "Claimward Installer", Identifier: "com.claimward.installer", Version: version}
	cfg := application.Config{Title: "Claimward Installer", Width: winWidth, Height: winHeight}
	return runApp(spec, cfg, w)
}

// placeApp copies the Claimward.app beside the installer (exe) into dir.
func placeApp(exe string) func(dir string) error {
	return func(dir string) error {
		src, err := installer.SourceApp(exe)
		if err != nil {
			return err
		}
		// The pin is checked before anything is placed; root checks it again.
		if err := installer.PrecheckSource(src, installer.BuiltPin()); err != nil {
			return err
		}
		_, err = installer.InstallApp(src, dir)
		return err
	}
}
