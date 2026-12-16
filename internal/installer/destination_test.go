// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateDestination(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateDestination(real); err != nil {
		t.Errorf("a plain folder: %v", err)
	}
	link := filepath.Join(real, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(real, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]string{
		"empty":        "",
		"relative":     "Applications",
		"dot":          ".",
		"unclean":      real + "/../" + filepath.Base(real),
		"trailing":     real + "/",
		"nul":          real + "\x00x",
		"root":         "/",
		"symlink":      link,
		"below link":   filepath.Join(link, "x"),
		"missing":      filepath.Join(real, "none"),
		"a file":       file,
		"tilde":        "~/Applications",
		"double slash": real + "//x",
	} {
		if err := ValidateDestination(d); err == nil {
			t.Errorf("%s: %q was accepted", name, d)
		}
	}
}

func TestInstallApp(t *testing.T) {
	src := writeApp(t, t.TempDir())
	dest, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, err := InstallApp(src, dest)
	if err != nil || app != filepath.Join(dest, AppName) {
		t.Fatalf("InstallApp = %q, %v", app, err)
	}
	fi, err := os.Stat(filepath.Join(app, "Contents", "MacOS", helperName))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("helper copy: %v, %v", fi, err)
	}
	// A second install replaces the first.
	if err := os.WriteFile(filepath.Join(app, "stale"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallApp(src, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(app, "stale")); !os.IsNotExist(err) {
		t.Errorf("a stale file survived: %v", err)
	}
	// No staging directory is left behind.
	ents, _ := os.ReadDir(dest)
	if len(ents) != 1 {
		t.Errorf("destination holds %d entries, want 1", len(ents))
	}
	// Refusals: a bad destination, a bad source.
	if _, err := InstallApp(src, "relative"); err == nil {
		t.Error("a relative destination was accepted")
	}
	if _, err := InstallApp(filepath.Join(t.TempDir(), "none"), dest); err == nil {
		t.Error("a missing source was accepted")
	}
}

func TestRemoveApp(t *testing.T) {
	src := writeApp(t, t.TempDir())
	dest, _ := filepath.EvalSymlinks(t.TempDir())
	if _, err := InstallApp(src, dest); err != nil {
		t.Fatal(err)
	}
	if err := RemoveApp(dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, AppName)); !os.IsNotExist(err) {
		t.Errorf("the app is still there: %v", err)
	}
	if err := RemoveApp(dest); err != nil {
		t.Errorf("removing an absent app: %v", err)
	}
	if err := RemoveApp("relative"); err == nil {
		t.Error("a relative destination was accepted")
	}
}

func TestDestinations(t *testing.T) {
	home := t.TempDir()
	// ~/Applications is offered only when it exists as a folder.
	ds := Destinations(home)
	if len(ds) != 1 || ds[0].Dir != SystemApplications {
		t.Errorf("without ~/Applications: %v", ds)
	}
	if err := os.WriteFile(filepath.Join(home, "Applications"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ds := Destinations(home); len(ds) != 1 {
		t.Errorf("a file named Applications: %v", ds)
	}
	if err := os.Remove(filepath.Join(home, "Applications")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "Applications"), 0o755); err != nil {
		t.Fatal(err)
	}
	ds = Destinations(home)
	if len(ds) != 2 || ds[0].Dir != SystemApplications || ds[1].Dir != filepath.Join(home, "Applications") {
		t.Errorf("with ~/Applications: %v", ds)
	}
	if ds := Destinations(""); len(ds) != 1 {
		t.Errorf("without a home: %v", ds)
	}
}

func TestFreeSpace(t *testing.T) {
	n, err := FreeSpace(t.TempDir())
	if err != nil || n == 0 {
		t.Errorf("FreeSpace = %d, %v", n, err)
	}
	// A folder that does not exist yet is measured by its parent.
	if n, err := FreeSpace(filepath.Join(t.TempDir(), "a", "b")); err != nil || n == 0 {
		t.Errorf("missing folder: %d, %v", n, err)
	}
}

func TestInstallHelperKeepsAppOutOfRoot(t *testing.T) {
	rec := &recorder{}
	e, out := rec.env(t)
	src := writeApp(t, t.TempDir())
	if err := e.InstallHelper(src, helperConfig(t, e, []string{"https://vpn.example.org"})); err != nil {
		t.Fatal(err)
	}
	// The helper is installed root-owned at its fixed place, from the source.
	b, err := os.ReadFile(e.Paths.Helper())
	if err != nil || string(b) != "x:Contents/MacOS/"+helperName {
		t.Errorf("helper = %q, %v", b, err)
	}
	if fi, _ := os.Stat(e.Paths.Helper()); fi.Mode().Perm() != 0o755 {
		t.Errorf("helper mode %v", fi.Mode().Perm())
	}
	plist, _ := os.ReadFile(e.Paths.Plist())
	if !strings.Contains(string(plist), "<string>/Library/PrivilegedHelperTools/claimward-helper</string>") {
		t.Errorf("plist = %s", plist)
	}
	// No app was written by the privileged side.
	if _, err := os.Stat(e.Paths.App()); !os.IsNotExist(err) {
		t.Errorf("the privileged side wrote an app: %v", err)
	}
	if !strings.Contains(out.String(), StepPrefix+"Starting the helper") {
		t.Errorf("output = %q", out)
	}
	// A bad source is refused before anything is touched.
	rec2 := &recorder{}
	e2, _ := rec2.env(t)
	if err := e2.InstallHelper(filepath.Join(t.TempDir(), "none"), ""); err == nil {
		t.Error("a missing source was accepted")
	}
	if len(rec2.runs) != 0 || len(rec2.chowns) != 0 {
		t.Errorf("a refused source still ran %q", rec2.runs)
	}
}

func TestRunPrivilegedInstallHelper(t *testing.T) {
	dir := t.TempDir()
	writeApp(t, dir)
	exe := filepath.Join(dir, "Installer.app", "Contents", "MacOS", "claimward-installer")
	rec := &recorder{}
	e, out := rec.env(t)
	if code := RunPrivileged([]string{ActionInstallHelper}, exe, 0, e); code != 0 || !strings.HasSuffix(out.String(), OK+"\n") {
		t.Fatalf("install helper: %d %q", code, out)
	}
	if _, err := os.Stat(e.Paths.App()); !os.IsNotExist(err) {
		t.Errorf("an app was written: %v", err)
	}
	rec = &recorder{}
	e, out = rec.env(t)
	if code := RunPrivileged([]string{ActionInstallHelper}, exe, 501, e); code != 1 || len(rec.runs) != 0 {
		t.Errorf("as a user: %d %q", code, out)
	}
}

func TestControllerDestinations(t *testing.T) {
	var calls []string
	c := &Controller{
		Start: func(action string) (io.ReadCloser, error) {
			calls = append(calls, "start "+action)
			return pipe{strings.NewReader("OK\n"), new(bool)}, nil
		},
		PlaceApp:  func(d string) error { calls = append(calls, "place "+d); return nil },
		RemoveApp: func(d string) error { calls = append(calls, "remove "+d); return nil },
		Available: func() bool { return true },
		Wait:      time.Second, Every: time.Second, Sleep: func(time.Duration) {},
	}
	// The app is placed, unprivileged, before the privileged part runs.
	if err := c.Install("/Users/me/Applications"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, "|"); got != "place /Users/me/Applications|start "+ActionInstallHelper {
		t.Errorf("home install: %s", got)
	}
	calls = nil
	if err := c.Install(SystemApplications); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, "|"); got != "start "+ActionInstall {
		t.Errorf("system install: %s", got)
	}
	// A placement failure never asks for the administrator.
	calls = nil
	c.PlaceApp = func(string) error { return errors.New("bad folder") }
	if err := c.Install("/x"); err == nil || len(calls) != 0 {
		t.Errorf("failed placement: %v %v", err, calls)
	}
	c.PlaceApp = nil
	if err := c.Install("/x"); err == nil || len(calls) != 0 {
		t.Errorf("no placer: %v %v", err, calls)
	}
	// Uninstall removes the user's copy after the privileged part.
	calls = nil
	c.Available = func() bool { return false }
	if err := c.Uninstall("/Users/me/Applications"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, "|"); got != "start "+ActionUninstallHelper+"|remove /Users/me/Applications" {
		t.Errorf("uninstall: %s", got)
	}
	calls = nil
	if err := c.Uninstall(SystemApplications); err != nil || strings.Join(calls, "|") != "start "+ActionUninstall {
		t.Errorf("system uninstall: %v %v", err, calls)
	}
	c.RemoveApp = func(string) error { return errors.New("busy") }
	if err := c.Uninstall("/x"); err == nil {
		t.Error("a failed removal succeeded")
	}
}
