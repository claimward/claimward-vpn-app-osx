// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type recorder struct {
	chowns []string
	runs   []string
	runErr map[string]error
}

func (r *recorder) env(t *testing.T) (*Env, *bytes.Buffer) {
	t.Helper()
	out := &bytes.Buffer{}
	return &Env{
		Paths: Paths{Root: t.TempDir()},
		// writeApp's helper, and no helper.json.
		Pin: Pin{Helper: hexSum(testHelper)},
		Chown: func(p string, uid, gid int) error {
			if uid != 0 || gid != 0 {
				t.Errorf("chown %s to %d:%d, want 0:0", p, uid, gid)
			}
			r.chowns = append(r.chowns, p)
			return nil
		},
		Run: func(prog string, args ...string) ([]byte, error) {
			r.runs = append(r.runs, prog+" "+strings.Join(args, " "))
			return []byte("out"), r.runErr[args[0]]
		},
		Out: out,
	}, out
}

func writeApp(t *testing.T, dir string) string {
	t.Helper()
	app := filepath.Join(dir, AppName)
	for rel, mode := range map[string]os.FileMode{
		"Contents/Info.plist":                0o644,
		"Contents/MacOS/" + appExecName:      0o755,
		"Contents/MacOS/" + helperName:       0o700,
		"Contents/Resources/AppIcon.icns":    0o666,
		"Contents/_CodeSignature/CodeResour": 0o600,
	} {
		p := filepath.Join(app, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x:"+rel), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func TestSourceApp(t *testing.T) {
	got, err := SourceApp("/Volumes/Claimward/Install Claimward.app/Contents/MacOS/claimward-installer")
	if err != nil || got != "/Volumes/Claimward/Claimward.app" {
		t.Fatalf("SourceApp = %q, %v", got, err)
	}
	for _, bad := range []string{
		"", "relative/X.app/Contents/MacOS/x", "/a/../b/X.app/Contents/MacOS/x",
		"/a/X.app/Contents/MacOS/../MacOS/x", "/tmp/claimward-installer", "/a/X/Contents/MacOS/x",
		"/a/X.app/Contents/Other/x", "/a/X.app/Other/MacOS/x", "/a/.app/Contents/MacOS/x",
	} {
		if got, err := SourceApp(bad); err == nil {
			t.Errorf("SourceApp(%q) = %q, want a refusal", bad, got)
		}
	}
}

func TestParseServers(t *testing.T) {
	got, err := ParseServers([]byte(`{"servers":["https://vpn.example.org"]}`))
	if err != nil || len(got) != 1 || got[0] != "https://vpn.example.org" {
		t.Fatalf("ParseServers = %v, %v", got, err)
	}
	if _, err := ParseServers([]byte(`{"servers":["http://vpn.example.org"]}`)); err == nil {
		t.Error("a cleartext server was accepted")
	}
	if _, err := ParseServers([]byte(`{"servers":`)); err == nil {
		t.Error("invalid JSON was accepted")
	}
}

func TestConfigPath(t *testing.T) {
	got := ConfigPath("/V/I.app/Contents/MacOS/i")
	if want := "/V/I.app/Contents/Resources/helper.json"; got != want {
		t.Fatalf("ConfigPath = %q, want %q", got, want)
	}
}

// helperConfig writes a helper.json of these servers outside the app and pins
// e to it; the path is what Install and InstallHelper are given.
func helperConfig(t *testing.T, e *Env, servers []string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), configName)
	b := ConfigFile(servers)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	e.Pin.Config = hexSum(string(b))
	return p
}

func TestValidateApp(t *testing.T) {
	good := writeApp(t, t.TempDir())
	if err := ValidateApp(good); err != nil {
		t.Fatal(err)
	}
	if err := ValidateApp(filepath.Join(good, "missing")); err == nil {
		t.Error("a missing source was accepted")
	}
	if err := ValidateApp(filepath.Join(good, "Contents", "Info.plist")); err == nil {
		t.Error("a file was accepted as the app")
	}
	for _, rel := range []string{"Contents/Info.plist", "Contents/MacOS/" + appExecName, "Contents/MacOS/" + helperName} {
		app := writeApp(t, t.TempDir())
		if err := os.Remove(filepath.Join(app, rel)); err != nil {
			t.Fatal(err)
		}
		if err := ValidateApp(app); err == nil {
			t.Errorf("an app without %s was accepted", rel)
		}
		if err := os.Symlink("/etc/passwd", filepath.Join(app, rel)); err != nil {
			t.Fatal(err)
		}
		if err := ValidateApp(app); err == nil {
			t.Errorf("an app whose %s is a link was accepted", rel)
		}
	}
	linked := writeApp(t, t.TempDir())
	if err := os.Symlink("/etc", filepath.Join(linked, "Contents", "Resources", "etc")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateApp(linked); err == nil {
		t.Error("an app holding a link was accepted")
	}
	// The source itself a link to a directory.
	dir := t.TempDir()
	if err := os.Symlink(good, filepath.Join(dir, "L")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateApp(filepath.Join(dir, "L")); err == nil {
		t.Error("a linked source was accepted")
	}
}

func TestValidateAppBounds(t *testing.T) {
	old := maxFiles
	defer func() { maxFiles = old }()
	maxFiles = 3
	if err := ValidateApp(writeApp(t, t.TempDir())); err == nil {
		t.Error("too many files were accepted")
	}
	maxFiles = old
	oldB := maxTreeBytes
	defer func() { maxTreeBytes = oldB }()
	maxTreeBytes = 10
	if err := ValidateApp(writeApp(t, t.TempDir())); err == nil {
		t.Error("too many bytes were accepted")
	}
}

func TestInstall(t *testing.T) {
	rec := &recorder{}
	e, out := rec.env(t)
	src := writeApp(t, t.TempDir())
	if err := e.Install(src, helperConfig(t, e, []string{"https://vpn.example.org"})); err != nil {
		t.Fatal(err)
	}
	app := e.Paths.App()
	// Modes are normalised: nothing is writable by the group or others.
	for rel, want := range map[string]os.FileMode{
		"Contents/Info.plist":                0o644,
		"Contents/MacOS/" + appExecName:      0o755,
		"Contents/MacOS/" + helperName:       0o755,
		"Contents/Resources/AppIcon.icns":    0o755, // 0666 has an exec bit? no: see below
		"Contents/_CodeSignature/CodeResour": 0o644,
	} {
		fi, err := os.Stat(filepath.Join(app, rel))
		if err != nil {
			t.Fatal(err)
		}
		if rel == "Contents/Resources/AppIcon.icns" {
			want = 0o644
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", rel, fi.Mode().Perm(), want)
		}
	}
	fi, err := os.Stat(filepath.Join(app, "Contents", "MacOS"))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("directory mode %v, %v", fi.Mode().Perm(), err)
	}
	if b, err := os.ReadFile(e.Paths.Helper()); err != nil || string(b) != "x:Contents/MacOS/"+helperName {
		t.Errorf("helper = %q, %v", b, err)
	}
	if fi, _ := os.Stat(e.Paths.Helper()); fi.Mode().Perm() != 0o755 {
		t.Errorf("helper mode %v", fi.Mode().Perm())
	}
	cfg, _ := os.ReadFile(e.Paths.Config())
	if !strings.Contains(string(cfg), "https://vpn.example.org") {
		t.Errorf("config = %s", cfg)
	}
	plist, _ := os.ReadFile(e.Paths.Plist())
	if !strings.Contains(string(plist), "<string>/Library/PrivilegedHelperTools/claimward-helper</string>") || !strings.Contains(string(plist), "<string>"+Label+"</string>") {
		t.Errorf("plist = %s", plist)
	}
	if fi, _ := os.Stat(e.Paths.Plist()); fi.Mode().Perm() != 0o644 {
		t.Errorf("plist mode %v", fi.Mode().Perm())
	}
	want := []string{
		launchctl + " bootout system/" + Label,
		launchctl + " bootstrap system " + e.Paths.Plist(),
		launchctl + " enable system/" + Label,
	}
	if strings.Join(rec.runs, "\n") != strings.Join(want, "\n") {
		t.Errorf("launchctl calls = %q", rec.runs)
	}
	if len(rec.chowns) == 0 {
		t.Error("nothing was chowned")
	}
	if !strings.Contains(out.String(), StepPrefix+"Starting the helper") {
		t.Errorf("steps = %q", out.String())
	}
}

func TestInstallTwiceKeepsConfigReplacesApp(t *testing.T) {
	rec := &recorder{}
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	if err := e.Install(src, helperConfig(t, e, []string{"https://one.example.org"})); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(e.Paths.App(), "Contents", "stale")
	if err := os.WriteFile(stale, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.Install(src, helperConfig(t, e, []string{"https://two.example.org"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("the old app was not replaced")
	}
	cfg, _ := os.ReadFile(e.Paths.Config())
	if !strings.Contains(string(cfg), "one.example.org") || strings.Contains(string(cfg), "two.example.org") {
		t.Errorf("the configuration was overwritten: %s", cfg)
	}
	// A leftover staging directory from a crash does not stop an install.
	staging := filepath.Join(filepath.Dir(e.Paths.App()), "."+AppName+".installing", "junk")
	if err := os.MkdirAll(filepath.Dir(staging), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Pin.Config = ""
	if err := e.Install(src, ""); err != nil {
		t.Fatal(err)
	}
}

func TestInstallEmptyConfig(t *testing.T) {
	rec := &recorder{}
	e, _ := rec.env(t)
	if err := e.Install(writeApp(t, t.TempDir()), ""); err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(e.Paths.Config())
	if !strings.Contains(string(cfg), `"servers": []`) {
		t.Errorf("config = %s", cfg)
	}
}

func TestInstallFailures(t *testing.T) {
	// An invalid source.
	rec := &recorder{}
	e, _ := rec.env(t)
	if err := e.Install(filepath.Join(t.TempDir(), "none"), ""); err == nil {
		t.Error("a missing source installed")
	}
	// launchctl bootstrap and enable failing, each reported, bootout ignored.
	for _, verb := range []string{"bootstrap", "enable"} {
		rec := &recorder{runErr: map[string]error{verb: errors.New("boom"), "bootout": errors.New("not loaded")}}
		e, _ := rec.env(t)
		err := e.Install(writeApp(t, t.TempDir()), "")
		if err == nil || !strings.Contains(err.Error(), verb) {
			t.Errorf("%s failing: %v", verb, err)
		}
	}
	// A chown that fails stops the install.
	rec = &recorder{}
	e, _ = rec.env(t)
	e.Chown = func(string, int, int) error { return errors.New("no chown") }
	if err := e.Install(writeApp(t, t.TempDir()), ""); err == nil {
		t.Error("a failing chown did not stop the install")
	}
	// A config that exists but cannot be examined.
	rec = &recorder{}
	e, _ = rec.env(t)
	if err := os.MkdirAll(filepath.Dir(e.Paths.Config()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.Paths.Config()), "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(e.Paths.Config()), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Dir(e.Paths.Config()), 0o755)
	if os.Geteuid() != 0 {
		if err := e.Install(writeApp(t, t.TempDir()), ""); err == nil {
			t.Error("an unreadable configuration directory installed")
		}
	}
}

func TestUninstall(t *testing.T) {
	rec := &recorder{}
	e, _ := rec.env(t)
	if err := e.Install(writeApp(t, t.TempDir()), helperConfig(t, e, []string{"https://vpn.example.org"})); err != nil {
		t.Fatal(err)
	}
	ownedBy(t, rootUID)
	makeSocket(t, e.Paths.Socket())
	rec.runs = nil
	if err := e.Uninstall(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{e.Paths.App(), e.Paths.Helper(), e.Paths.Plist(), e.Paths.Socket(), e.Paths.SocketDir()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s remains", p)
		}
	}
	if _, err := os.Lstat(e.Paths.Config()); err != nil {
		t.Errorf("the configuration was removed: %v", err)
	}
	if len(rec.runs) != 1 || !strings.Contains(rec.runs[0], "bootout") {
		t.Errorf("runs = %q", rec.runs)
	}
	// Uninstalling what is not there is not an error.
	if err := e.Uninstall(); err != nil {
		t.Errorf("second uninstall: %v", err)
	}
}

// The socket directory goes with the socket, but only when it is a plain,
// empty directory: anything else is not something this installer vouches for.
func TestUninstallSocketDir(t *testing.T) {
	if socketDir == "" {
		if runtime.GOOS == "darwin" {
			t.Fatal("no managed socket directory on macOS: this test would skip silently")
		}
		t.Skip("no managed socket directory off macOS")
	}
	// Each test is the owner root has in production (rootUID, which no test
	// changes) unless it says otherwise.
	setup := func(t *testing.T) *Env {
		ownedBy(t, rootUID)
		rec := &recorder{}
		e, _ := rec.env(t)
		if err := os.MkdirAll(e.Paths.SocketDir(), 0o755); err != nil {
			t.Fatal(err)
		}
		makeSocket(t, e.Paths.Socket())
		return e
	}
	for name, run := range map[string]func(*Env) error{
		"uninstall":        (*Env).Uninstall,
		"uninstall helper": (*Env).UninstallHelper,
	} {
		t.Run(name+" removes socket and directory", func(t *testing.T) {
			e := setup(t)
			if err := run(e); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{e.Paths.Socket(), e.Paths.SocketDir()} {
				if _, err := os.Lstat(p); err == nil {
					t.Errorf("%s remains", p)
				}
			}
		})
	}
	t.Run("a directory with something else in it stays", func(t *testing.T) {
		e := setup(t)
		other := filepath.Join(e.Paths.SocketDir(), "other")
		if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.Uninstall(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(other); err != nil {
			t.Errorf("a file that is not ours was removed: %v", err)
		}
		if _, err := os.Lstat(e.Paths.Socket()); err == nil {
			t.Error("the socket remains")
		}
	})
	t.Run("a symbolic link is left alone", func(t *testing.T) {
		ownedBy(t, rootUID) // so that only the "not a directory" check can hold
		rec := &recorder{}
		e, _ := rec.env(t)
		target := t.TempDir()
		// What a root uninstall must not touch: a socket and a file inside the
		// link's target, under the helper's own name.
		makeSocket(t, filepath.Join(target, "helper.sock"))
		keep := filepath.Join(target, "keep")
		if err := os.WriteFile(keep, []byte("precious"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(e.Paths.SocketDir()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, e.Paths.SocketDir()); err != nil {
			t.Fatal(err)
		}
		if err := e.Uninstall(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(e.Paths.SocketDir()); err != nil {
			t.Errorf("the link was removed: %v", err)
		}
		if b, err := os.ReadFile(keep); err != nil || string(b) != "precious" {
			t.Errorf("the target's content changed: %q %v", b, err)
		}
		if _, err := os.Lstat(filepath.Join(target, "helper.sock")); err != nil {
			t.Errorf("the socket inside the link's target was removed: %v", err)
		}
	})
	t.Run("a directory not owned by root is left alone", func(t *testing.T) {
		e := setup(t)
		ownedBy(t, rootUID+501)
		if err := e.Uninstall(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(e.Paths.Socket()); err != nil {
			t.Errorf("a socket in a directory that is not root's was removed: %v", err)
		}
	})
	t.Run("a directory writable by group or others is left alone", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o775, 0o757, 0o777} {
			e := setup(t)
			if err := os.Chmod(e.Paths.SocketDir(), mode); err != nil {
				t.Fatal(err)
			}
			if err := e.Uninstall(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(e.Paths.Socket()); err != nil {
				t.Errorf("mode %o: a socket in a directory the helper would refuse was removed: %v", mode, err)
			}
			// 0755 and 0700 are what the helper accepts.
			if err := os.Chmod(e.Paths.SocketDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := e.Uninstall(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(e.Paths.SocketDir()); err == nil {
				t.Errorf("mode %o then 0755: the directory remains", mode)
			}
		}
	})
	t.Run("something that is not a socket is left alone", func(t *testing.T) {
		e := setup(t)
		if err := os.Remove(e.Paths.Socket()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Paths.Socket(), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.Uninstall(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(e.Paths.Socket()); err != nil {
			t.Errorf("a regular file was removed as if it were the socket: %v", err)
		}
	})
	t.Run("a socket left by an older helper is removed", func(t *testing.T) {
		rec := &recorder{}
		e, _ := rec.env(t)
		old := e.Paths.at(legacySocket)
		makeSocket(t, old)
		if err := e.Uninstall(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(old); err == nil {
			t.Error("the legacy socket remains")
		}
		// A file of that name that is not a socket stays.
		if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.UninstallHelper(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(old); err != nil {
			t.Errorf("a regular file at the legacy path was removed: %v", err)
		}
	})
	t.Run("a file in its place is left alone", func(t *testing.T) {
		ownedBy(t, rootUID) // so that only the "not a directory" check can hold
		rec := &recorder{}
		e, _ := rec.env(t)
		if err := os.MkdirAll(filepath.Dir(e.Paths.SocketDir()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Paths.SocketDir(), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.Uninstall(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(e.Paths.SocketDir()); err != nil {
			t.Errorf("the file was removed: %v", err)
		}
	})
	// Each lstat of the three places is read on its own: an unreadable one is an
	// error, whichever of them it is.
	t.Run("an unreadable lstat of each place is an error", func(t *testing.T) {
		for name, pick := range map[string]func(*Env) string{
			"the socket directory": func(e *Env) string { return e.Paths.SocketDir() },
			"the socket inside":    func(e *Env) string { return e.Paths.Socket() },
			"the legacy socket":    func(e *Env) string { return e.Paths.at(legacySocket) },
		} {
			e := setup(t)
			makeSocket(t, e.Paths.at(legacySocket))
			bad := pick(e)
			fault = func(op, path string) error {
				if op == "uninstall.lstat" && path == bad {
					return errors.New("injected")
				}
				return nil
			}
			err := e.Uninstall()
			fault = nil
			if err == nil {
				t.Errorf("%s: a failing lstat was ignored", name)
			}
		}
	})
	t.Run("a socket that cannot be removed is an error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can remove anything")
		}
		e := setup(t)
		if err := os.Chmod(e.Paths.SocketDir(), 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(e.Paths.SocketDir(), 0o755)
		if err := e.Uninstall(); err == nil {
			t.Error("a socket that stayed was reported as removed")
		}
	})
	t.Run("a legacy socket that cannot be removed is an error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can remove anything")
		}
		rec := &recorder{}
		e, _ := rec.env(t)
		old := e.Paths.at(legacySocket)
		makeSocket(t, old)
		if err := os.Chmod(filepath.Dir(old), 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(filepath.Dir(old), 0o755)
		if err := e.Uninstall(); err == nil {
			t.Error("a legacy socket that stayed was reported as removed")
		}
	})
	t.Run("an unreadable lstat is an error", func(t *testing.T) {
		e := setup(t)
		fault = func(op, path string) error {
			if op == "uninstall.lstat" {
				return errors.New("injected")
			}
			return nil
		}
		defer func() { fault = nil }()
		if err := e.Uninstall(); err == nil {
			t.Error("a failing lstat was ignored")
		}
	})
}

func TestRunPrivileged(t *testing.T) {
	dir := t.TempDir()
	writeApp(t, dir)
	exe := filepath.Join(dir, "Installer.app", "Contents", "MacOS", "claimward-installer")

	cfgPin := ""
	run := func(args []string, euid int) (int, string, *recorder, *Env) {
		rec := &recorder{}
		e, out := rec.env(t)
		e.Pin.Config = cfgPin
		code := RunPrivileged(args, exe, euid, e)
		return code, out.String(), rec, e
	}
	// Refusals: not root, no argument, two arguments, an unknown one, a path.
	for _, tc := range []struct {
		args []string
		euid int
	}{
		{[]string{ActionInstall}, 501},
		{nil, 0},
		{[]string{ActionInstall, "/tmp/evil.app"}, 0},
		{[]string{"--install"}, 0},
		{[]string{"/tmp/evil.app"}, 0},
		{[]string{""}, 0},
	} {
		code, out, rec, _ := run(tc.args, tc.euid)
		if code != 1 || !strings.Contains(out, ErrorPrefix) || strings.Contains(out, OK+"\n") || len(rec.runs) != 0 || len(rec.chowns) != 0 {
			t.Errorf("%v as %d: code %d, output %q, runs %q", tc.args, tc.euid, code, out, rec.runs)
		}
	}
	// An executable outside a bundle.
	rec := &recorder{}
	e, out := rec.env(t)
	if code := RunPrivileged([]string{ActionInstall}, "/tmp/claimward-installer", 0, e); code != 1 || !strings.Contains(out.String(), ErrorPrefix) {
		t.Errorf("outside a bundle: %d %q", code, out)
	}
	// A bad bundled server list.
	res := filepath.Join(dir, "Installer.app", "Contents", "Resources")
	if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := `{"servers":["http://x"]}`
	if err := os.WriteFile(filepath.Join(res, configName), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	// Not what the installer was built with: refused before it is parsed.
	if code, out, _, _ := run([]string{ActionInstall}, 0); code != 1 || !strings.Contains(out, "built with") {
		t.Errorf("unpinned config: %d %q", code, out)
	}
	// Pinned but not valid: the parser still refuses it.
	cfgPin = hexSum(bad)
	if code, out, _, _ := run([]string{ActionInstall}, 0); code != 1 || !strings.Contains(out, "server") {
		t.Errorf("bad servers: %d %q", code, out)
	}
	cfgPin = ""
	if err := os.Remove(filepath.Join(res, configName)); err != nil {
		t.Fatal(err)
	}
	// An install and an uninstall.
	code, out2, _, e2 := run([]string{ActionInstall}, 0)
	if code != 0 || !strings.HasSuffix(out2, OK+"\n") {
		t.Fatalf("install: %d %q", code, out2)
	}
	_ = e2
	if code, out3, _, _ := run([]string{ActionUninstall}, 0); code != 0 || !strings.HasSuffix(out3, OK+"\n") {
		t.Errorf("uninstall: %d %q", code, out3)
	}
}

func TestOutcome(t *testing.T) {
	steps, err := Outcome(strings.NewReader("STEP a\nSTEP b\nOK\n"))
	if err != nil || len(steps) != 2 || steps[1] != "b" {
		t.Errorf("ok: %v %v", steps, err)
	}
	if _, err := Outcome(strings.NewReader("STEP a\nERROR it broke\n")); err == nil || err.Error() != "it broke" {
		t.Errorf("error line: %v", err)
	}
	for _, s := range []string{"", "STEP a\n", "garbage\n", "OK\ngarbage\n", "ERROR x\nOK\nSTEP y\nnoise"} {
		if _, err := Outcome(strings.NewReader(s)); err == nil && s != "ERROR x\nOK\nSTEP y\nnoise" {
			t.Errorf("%q was taken as a success", s)
		}
	}
	if _, err := Outcome(iotestErr{}); err == nil {
		t.Error("a read error was taken as a success")
	}
	// A forged OK inside a STEP line is not an answer.
	if _, err := Outcome(strings.NewReader("STEP OK\n")); err == nil {
		t.Error("STEP OK was taken as OK")
	}
	// Output is bounded.
	long := strings.NewReader(strings.Repeat("STEP x\n", 1<<18) + "OK\n")
	if _, err := Outcome(long); err == nil {
		t.Error("an output past the bound was taken as a success")
	}
}

type iotestErr struct{}

func (iotestErr) Read([]byte) (int, error) { return 0, errors.New("read") }

type pipe struct {
	io.Reader
	closed *bool
}

func (p pipe) Close() error { *p.closed = true; return nil }

func TestController(t *testing.T) {
	newC := func(out string, startErr error, avail func() bool) (*Controller, *[]string, *bool) {
		var steps []string
		closed := false
		return &Controller{
			Start: func(action string) (io.ReadCloser, error) {
				if startErr != nil {
					return nil, startErr
				}
				return pipe{strings.NewReader(out), &closed}, nil
			},
			Available: avail,
			Wait:      3 * time.Second, Every: time.Second,
			Sleep: func(time.Duration) {},
			Step:  func(s string) { steps = append(steps, s) },
		}, &steps, &closed
	}
	yes := func() bool { return true }
	no := func() bool { return false }

	c, steps, closed := newC("STEP a\nOK\n", nil, yes)
	if err := c.Install(SystemApplications); err != nil || len(*steps) != 1 || !*closed {
		t.Errorf("install: %v %v %v", err, *steps, *closed)
	}
	// Answered OK but the socket never answers: not a success.
	// The wait is measured on the clock, not by counting sleeps.
	sleeps := 0
	clock := time.Unix(1000, 0)
	// A wait that never ends would answer here instead of hanging.
	c, _, _ = newC("OK\n", nil, func() bool { return sleeps > 50 })
	c.Now = func() time.Time { return clock }
	c.Sleep = func(d time.Duration) { sleeps++; clock = clock.Add(d) }
	if err := c.Install(SystemApplications); !errors.Is(err, ErrNotListening) || sleeps != 3 {
		t.Errorf("not listening: %v after %d sleeps", err, sleeps)
	}
	// A sleep that overshoots ends the wait at once: 10 s elapsed >= 3 s.
	sleeps = 0
	c.Sleep = func(time.Duration) { sleeps++; clock = clock.Add(10 * time.Second) }
	if err := c.Install(SystemApplications); !errors.Is(err, ErrNotListening) || sleeps != 1 {
		t.Errorf("slow sleeps: %v after %d sleeps", err, sleeps)
	}
	// Answering just inside the window still succeeds (2 s < 3 s).
	sleeps = 0
	c.Available = func() bool { return sleeps == 2 }
	c.Sleep = func(d time.Duration) { sleeps++; clock = clock.Add(d) }
	if err := c.Install(SystemApplications); err != nil {
		t.Errorf("answer inside the window: %v", err)
	}
	// The socket answers late.
	calls := 0
	c, _, _ = newC("OK\n", nil, func() bool { calls++; return calls == 3 })
	if err := c.Install(SystemApplications); err != nil {
		t.Errorf("late socket: %v", err)
	}
	// The socket answers although the tool said ERROR: still a failure.
	c, _, _ = newC("ERROR no\n", nil, yes)
	if err := c.Install(SystemApplications); err == nil || !strings.Contains(err.Error(), "no") {
		t.Errorf("error: %v", err)
	}
	c, _, _ = newC("", errors.New("cancelled"), yes)
	if err := c.Install(SystemApplications); err == nil {
		t.Error("a cancelled authorization installed")
	}
	// A nil Step is allowed.
	c, _, _ = newC("STEP a\nOK\n", nil, yes)
	c.Step = nil
	if err := c.Install(SystemApplications); err != nil {
		t.Error(err)
	}

	c, _, _ = newC("OK\n", nil, no)
	if err := c.Uninstall(SystemApplications); err != nil {
		t.Errorf("uninstall: %v", err)
	}
	c, _, _ = newC("OK\n", nil, yes)
	if err := c.Uninstall(SystemApplications); err == nil {
		t.Error("an uninstall whose helper still answers succeeded")
	}
	c, _, _ = newC("ERROR x\n", nil, no)
	if err := c.Uninstall(SystemApplications); err == nil {
		t.Error("a failed uninstall succeeded")
	}
}

func TestPlistMatchesDeploy(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "deploy", Label+".plist"))
	if err != nil {
		t.Fatal(err)
	}
	if got := Plist(filepath.Join(helperDir, helperName)); !bytes.Equal(got, want) {
		t.Errorf("the generated plist differs from deploy/%s.plist:\n%s", Label, got)
	}
}
