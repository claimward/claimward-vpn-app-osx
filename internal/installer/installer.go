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

	"github.com/claimward/claimward-vpn-client/pkg/hproto"
	"github.com/claimward/claimward-vpn-client/pkg/secureurl"
)

// The system's own locations, as scripts/install-helper.sh uses them.
const (
	Label      = "com.claimward.helper"
	AppName    = "Claimward.app"
	appDir     = "/Applications"
	helperDir  = "/Library/PrivilegedHelperTools"
	helperName = "claimward-helper"
	daemonDir  = "/Library/LaunchDaemons"
	configDir  = "/Library/Application Support/Claimward"
	configName = "helper.json"
	socketPath = hproto.DefaultSocketPath
	// legacySocket is where a helper up to client v0.12.3 put its socket.
	legacySocket = "/var/run/claimward-helper.sock"
	launchctl    = "/bin/launchctl"
	appExecName  = "claimward-app"
	maxConfig    = 64 << 10
)

// socketDir is the client's managed socket directory: empty off macOS. A
// constant, so that no `-ldflags -X` can repoint what root removes.
const socketDir = hproto.ManagedSocketDir

// managedSocketDir is what SocketDir reads. A func variable, which a linker flag
// cannot rewrite (it only sets string variables), so that a test can take the
// path of a platform without a managed directory.
var managedSocketDir = func() string { return socketDir }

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

// SocketDir is the directory the helper creates for its socket (root:wheel
// 0755 on macOS). Off macOS the socket sits in /var/run, which is not ours, and
// SocketDir is "".
func (p Paths) SocketDir() string {
	dir := managedSocketDir()
	if dir == "" {
		return ""
	}
	return p.at(dir)
}

// Env is what the installer needs from the system.
type Env struct {
	Paths Paths
	// Pin is what root installs: the helper, and the helper.json, whose digests
	// were built into the installer. Nothing else is installed.
	Pin Pin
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
	dir := filepath.Dir(bundle)
	if strings.Contains(exe, "/AppTranslocation/") {
		// Gatekeeper runs a quarantined, unsigned app from a randomized
		// read-only mount of itself, where Claimward.app is not beside it:
		// ask the system where the bundle came from. Nothing about that
		// answer is trusted: what is installed is the helper whose digest the
		// installer was built with, wherever the app is found.
		var err error
		if dir, err = originalDir(bundle); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, AppName), nil
}

// mountSource is what the volume of a bundle was mounted from; a test
// replaces it. A translocated bundle is a mount of the original one.
var mountSource = bundleMountedFrom

// ErrTranslocated is an installer run from a translocated path whose original
// location could not be found.
var ErrTranslocated = errors.New("installer: macOS runs this installer from a temporary copy and its original location is not known: right-click the installer in the Finder and choose Open, or run it from the mounted Claimward disk image")

// originalDir is the folder a translocated bundle was opened from.
func originalDir(bundle string) (string, error) {
	from, err := mountSource(bundle)
	if err != nil {
		return "", fmt.Errorf("%w (%v)", ErrTranslocated, err)
	}
	if !filepath.IsAbs(from) || filepath.Clean(from) != from || strings.Contains(from, "/AppTranslocation/") {
		return "", fmt.Errorf("%w (mounted from %q)", ErrTranslocated, from)
	}
	if filepath.Base(from) == filepath.Base(bundle) {
		return filepath.Dir(from), nil
	}
	return from, nil
}

// ConfigPath is the Resources/helper.json of the installer's own bundle, which
// may not exist: it is copied and checked against the pin, never read as is.
func ConfigPath(exe string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", configName)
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
func (e *Env) Install(src, cfg string) error {
	if err := ValidateApp(src); err != nil {
		return err
	}
	// Whatever happens, the private directory does not outlive the call.
	defer e.unstage()
	dir, err := e.newStaging()
	if err != nil {
		return err
	}
	e.step("Copying %s", AppName)
	staged := filepath.Join(dir, AppName)
	if err := e.copyTree(src, staged); err != nil {
		return err
	}
	e.step("Verifying the helper")
	helper := filepath.Join(staged, "Contents", "MacOS", helperName)
	servers, err := e.verifyStaged(dir, helper, cfg)
	if err != nil {
		return err
	}
	e.step("Stopping the helper")
	e.bootout()
	if err := e.installFiles(helper, servers); err != nil {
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
func (e *Env) InstallHelper(src, cfg string) error {
	if err := ValidateApp(src); err != nil {
		return err
	}
	defer e.unstage()
	dir, err := e.newStaging()
	if err != nil {
		return err
	}
	e.step("Copying the helper")
	helper := filepath.Join(dir, helperName)
	if err := e.stageFile(filepath.Join(src, "Contents", "MacOS", helperName), helper, 0o755, maxTreeBytes); err != nil {
		return err
	}
	e.step("Verifying the helper")
	servers, err := e.verifyStaged(dir, helper, cfg)
	if err != nil {
		return err
	}
	e.step("Stopping the helper")
	e.bootout()
	if err := e.installFiles(helper, servers); err != nil {
		return e.restart(err)
	}
	return e.startDaemon()
}

// unstage removes the private directory, whatever is left in it.
func (e *Env) unstage() { _ = os.RemoveAll(e.Paths.Staging()) }

// publishApp moves the staged copy to app, replacing what was there. The
// complete new app is first put beside the old one, by a rename (the private
// directory and /Applications are on the same volume on a Mac) or, if that
// cannot cross (EXDEV), by a copy from the staged copy that is root's; only
// then is the old app removed and the new one renamed over it. A failure
// before that leaves the installed app as it was.
func (e *Env) publishApp(staged, app string) error {
	if err := e.mkdir(filepath.Dir(app)); err != nil {
		return err
	}
	side := filepath.Join(filepath.Dir(app), "."+AppName+".installing")
	if err := removeAll("publish.remove.side", side); err != nil {
		return err
	}
	if err := rename("publish.rename", staged, side); errors.Is(err, syscall.EXDEV) {
		if err := e.copyTree(staged, side); err != nil {
			_ = os.RemoveAll(side)
			return err
		}
	} else if err != nil {
		return err
	}
	if err := removeAll("publish.remove", app); err != nil {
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
	return e.remove(e.Paths.Plist(), e.Paths.Helper(), e.Paths.App())
}

// UninstallHelper is Uninstall without the app in /Applications: for an app
// that was installed in a folder of the person's, where /Applications may hold
// another installation, which is left alone.
func (e *Env) UninstallHelper() error {
	return e.remove(e.Paths.Plist(), e.Paths.Helper())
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
	if err := e.removeSocketFile(e.Paths.at(legacySocket)); err != nil {
		return err
	}
	return e.removeSocketDir()
}

// rootUID must own the socket directory.
const rootUID = 0

// ownerOf is the uid that owns what fi describes; a test swaps it, since a test
// cannot make a directory that root owns.
var ownerOf = func(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// socketDirMode is what the helper refuses in the socket directory's mode: it
// must not be writable by group or others (client pkg/helper/socketdir_unix.go).
const socketDirMode = 0o022

// removeSocketFile removes p only if it is a socket, with os.Remove (never
// recursive); absent is fine, anything else is left alone and logged.
func (e *Env) removeSocketFile(p string) error {
	fi, err := lstat("uninstall.lstat", p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSocket == 0 {
		e.step("%s", "Leaving "+p+": not a socket")
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// removeSocketDir removes the helper's socket and its directory. The directory
// is checked FIRST: a real directory (not a symbolic link, whose target is
// someone else's), owned by root. Only then is the socket inside removed, with
// os.Remove, and the directory with os.Remove: never a recursive removal. A
// directory that is not empty, or that fails a check, is left in place.
func (e *Env) removeSocketDir() error {
	// Off macOS SocketDir is "": Lstat("") is ENOENT, so nothing is touched
	// (TestNoManagedSocketDir asserts it).
	dir := e.Paths.SocketDir()
	fi, err := lstat("uninstall.lstat", dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		e.step("%s", "Leaving "+dir+": not a plain directory")
		return nil
	}
	if uid, ok := ownerOf(fi); !ok || uid != rootUID {
		e.step("%s", "Leaving "+dir+": not owned by root")
		return nil
	}
	if fi.Mode().Perm()&socketDirMode != 0 {
		e.step("%s", "Leaving "+dir+": writable by group or others")
		return nil
	}
	if err := e.removeSocketFile(filepath.Join(dir, "helper.sock")); err != nil {
		return err
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.step("%s", "Leaving "+dir+": "+err.Error())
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
		if args[0] == ActionInstallHelper {
			return e.InstallHelper(src, ConfigPath(exe))
		}
		return e.Install(src, ConfigPath(exe))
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
