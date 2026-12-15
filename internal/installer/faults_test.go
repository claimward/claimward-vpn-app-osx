// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errInjected = errors.New("injected fault")

// failEach runs scenario once to list the filesystem operations it performs,
// then once more per operation with that one made to fail. Every failure must
// come out as an error (except a probe named in benign, whose failure is the
// ordinary "it does not exist yet"): a guard that is removed turns an injected
// failure into a silent success, which is what this catches.
//
// scenario does its setup, calls arm, then performs the operations under test.
func failEach(t *testing.T, scenario func(t *testing.T, arm func()) error, benign ...string) {
	t.Helper()
	t.Cleanup(func() { fault = nil })

	var ops []string
	record := func(op, path string) error { ops = append(ops, op); return nil }
	if err := scenario(t, func() { fault = record }); err != nil {
		t.Fatalf("the scenario fails without a fault: %v", err)
	}
	fault = nil
	if len(ops) == 0 {
		t.Fatal("the scenario performs no operation")
	}
	for i, op := range ops {
		n := 0
		inject := func(o, path string) error {
			n++
			if n-1 == i {
				return errInjected
			}
			return nil
		}
		err := scenario(t, func() { fault = inject })
		fault = nil
		ok := false
		for _, b := range benign {
			ok = ok || b == op
		}
		switch {
		case ok && err != nil:
			t.Errorf("op #%d %s: a benign failure became an error: %v", i, op, err)
		case !ok && err == nil:
			t.Errorf("op #%d %s: the failure was swallowed", i, op)
		}
	}
}

// chownFaulting makes e.Chown a faultable operation too.
func chownFaulting(e *Env) {
	orig := e.Chown
	e.Chown = func(p string, uid, gid int) error {
		if err := failed("chown", p); err != nil {
			return err
		}
		return orig(p, uid, gid)
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEveryFilesystemFailureIsReported(t *testing.T) {
	servers := []string{"https://vpn.example.org"}
	scenarios := map[string]func(t *testing.T, arm func()) error{
		"install": func(t *testing.T, arm func()) error {
			var r recorder
			e, _ := r.env(t)
			chownFaulting(e)
			src := writeApp(t, t.TempDir())
			arm()
			return e.Install(src, servers)
		},
		"upgrade": func(t *testing.T, arm func()) error {
			var r recorder
			e, _ := r.env(t)
			chownFaulting(e)
			src := writeApp(t, t.TempDir())
			if err := e.Install(src, servers); err != nil {
				t.Fatal(err)
			}
			arm()
			return e.Install(src, servers)
		},
		"install helper": func(t *testing.T, arm func()) error {
			var r recorder
			e, _ := r.env(t)
			chownFaulting(e)
			src := writeApp(t, t.TempDir())
			arm()
			return e.InstallHelper(src, servers)
		},
		"uninstall": func(t *testing.T, arm func()) error {
			var r recorder
			e, _ := r.env(t)
			chownFaulting(e)
			if err := e.Install(writeApp(t, t.TempDir()), servers); err != nil {
				t.Fatal(err)
			}
			arm()
			return e.Uninstall()
		},
		"install app": func(t *testing.T, arm func()) error {
			dir, src := realTemp(t), writeApp(t, t.TempDir())
			if _, err := InstallApp(src, dir); err != nil {
				t.Fatal(err)
			}
			arm()
			_, err := InstallApp(src, dir)
			return err
		},
		"remove app": func(t *testing.T, arm func()) error {
			dir := realTemp(t)
			if _, err := InstallApp(writeApp(t, t.TempDir()), dir); err != nil {
				t.Fatal(err)
			}
			arm()
			return RemoveApp(dir)
		},
		"validate app": func(t *testing.T, arm func()) error {
			src := writeApp(t, t.TempDir())
			arm()
			return ValidateApp(src)
		},
		"validate destination": func(t *testing.T, arm func()) error {
			dir := realTemp(t)
			arm()
			return ValidateDestination(dir)
		},
	}
	for name, sc := range scenarios {
		t.Run(name, func(t *testing.T) { failEach(t, sc, "mkdir.probe") })
	}
}

func TestReadSmall(t *testing.T) {
	dir := t.TempDir()
	if _, err := readSmall(dir); err == nil {
		t.Error("a directory was read as a file")
	}
	for size, wantErr := range map[int]bool{maxConfig: false, maxConfig + 1: true} {
		p := filepath.Join(dir, "f")
		if err := os.WriteFile(p, []byte(strings.Repeat("a", size)), 0o600); err != nil {
			t.Fatal(err)
		}
		b, err := readSmall(p)
		if (err != nil) != wantErr || (err == nil && len(b) != size) {
			t.Errorf("%d bytes: %d read, %v", size, len(b), err)
		}
	}
}

func TestValidateAppRefusals(t *testing.T) {
	// A file where the app should be: the reason is that it is not a folder.
	f := filepath.Join(t.TempDir(), AppName)
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateApp(f); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("a file: %v", err)
	}
	// A required part that is a folder: the walk would let it through.
	for _, part := range []string{"Contents/Info.plist", "Contents/MacOS/" + appExecName, "Contents/MacOS/" + helperName} {
		src := writeApp(t, t.TempDir())
		p := filepath.Join(src, part)
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := ValidateApp(src); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s as a folder: %v", part, err)
		}
	}
}

func TestCopyTreeRefusesALink(t *testing.T) {
	var r recorder
	e, _ := r.env(t)
	src := t.TempDir()
	target := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(target, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := e.copyTree(src, dst); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a link was copied: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "link")); err == nil {
		t.Error("the link's content reached the copy")
	}
}

func TestCopyFileFromAFolderFails(t *testing.T) {
	var r recorder
	e, _ := r.env(t)
	dst := filepath.Join(t.TempDir(), "out")
	if err := e.copyFile(t.TempDir(), dst, 0o644); err == nil {
		t.Error("a folder was copied as a file")
	}
}

func TestMkdirLeavesAnExistingFolderAlone(t *testing.T) {
	var r recorder
	e, _ := r.env(t)
	if err := e.mkdir(t.TempDir()); err != nil || len(r.chowns) != 0 {
		t.Errorf("existing: %v, chowned %v", err, r.chowns)
	}
	if err := e.mkdir(filepath.Join(t.TempDir(), "a", "b")); err != nil || len(r.chowns) != 1 {
		t.Errorf("missing: %v, chowned %v", err, r.chowns)
	}
}

func TestOneLine(t *testing.T) {
	if got := oneLine("a\nb\rc d"); got != "a b c d" {
		t.Errorf("%q", got)
	}
}

func TestValidateDestinationRefusals(t *testing.T) {
	root := realTemp(t)
	if err := os.Mkdir(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "real", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDestination(filepath.Join(root, "link", "sub")); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("through a link: %v", err)
	}
	if err := ValidateDestination(filepath.Join(root, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}

func TestInstallAppRefusals(t *testing.T) {
	dir := realTemp(t)
	src := writeApp(t, t.TempDir())
	if got, err := InstallApp(src, filepath.Join(dir, "none")); got != "" || err == nil {
		t.Errorf("bad destination: %q %v", got, err)
	}
	if got, err := InstallApp(filepath.Join(t.TempDir(), "none"), dir); got != "" || err == nil {
		t.Errorf("bad source: %q %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, AppName)); err == nil {
		t.Error("a refused source left an app")
	}
	t.Cleanup(func() { fault = nil })
	fault = func(op, path string) error {
		if op == "place.rename" {
			return errInjected
		}
		return nil
	}
	if got, err := InstallApp(src, dir); got != "" || !errors.Is(err, errInjected) {
		t.Errorf("failed placement: %q %v", got, err)
	}
}

// noPanic fails the test, as an assertion, when f panics: a removed guard in
// front of a nil value is a wrong answer here, not a crash that happens to turn
// the suite red.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v", what, r)
		}
	}()
	f()
}

func TestGuardsInFrontOfNilValues(t *testing.T) {
	var r recorder
	e, _ := r.env(t)
	exe := filepath.Join(t.TempDir(), "Installer.app", "Contents", "MacOS", "claimward-installer")
	for _, args := range [][]string{nil, {ActionInstall, "x"}} {
		noPanic(t, "runPrivileged", func() {
			err := runPrivileged(args, exe, 0, e)
			if err == nil || !strings.Contains(err.Error(), "expected one argument") {
				t.Errorf("%v: %v", args, err)
			}
		})
	}
	// The unprivileged copy never chowns, and has no Chown to call.
	noPanic(t, "copy without chown", func() {
		src, dst := writeApp(t, t.TempDir()), filepath.Join(t.TempDir(), "out")
		chowned := 0
		e := &Env{NoChown: true, Chown: func(string, int, int) error { chowned++; return nil }}
		if err := e.copyTree(src, dst); err != nil {
			t.Error(err)
		}
		if chowned != 0 {
			t.Errorf("the unprivileged copy chowned %d files", chowned)
		}
	})
	noPanic(t, "controller without PlaceApp", func() {
		c := &Controller{}
		if err := c.Install("/Users/x/Applications"); err == nil || !strings.Contains(err.Error(), "no way to place") {
			t.Errorf("%v", err)
		}
	})
	noPanic(t, "controller whose tool does not start", func() {
		c := &Controller{Start: func(string) (io.ReadCloser, error) { return nil, errInjected }}
		if err := c.Install(SystemApplications); !errors.Is(err, errInjected) {
			t.Errorf("%v", err)
		}
		if err := c.Uninstall(SystemApplications); !errors.Is(err, errInjected) {
			t.Errorf("%v", err)
		}
	})
}

func TestRunPrivilegedReportsItsReasons(t *testing.T) {
	var r recorder
	e, _ := r.env(t)
	if err := runPrivileged([]string{ActionInstall}, "/not/a/bundle", 0, e); err == nil || !strings.Contains(err.Error(), "not inside an application bundle") {
		t.Errorf("source: %v", err)
	}
	// A bundled server list that cannot be read is an error, not an empty list.
	dir := t.TempDir()
	writeApp(t, dir)
	exe := filepath.Join(dir, "Installer.app", "Contents", "MacOS", "claimward-installer")
	if err := os.MkdirAll(filepath.Join(dir, "Installer.app", "Contents", "Resources", configName), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := BundledServers(exe); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("unreadable list: %v", err)
	}
	if err := runPrivileged([]string{ActionInstall}, exe, 0, e); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("install with an unreadable list: %v", err)
	}
}

func TestCopyTreeReportsTheWalkError(t *testing.T) {
	src, dst := writeApp(t, t.TempDir()), filepath.Join(t.TempDir(), "out")
	fault = func(op, path string) error {
		if op == "copy.dir.read" {
			return errInjected
		}
		return nil
	}
	defer func() { fault = nil }()
	// The error is the walk's own, not a later one from carrying on with it.
	if err := (&Env{NoChown: true}).copyTree(src, dst); !errors.Is(err, errInjected) {
		t.Errorf("%v", err)
	}
}

func TestOutcomeReportsAReadError(t *testing.T) {
	steps, err := Outcome(iotestErr{})
	if err == nil || err.Error() != "read" || steps != nil {
		t.Errorf("%v %v", steps, err)
	}
}
