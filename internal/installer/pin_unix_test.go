// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// install runs Install and InstallHelper, the two roads to the trust decision.
var installs = []struct {
	name string
	run  func(e *Env, src, cfg string) error
}{
	{"Install", func(e *Env, src, cfg string) error { return e.Install(src, cfg) }},
	{"InstallHelper", func(e *Env, src, cfg string) error { return e.InstallHelper(src, cfg) }},
}

func assertNothingInstalled(t *testing.T, name string, e *Env, rec *recorder) {
	t.Helper()
	if len(rec.runs) != 0 {
		t.Errorf("%s: the system was touched: %q", name, rec.runs)
	}
	for _, p := range []string{e.Paths.Helper(), e.Paths.Plist(), e.Paths.App(), e.Paths.Config()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s: %s was installed", name, p)
		}
	}
	if _, err := os.Lstat(e.Paths.Staging()); err == nil {
		t.Errorf("%s: the staging folder was left", name)
	}
}

func TestInstallRefusesAHelperThatIsNotThePinned(t *testing.T) {
	for _, in := range installs {
		var rec recorder
		e, _ := rec.env(t)
		src := writeApp(t, t.TempDir())
		if err := os.WriteFile(filepath.Join(src, "Contents", "MacOS", helperName), []byte("evil"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := in.run(e, src, ""); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: %v", in.name, err)
		}
		assertNothingInstalled(t, in.name, e, &rec)
		// The same call with the pinned helper goes through.
		if err := os.WriteFile(filepath.Join(src, "Contents", "MacOS", helperName), []byte(testHelper), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := in.run(e, src, ""); err != nil {
			t.Errorf("%s: the pinned helper: %v", in.name, err)
		}
		if b, err := os.ReadFile(e.Paths.Helper()); err != nil || string(b) != testHelper {
			t.Errorf("%s: installed %q, %v", in.name, b, err)
		}
	}
}

func TestInstallRefusesAnInstallerBuiltWithoutADigest(t *testing.T) {
	for _, in := range installs {
		var rec recorder
		e, _ := rec.env(t)
		e.Pin = Pin{}
		src := writeApp(t, t.TempDir())
		if err := in.run(e, src, ""); !errors.Is(err, ErrNoPin) {
			t.Errorf("%s: %v", in.name, err)
		}
		assertNothingInstalled(t, in.name, e, &rec)
	}
}

func TestInstallChecksTheConfigurationApartFromTheHelper(t *testing.T) {
	servers := []string{"https://vpn.example.org"}
	for _, in := range installs {
		var rec recorder
		e, _ := rec.env(t)
		src := writeApp(t, t.TempDir())
		cfg := helperConfig(t, e, servers)

		// A configuration that was changed.
		other := filepath.Join(t.TempDir(), configName)
		if err := os.WriteFile(other, ConfigFile([]string{"https://evil.example.org"}), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := in.run(e, src, other); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: a changed helper.json: %v", in.name, err)
		}
		assertNothingInstalled(t, in.name, e, &rec)

		// A pinned configuration that is not there.
		if err := in.run(e, src, filepath.Join(t.TempDir(), "none.json")); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: a missing helper.json: %v", in.name, err)
		}
		if err := in.run(e, src, ""); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: no helper.json path: %v", in.name, err)
		}
		assertNothingInstalled(t, in.name, e, &rec)

		// A configuration nobody pinned.
		e.Pin.Config = ""
		if err := in.run(e, src, cfg); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: an unpinned helper.json: %v", in.name, err)
		}
		assertNothingInstalled(t, in.name, e, &rec)

		// The pinned one is installed, and its servers are the ones written.
		e.Pin.Config = hexSum(string(ConfigFile(servers)))
		if err := in.run(e, src, cfg); err != nil {
			t.Fatalf("%s: the pinned helper.json: %v", in.name, err)
		}
		b, err := os.ReadFile(e.Paths.Config())
		if err != nil || !strings.Contains(string(b), servers[0]) {
			t.Errorf("%s: config %q, %v", in.name, b, err)
		}
	}
}

// What root installs is what was copied into its private folder and hashed
// there: replacing the originals once they were copied changes nothing.
func TestASwapAfterStagingHasNoEffect(t *testing.T) {
	servers := []string{"https://vpn.example.org"}
	for _, in := range installs {
		var rec recorder
		e, _ := rec.env(t)
		src := writeApp(t, t.TempDir())
		cfg := helperConfig(t, e, servers)
		srcHelper := filepath.Join(src, "Contents", "MacOS", helperName)
		swapped := map[string]bool{}
		fault = func(op, path string) error {
			switch {
			case op == "pin.open" && strings.HasPrefix(path, e.Paths.Staging()):
				// The helper is staged: replace the original.
				swapped["helper"] = true
				return os.WriteFile(srcHelper, []byte("evil"), 0o755)
			case op == "read.open" && strings.HasPrefix(path, e.Paths.Staging()):
				// The configuration is staged: replace the original.
				swapped["config"] = true
				return os.WriteFile(cfg, ConfigFile([]string{"https://evil.example.org"}), 0o644)
			}
			return nil
		}
		err := in.run(e, src, cfg)
		fault = nil
		if err != nil {
			t.Errorf("%s: %v", in.name, err)
		}
		if !swapped["helper"] || !swapped["config"] {
			t.Errorf("%s: the swaps did not happen: %v", in.name, swapped)
		}
		if b, err := os.ReadFile(e.Paths.Helper()); err != nil || string(b) != testHelper {
			t.Errorf("%s: the installed helper is %q, %v", in.name, b, err)
		}
		if b, err := os.ReadFile(e.Paths.Config()); err != nil || strings.Contains(string(b), "evil") || !strings.Contains(string(b), servers[0]) {
			t.Errorf("%s: the installed configuration is %q, %v", in.name, b, err)
		}
	}
}

func TestVerifyStagedReportsWhatCannotBeRead(t *testing.T) {
	for _, op := range []string{"pin.open", "pin.read", "stage.open", "read.open"} {
		var rec recorder
		e, _ := rec.env(t)
		src := writeApp(t, t.TempDir())
		cfg := helperConfig(t, e, []string{"https://vpn.example.org"})
		fault = func(o, path string) error {
			if o == op {
				return errInjected
			}
			return nil
		}
		err := e.InstallHelper(src, cfg)
		fault = nil
		if !errors.Is(err, errInjected) {
			t.Errorf("%s: %v", op, err)
		}
		assertNothingInstalled(t, op, e, &rec)
	}
}

func installedApp(t *testing.T, e *Env, marker string) {
	t.Helper()
	p := filepath.Join(e.Paths.App(), "Contents", "marker")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
}

func marker(e *Env) string {
	b, err := os.ReadFile(filepath.Join(e.Paths.App(), "Contents", "marker"))
	if err != nil {
		return ""
	}
	return string(b)
}

// exdevFrom makes a rename out of dir cross a volume; the others are real.
func exdevFrom(t *testing.T, dir string) {
	t.Helper()
	old := osRename
	osRename = func(from, to string) error {
		if strings.HasPrefix(from, dir) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
		}
		return old(from, to)
	}
	t.Cleanup(func() { osRename = old })
}

// With a staging folder on another volume, the new app is copied beside the old
// one and the old one is removed only after that copy succeeded.
func TestEXDEVKeepsTheOldAppUntilTheCopyIsDone(t *testing.T) {
	// A copy that fails: the old app is still there, and no side copy.
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	installedApp(t, e, "old")
	exdevFrom(t, e.Paths.Staging())
	fault = func(op, path string) error {
		if op == "copy.mkdir" && strings.Contains(path, ".installing") {
			return errInjected
		}
		return nil
	}
	err := e.Install(src, "")
	fault = nil
	if !errors.Is(err, errInjected) {
		t.Fatalf("%v", err)
	}
	if got := marker(e); got != "old" {
		t.Errorf("a failed copy cost the installed app: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(e.Paths.App()), "."+AppName+".installing")); err == nil {
		t.Error("the side copy was left")
	}

	// A copy that works: the old app is intact while it is made, then replaced.
	seen := ""
	fault = func(op, path string) error {
		if op == "copy.mkdir" && strings.Contains(path, ".installing") && seen == "" {
			seen = marker(e)
		}
		return nil
	}
	err = e.Install(src, "")
	fault = nil
	if err != nil {
		t.Fatal(err)
	}
	if seen != "old" {
		t.Errorf("the old app was gone when the copy began: %q", seen)
	}
	if got := marker(e); got != "" {
		t.Errorf("the old app was kept: %q", got)
	}
	if _, err := os.Stat(filepath.Join(e.Paths.App(), "Contents", "MacOS", helperName)); err != nil {
		t.Error(err)
	}
}

// A rename error that is not a volume change is the error, and the old app is
// not touched.
func TestAPlainRenameErrorKeepsTheOldApp(t *testing.T) {
	var rec recorder
	e, _ := rec.env(t)
	src := writeApp(t, t.TempDir())
	installedApp(t, e, "old")
	old := osRename
	osRename = func(from, to string) error {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EACCES}
	}
	defer func() { osRename = old }()
	if err := e.Install(src, ""); !errors.Is(err, syscall.EACCES) {
		t.Errorf("%v", err)
	}
	if got := marker(e); got != "old" {
		t.Errorf("the installed app: %q", got)
	}
}
