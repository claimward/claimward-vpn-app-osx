// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
	"github.com/go-macos/authorization"
	"github.com/go-widgets/application"
)

type fakePipe struct {
	closed   bool
	closeErr error
}

func (p *fakePipe) Read([]byte) (int, error)    { return 0, io.EOF }
func (p *fakePipe) Write(b []byte) (int, error) { return len(b), nil }
func (p *fakePipe) Close() error                { p.closed = true; return p.closeErr }

// fakeAuth records what was asked of the authorization and fails on demand.
type fakeAuth struct {
	acquireErr, runErr error
	freed              int
	ran                []string
	pipe               *fakePipe
}

func (a *fakeAuth) AcquireAdmin() error { return a.acquireErr }
func (a *fakeAuth) Free()               { a.freed++ }
func (a *fakeAuth) Run(tool string, args ...string) (authorization.Pipe, error) {
	a.ran = append(a.ran, tool+" "+strings.Join(args, " "))
	if a.runErr != nil {
		return nil, a.runErr
	}
	return a.pipe, nil
}

func seams(t *testing.T) {
	t.Helper()
	oe, es, na, ra := osExecutable, evalSymlinks, newAuth, runApp
	t.Cleanup(func() { osExecutable, evalSymlinks, newAuth, runApp = oe, es, na, ra })
}

func TestExecutableResolvesLinksAndReportsErrors(t *testing.T) {
	seams(t)
	osExecutable = func() (string, error) { return "/a/b", nil }
	evalSymlinks = func(p string) (string, error) { return "resolved:" + p, nil }
	if got, err := executable(); err != nil || got != "resolved:/a/b" {
		t.Fatalf("executable = %q, %v", got, err)
	}
	osExecutable = func() (string, error) { return "", errors.New("no exe") }
	if got, err := executable(); err == nil || got != "" {
		t.Fatalf("a failing os.Executable gave %q, %v", got, err)
	}
	osExecutable = func() (string, error) { return "/a/b", nil }
	evalSymlinks = func(string) (string, error) { return "", errors.New("no link") }
	if _, err := executable(); err == nil {
		t.Fatal("a failing EvalSymlinks was not reported")
	}
}

func TestRunPrivilegedReportsAnUnknownExecutable(t *testing.T) {
	seams(t)
	osExecutable = func() (string, error) { return "", errors.New("no exe") }
	var out, errb bytes.Buffer
	if got := run([]string{"--privileged-install"}, 0, &out, &errb); got != 1 || !strings.HasPrefix(out.String(), installer.ErrorPrefix+"no exe") {
		t.Fatalf("exit %d, stdout %q", got, out.String())
	}
}

func TestStartPrivileged(t *testing.T) {
	seams(t)
	osExecutable = func() (string, error) { return "/x/Installer.app/Contents/MacOS/i", nil }
	evalSymlinks = func(p string) (string, error) { return p, nil }

	// No executable: nothing is asked of the system.
	called := false
	newAuth = func() (authRef, error) { called = true; return &fakeAuth{}, nil }
	osExecutable = func() (string, error) { return "", errors.New("no exe") }
	if _, err := startPrivileged("--privileged-install"); err == nil || called {
		t.Fatalf("unknown executable: %v, asked the system %v", err, called)
	}
	osExecutable = func() (string, error) { return "/x/Installer.app/Contents/MacOS/i", nil }

	// No authorization reference.
	// A usable reference is returned beside the error so that a missing guard
	// shows as a wrong answer, not a nil dereference.
	newAuth = func() (authRef, error) { return &fakeAuth{pipe: &fakePipe{}}, errors.New("no auth") }
	if _, err := startPrivileged("a"); err == nil || err.Error() != "no auth" {
		t.Fatalf("New failure: %v", err)
	}

	// The dialog is refused: the reference is freed, nothing is run.
	a := &fakeAuth{acquireErr: errors.New("cancelled")}
	newAuth = func() (authRef, error) { return a, nil }
	if _, err := startPrivileged("a"); err == nil || err.Error() != "cancelled" || a.freed != 1 || len(a.ran) != 0 {
		t.Fatalf("refused dialog: %v, freed %d, ran %v", err, a.freed, a.ran)
	}

	// The tool fails to start: the reference is freed.
	a = &fakeAuth{runErr: errors.New("exec failed")}
	if _, err := startPrivileged("a"); err == nil || err.Error() != "exec failed" || a.freed != 1 {
		t.Fatalf("run failure: %v, freed %d", err, a.freed)
	}

	// Success: the tool is this executable with the one action, and closing the
	// pipe frees the reference.
	a = &fakeAuth{pipe: &fakePipe{}}
	p, err := startPrivileged("--privileged-install")
	if err != nil || a.freed != 0 || len(a.ran) != 1 || a.ran[0] != "/x/Installer.app/Contents/MacOS/i --privileged-install" {
		t.Fatalf("start: %v, freed %d, ran %v", err, a.freed, a.ran)
	}
	if err := p.Close(); err != nil || !a.pipe.closed || a.freed != 1 {
		t.Fatalf("close: %v, closed %v, freed %d", err, a.pipe.closed, a.freed)
	}

	// The pipe's own close error is the one returned, and the reference is
	// still freed.
	boom := errors.New("close failed")
	a = &fakeAuth{pipe: &fakePipe{closeErr: boom}}
	p, err = startPrivileged("--privileged-install")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != boom || a.freed != 1 {
		t.Fatalf("close error %v, freed %d", err, a.freed)
	}
}

func TestNewAuthReportsTheCreationError(t *testing.T) {
	seams(t)
	oa := authNew
	t.Cleanup(func() { authNew = oa })
	authNew = func() (*authorization.Ref, error) { return nil, errors.New("no ref") }
	if r, err := newAuth(); err == nil || err.Error() != "no ref" || r != nil {
		t.Fatalf("newAuth = %v, %v", r, err)
	}
}

func TestGUI(t *testing.T) {
	seams(t)
	osExecutable = func() (string, error) { return "", errors.New("no exe") }
	runApp = func(application.Spec, application.Config, application.Handler) error {
		return errors.New("window opened")
	}
	if err := gui(); err == nil || err.Error() != "no exe" {
		t.Fatalf("gui without an executable: %v", err)
	}
	osExecutable = func() (string, error) { return "/x/I.app/Contents/MacOS/i", nil }
	evalSymlinks = func(p string) (string, error) { return p, nil }
	var title string
	runApp = func(_ application.Spec, cfg application.Config, h application.Handler) error {
		title = cfg.Title
		if h == nil {
			t.Error("no handler")
		}
		return errors.New("no display")
	}
	if err := gui(); err == nil || err.Error() != "no display" || title != "Claimward Installer" {
		t.Fatalf("gui: %v, title %q", err, title)
	}
}

func TestPlaceApp(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "I.app", "Contents", "MacOS", "i")
	_, want := installer.SourceApp("not-an-app-path")
	if want == nil {
		t.Fatal("SourceApp accepted a path outside a bundle")
	}
	if err := placeApp("not-an-app-path")(dir); err == nil || err.Error() != want.Error() {
		t.Fatalf("source failure: %v, want %v", err, want)
	}
	// The source is there by name but is no Claimward.app: the copy refuses.
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := placeApp(exe)(dir); err == nil {
		t.Fatal("a missing Claimward.app was installed")
	}
}

// An installer built without the digest of its helper places nothing: the pin
// is checked before the copy into the person's folder, not only by root after.
func TestPlaceAppChecksThePinBeforePlacing(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "I.app", "Contents", "MacOS", "i")
	helper := filepath.Join(root, installer.AppName, "Contents", "MacOS", "claimward-helper")
	if err := os.MkdirAll(filepath.Dir(helper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, []byte("helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := placeApp(exe)(dest); !errors.Is(err, installer.ErrNoPin) {
		t.Fatalf("placeApp: %v, want ErrNoPin", err)
	}
	if _, err := os.Lstat(filepath.Join(dest, installer.AppName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an app was placed despite the refusal: %v", err)
	}
}
