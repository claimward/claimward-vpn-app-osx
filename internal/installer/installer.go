// SPDX-License-Identifier: BSD-3-Clause

// Package installer is what the Claimward installer does as root: copy
// Claimward.app into /Applications, put the helper in
// /Library/PrivilegedHelperTools, write its configuration and its
// LaunchDaemon, and load it (the same layout as scripts/install-helper.sh).
//
// It runs from a process the system started as root (the installer re-executes
// itself through Authorization Services), so everything it is given is
// distrusted: the only argument it accepts is the action, every destination is
// a constant, and the source is not an argument at all but derived from where
// the installer itself runs (SourceApp). Everything that touches the system
// goes through Env, so the tests run on a temporary root without privileges.
package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/claimward/claimward-vpn-client/pkg/secureurl"
)

// The system's own locations, as scripts/install-helper.sh uses them.
const (
	Label       = "com.claimward.helper"
	AppName     = "Claimward.app"
	appDir      = "/Applications"
	helperDir   = "/Library/PrivilegedHelperTools"
	helperName  = "claimward-helper"
	daemonDir   = "/Library/LaunchDaemons"
	configDir   = "/Library/Application Support/Claimward"
	configName  = "helper.json"
	socketPath  = "/var/run/claimward-helper.sock"
	launchctl   = "/bin/launchctl"
	appExecName = "claimward-app"
	maxConfig   = 64 << 10
)

// The bounds on the source tree; variables so that the tests can lower them.
var (
	maxFiles     = 10000
	maxTreeBytes = int64(1 << 30)
)

// The actions the privileged mode accepts, and its answers on stdout.
const (
	ActionInstall = "--privileged-install"
	// ActionInstallHelper is ActionInstall without the app, which the person
	// has put in a folder of their own. No path crosses the privilege
	// boundary: root never writes into a folder the person controls.
	ActionInstallHelper = "--privileged-install-helper"
	ActionUninstall     = "--privileged-uninstall"
	// ActionUninstallHelper is ActionUninstall that leaves /Applications alone.
	ActionUninstallHelper = "--privileged-uninstall-helper"
	// OK ends a successful run's output; a failed run ends with a line that
	// starts with ErrorPrefix. The tool's exit status does not reach the
	// caller (Authorization Services does not return it), so this is how the
	// outcome travels.
	OK          = "OK"
	ErrorPrefix = "ERROR "
	StepPrefix  = "STEP "
)

// Paths places the installer's destinations under Root, which is "" for the
// real system and a temporary directory in the tests.
type Paths struct{ Root string }

func (p Paths) at(s string) string { return filepath.Join(p.Root, s) }

// App is where Claimward.app goes.
func (p Paths) App() string { return p.at(filepath.Join(appDir, AppName)) }

// Staging is the directory, 0700 root, where the app is copied before it is
// installed: no one else can reach what root installs from.
func (p Paths) Staging() string { return p.at(filepath.Join(configDir, ".staging")) }

// Helper is where the daemon runs the helper from.
func (p Paths) Helper() string { return p.at(filepath.Join(helperDir, helperName)) }

// Plist is the LaunchDaemon's property list.
func (p Paths) Plist() string { return p.at(filepath.Join(daemonDir, Label+".plist")) }

// Config is the helper's configuration file.
func (p Paths) Config() string { return p.at(filepath.Join(configDir, configName)) }

// Socket is the helper's socket.
func (p Paths) Socket() string { return p.at(socketPath) }

// Env is what the installer needs from the system.
type Env struct {
	Paths Paths
	// Chown sets the owner without following a symbolic link (os.Lchown).
	Chown func(path string, uid, gid int) error
	// NoChown is set only for the copy the person's own process makes into a
	// folder of theirs: nothing is made root's there, and nothing root runs.
	NoChown bool
	// Run runs a program, by absolute path, and returns its combined output.
	Run func(prog string, args ...string) ([]byte, error)
	// Out receives the STEP lines.
	Out io.Writer
}

func (e *Env) step(format string, a ...any) {
	if e.Out != nil {
		fmt.Fprintf(e.Out, StepPrefix+format+"\n", a...)
	}
}

// SourceApp is the Claimward.app to install: the one beside the installer's
// own bundle, derived from exe (the installer's executable), never from an
// argument. exe must be <dir>/<Name>.app/Contents/MacOS/<file>.
func SourceApp(exe string) (string, error) {
	if !filepath.IsAbs(exe) || filepath.Clean(exe) != exe {
		return "", fmt.Errorf("installer: executable %q is not a clean absolute path", exe)
	}
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	bundle := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") || filepath.Base(bundle) == ".app" {
		return "", fmt.Errorf("installer: %q is not inside an application bundle", exe)
	}
	if strings.Contains(exe, "/AppTranslocation/") {
		return "", ErrTranslocated
	}
	return filepath.Join(filepath.Dir(bundle), AppName), nil
}

// ErrTranslocated is an installer that Gatekeeper moved to a randomized
// read-only path (App Translocation) when it was opened from a quarantined
// download: Claimward.app is not beside it there.
var ErrTranslocated = errors.New("installer: macOS runs this installer from a temporary copy, where Claimward.app is not beside it: open the Claimward disk image and run the installer from it without moving it")

// BundledServers reads the optional server list the installer was built with,
// Contents/Resources/helper.json of its own bundle, and checks every address.
func BundledServers(exe string) ([]string, error) {
	path := filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", configName)
	b, err := readSmall(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseServers(b)
}

// ParseServers parses {"servers": [...]} and checks every address as the
// helper will.
func ParseServers(b []byte) ([]string, error) {
	var c struct {
		Servers []string `json:"servers"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("installer: servers: %w", err)
	}
	for _, s := range c.Servers {
		if err := secureurl.Check(s); err != nil {
			return nil, fmt.Errorf("installer: server %q: %w", s, err)
		}
	}
	return c.Servers, nil
}

func readSmall(path string) ([]byte, error) {
	f, err := openFile("read.open", path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxConfig {
		return nil, fmt.Errorf("installer: %s is larger than %d bytes", path, maxConfig)
	}
	return b, nil
}

// ValidateApp refuses a source that is not a plain Claimward.app: a symbolic
// link, a device or a socket anywhere in it, too many files or too many bytes,
// or no app and helper executable.
func ValidateApp(src string) error {
	if fi, err := lstat("app.lstat", src); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("installer: %s is not a directory", src)
	}
	for _, rel := range []string{"Contents/Info.plist", "Contents/MacOS/" + appExecName, "Contents/MacOS/" + helperName} {
		fi, err := lstat("app.lstat.part", filepath.Join(src, rel))
		if err != nil {
			return fmt.Errorf("installer: %s lacks %s: %w", src, rel, err)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("installer: %s/%s is not a regular file", src, rel)
		}
	}
	files, total := 0, int64(0)
	return walkDir("app.walk", src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fi, err := entryInfo("app.info", d)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("installer: %s is not a regular file or directory", path)
		}
		files++
		total += fi.Size()
		if files > maxFiles || total > maxTreeBytes {
			return fmt.Errorf("installer: %s is too large to be Claimward.app", src)
		}
		return nil
	})
}

// own makes path root:wheel, except in the unprivileged copy (NoChown), whose
// files stay the user's own.
func (e *Env) own(path string) error {
	if e.NoChown {
		return nil
	}
	return e.Chown(path, 0, 0)
}

// writeFile replaces dst atomically with content, root:wheel, mode.
func (e *Env) writeFile(dst string, content []byte, mode fs.FileMode) error {
	if err := e.mkdir(filepath.Dir(dst)); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := removeAll("write.remove", tmp); err != nil {
		return err
	}
	f, err := openFile("write.open", tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := writeTo("write.write", f, content); err != nil {
		f.Close()
		return err
	}
	if err := closeFile("write.close", f); err != nil {
		return err
	}
	if err := chmod("write.chmod", tmp, mode); err != nil {
		return err
	}
	if err := e.Chown(tmp, 0, 0); err != nil {
		return err
	}
	return rename("write.rename", tmp, dst)
}

// mkdir makes dir, 0755 root:wheel, when it is missing.
func (e *Env) mkdir(dir string) error {
	if _, err := lstat("mkdir.probe", dir); err == nil {
		return nil
	}
	if err := mkdirAll("mkdir.all", dir, 0o755); err != nil {
		return err
	}
	return e.Chown(dir, 0, 0)
}

// Plist is the LaunchDaemon's property list: the helper, at boot, kept alive.
func Plist(helperPath string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>` + Label + `</string>

    <key>ProgramArguments</key>
    <array>
        <string>` + helperPath + `</string>
    </array>

    <!-- Start at boot and keep the helper alive. -->
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>

    <key>StandardOutPath</key>
    <string>/var/log/claimward-helper.log</string>
    <key>StandardErrorPath</key>
    <string>/var/log/claimward-helper.log</string>
</dict>
</plist>
`)
}

// ConfigFile is the helper's first configuration: the servers it approves in
// advance (possibly none: the person approves one with the system's dialog).
func ConfigFile(servers []string) []byte {
	if servers == nil {
		servers = []string{}
	}
	// A list of strings always marshals: there is no error to report.
	b, _ := json.MarshalIndent(struct {
		Servers []string `json:"servers"`
	}{servers}, "", "  ")
	return b
}

// bootout stops and unloads the daemon; it is not an error that it was not
// loaded.
func (e *Env) bootout() {
	_, _ = e.Run(launchctl, "bootout", "system/"+Label)
}

// Install puts Claimward.app, the helper, its configuration and its daemon in
// place and loads it. It is safe to run again: an upgrade stops the daemon,
// replaces the files and starts it, and keeps an existing configuration.
//
// Nothing is stopped before the source has been refused or copied into a
// directory only root can reach, and the app and the helper are installed from
// that private copy; a failure after the daemon was stopped starts the one that
// was there again.
func (e *Env) Install(src string, servers []string) error {
	if err := e.checkSource(src); err != nil {
		return err
	}
	e.step("Copying %s", AppName)
	staged, err := e.stageApp(src)
	if err != nil {
		return err
	}
	defer e.unstage()
	e.step("Stopping the helper")
	e.bootout()
	if err := e.installFiles(filepath.Join(staged, "Contents", "MacOS", helperName), servers); err != nil {
		return e.restart(err)
	}
	e.step("Installing %s in %s", AppName, appDir)
	if err := e.publishApp(staged, e.Paths.App()); err != nil {
		return e.restart(err)
	}
	return e.startDaemon()
}

// InstallHelper is Install without the app: for a person who put Claimward.app
// in a folder of their own. The helper is copied to its root-owned place from
// the validated source and never runs from the person's folder, wherever the
// app went.
func (e *Env) InstallHelper(src string, servers []string) error {
	if err := e.checkSource(src); err != nil {
		return err
	}
	e.step("Stopping the helper")
	e.bootout()
	if err := e.installFiles(filepath.Join(src, "Contents", "MacOS", helperName), servers); err != nil {
		return e.restart(err)
	}
	return e.startDaemon()
}

// checkSource accepts a source that is a plain Claimward.app and that only
// root could have changed.
func (e *Env) checkSource(src string) error {
	if err := ValidateApp(src); err != nil {
		return err
	}
	return trustSource(src)
}

// stageApp copies src into a directory that only root can enter, and returns
// the copy: root installs from it, never again from src, and never from a path
// in /Applications that an administrator without the password could replace.
func (e *Env) stageApp(src string) (string, error) {
	if err := e.mkdir(filepath.Dir(e.Paths.Staging())); err != nil {
		return "", err
	}
	dir := e.Paths.Staging()
	if err := removeAll("stage.remove", dir); err != nil {
		return "", err
	}
	if err := mkdir("stage.mkdir", dir, 0o700); err != nil {
		return "", err
	}
	if err := chmod("stage.chmod", dir, 0o700); err != nil {
		return "", err
	}
	if err := e.Chown(dir, 0, 0); err != nil {
		return "", err
	}
	staged := filepath.Join(dir, AppName)
	if err := e.copyTree(src, staged); err != nil {
		e.unstage()
		return "", err
	}
	return staged, nil
}

// unstage removes the private directory, whatever is left in it.
func (e *Env) unstage() { _ = os.RemoveAll(e.Paths.Staging()) }

// publishApp moves the staged copy to app, replacing what was there. The
// private directory and /Applications are on the same volume on a Mac; if a
// rename still cannot cross (EXDEV) the app is copied, from the staged copy
// that is root's, beside its destination and renamed there.
func (e *Env) publishApp(staged, app string) error {
	if err := e.mkdir(filepath.Dir(app)); err != nil {
		return err
	}
	if err := removeAll("publish.remove", app); err != nil {
		return err
	}
	err := rename("publish.rename", staged, app)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	side := filepath.Join(filepath.Dir(app), "."+AppName+".installing")
	if err := removeAll("publish.remove.side", side); err != nil {
		return err
	}
	if err := e.copyTree(staged, side); err != nil {
		_ = os.RemoveAll(side)
		return err
	}
	return rename("publish.rename.side", side, app)
}

// restart starts the daemon that was running before a failed upgrade, on its
// existing plist (best effort), and returns err.
func (e *Env) restart(err error) error {
	e.step("Restarting the previous helper")
	_ = e.startDaemon()
	return err
}

// placeApp copies src to app, in a folder of the person's, through a staging
// directory beside it, replacing what was there. It runs as the person.
func (e *Env) placeApp(src, app string) error {
	staging := filepath.Join(filepath.Dir(app), "."+AppName+".installing")
	if err := removeAll("place.remove.staging", staging); err != nil {
		return err
	}
	if err := e.copyTree(src, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := removeAll("place.remove.app", app); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	return rename("place.rename", staging, app)
}

// installFiles puts the helper binary, its configuration and its LaunchDaemon
// in their root-owned places.
func (e *Env) installFiles(helperSrc string, servers []string) error {
	e.step("Installing the helper")
	if err := e.mkdir(filepath.Dir(e.Paths.Helper())); err != nil {
		return err
	}
	if err := e.replaceFile(helperSrc, e.Paths.Helper(), 0o755); err != nil {
		return err
	}

	e.step("Writing the helper's configuration")
	if _, err := lstat("config.lstat", e.Paths.Config()); errors.Is(err, fs.ErrNotExist) {
		if err := e.writeFile(e.Paths.Config(), append(ConfigFile(servers), '\n'), 0o644); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	e.step("Installing the LaunchDaemon")
	// The plist names the real location, whatever Root is.
	if err := e.writeFile(e.Paths.Plist(), Plist(filepath.Join(helperDir, helperName)), 0o644); err != nil {
		return err
	}

	return nil
}

// startDaemon loads the LaunchDaemon and enables it.
func (e *Env) startDaemon() error {
	e.step("Starting the helper")
	for _, args := range [][]string{{"bootstrap", "system", e.Paths.Plist()}, {"enable", "system/" + Label}} {
		if out, err := e.Run(launchctl, args...); err != nil {
			return fmt.Errorf("installer: launchctl %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// replaceFile copies src over dst through a temporary file.
func (e *Env) replaceFile(src, dst string, mode fs.FileMode) error {
	tmp := dst + ".tmp"
	if err := removeAll("replace.remove", tmp); err != nil {
		return err
	}
	if err := e.copyFile(src, tmp, mode); err != nil {
		return err
	}
	return rename("replace.rename", tmp, dst)
}

// Uninstall stops the daemon and removes it, the helper, the socket and the
// app in /Applications. The configuration and the approved servers stay: they
// are the administrator's.
func (e *Env) Uninstall() error {
	return e.remove(e.Paths.Plist(), e.Paths.Helper(), e.Paths.Socket(), e.Paths.App())
}

// UninstallHelper is Uninstall without the app in /Applications: for an app
// that was installed in a folder of the person's, where /Applications may hold
// another installation, which is left alone.
func (e *Env) UninstallHelper() error {
	return e.remove(e.Paths.Plist(), e.Paths.Helper(), e.Paths.Socket())
}

func (e *Env) remove(paths ...string) error {
	e.step("Stopping the helper")
	e.bootout()
	e.step("Removing the files")
	for _, p := range paths {
		if err := removeAll("uninstall.remove", p); err != nil {
			return err
		}
	}
	return nil
}

// RunPrivileged is the privileged mode: args is os.Args[1:], exe the
// installer's executable, euid the effective user. It accepts exactly one
// argument, an action; it writes STEP lines and ends with OK or an ERROR line,
// and returns the process's exit status.
func RunPrivileged(args []string, exe string, euid int, e *Env) int {
	err := runPrivileged(args, exe, euid, e)
	if err != nil {
		fmt.Fprintln(e.Out, ErrorPrefix+oneLine(err.Error()))
		return 1
	}
	fmt.Fprintln(e.Out, OK)
	return 0
}

func runPrivileged(args []string, exe string, euid int, e *Env) error {
	if euid != 0 {
		return errors.New("the privileged mode runs as root only")
	}
	if len(args) != 1 {
		return fmt.Errorf("expected one argument, got %d", len(args))
	}
	switch args[0] {
	case ActionInstall, ActionInstallHelper:
		src, err := SourceApp(exe)
		if err != nil {
			return err
		}
		servers, err := BundledServers(exe)
		if err != nil {
			return err
		}
		if args[0] == ActionInstallHelper {
			return e.InstallHelper(src, servers)
		}
		return e.Install(src, servers)
	case ActionUninstall:
		return e.Uninstall()
	case ActionUninstallHelper:
		return e.UninstallHelper()
	}
	return fmt.Errorf("unknown action %q", args[0])
}

func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
}

// Outcome reads the privileged mode's output to its end: the steps it
// reported, and nil only if it ended with OK. A tool that was killed, or whose
// output was cut short, is an error: no news is not good news.
func Outcome(r io.Reader) (steps []string, err error) {
	b, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return nil, err
	}
	var last string
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, StepPrefix):
			steps = append(steps, strings.TrimPrefix(line, StepPrefix))
		case line != "":
			last = line
		}
	}
	switch {
	case last == OK:
		return steps, nil
	case strings.HasPrefix(last, ErrorPrefix):
		return steps, errors.New(strings.TrimPrefix(last, ErrorPrefix))
	}
	return steps, errors.New("the installer's privileged part ended without an answer")
}
