// SPDX-License-Identifier: BSD-3-Clause

//go:build e2e

// Package e2e runs the macOS installer end to end inside a throwaway Tart
// macOS VM (it installs a root LaunchDaemon, so never on the host).
//
// Run with `task e2e:installer` (builds the DMG first). Environment:
//
//	E2E_DMG             DMG to test (default ../dist/Claimward-Installer.dmg);
//	                    its build stamp <DMG>.head is required, as for the default
//	E2E_LOGDIR          where binaries and the VM console log go
package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claimward/claimward-vpn-app-osx/internal/pinflags"
	"github.com/claimward/claimward-vpn-app-osx/internal/worktree"
)

// pinnedImage is the Tart image, by digest (never a moving tag).
const pinnedImage = "ghcr.io/cirruslabs/macos-tahoe-base@sha256:65c3133a633fda8753cf1f71f2d55727792d534a2125b0032466563dcc8e58fd"

const (
	gw       = "/private/tmp/e2e"
	gmnt     = gw + "/dmg"
	guestExe = gmnt + "/Claimward Installer.app/Contents/MacOS/claimward-installer"
	helper   = "/Library/PrivilegedHelperTools/claimward-helper"
	plist    = "/Library/LaunchDaemons/com.claimward.helper.plist"
	sockdir  = "/var/db/claimward-helper" // the client's hproto.ManagedSocketDir on macOS
	sock     = sockdir + "/helper.sock"
	svc      = "system/com.claimward.helper"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	d, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// privateCopy reads src once, writes exactly those bytes to a file in dir
// (created 0700) and returns that path and the sha256 of the bytes written.
func privateCopy(src, dir string) (path, sum string, err error) {
	b, err := os.ReadFile(src)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	path = filepath.Join(dir, "in.dmg")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", "", err
	}
	s := sha256.Sum256(b)
	return path, hex.EncodeToString(s[:]), nil
}

// pinFromDMG mounts dmg read-only, with no Finder window, at mnt (a durable
// directory under the log directory), reads the helper.pin of the installer it
// carries, and detaches. from names where the pin was read.
func pinFromDMG(t *testing.T, dmg, mnt string) (pin []byte, from string, err error) {
	t.Helper()
	if err := os.MkdirAll(mnt, 0o755); err != nil {
		return nil, "", err
	}
	if x := host(t, mnt, 5*time.Minute, nil, "hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mnt, dmg); !x.ok() {
		_ = os.Remove(mnt) // nothing is mounted: do not leave the empty directory
		return nil, "", fmt.Errorf("hdiutil attach: %s", x)
	}
	defer func() {
		if x := host(t, mnt, time.Minute, nil, "hdiutil", "detach", mnt); !x.ok() {
			if y := host(t, mnt, time.Minute, nil, "hdiutil", "detach", "-force", mnt); !y.ok() && err == nil {
				err = fmt.Errorf("hdiutil detach %s: %s", mnt, y)
			}
		}
		// An empty mount point left behind is clutter; os.Remove refuses a
		// directory that is still a mounted volume's root with content.
		_ = os.Remove(mnt)
	}()
	b, rerr := pinflags.ReadFileIn(mnt, "Claimward Installer.app", "Contents", "Resources", "helper.pin")
	if rerr != nil {
		return nil, "", rerr
	}
	return b, "the DMG under test, " + dmg + " (mounted read-only at " + mnt + ": Claimward Installer.app/Contents/Resources/helper.pin)", nil
}

func TestInstallerE2E(t *testing.T) {
	root := repoRoot(t)
	r := &report{t: t}
	defer r.summary()
	// --- inputs -----------------------------------------------------------
	defaultDMG := filepath.Join(root, "dist", "Claimward-Installer.dmg")
	dmg := os.Getenv("E2E_DMG")
	dmgFrom := dmgSource(dmg, defaultDMG)
	if dmg == "" {
		dmg = defaultDMG
	}
	if _, err := os.Stat(dmg); err != nil {
		r.fatalf("DMG %s missing (%v): run `task dmg:installer`", dmg, err)
	}
	logdir := resolveLogDir(root, os.Getenv("E2E_LOGDIR"))
	if err := os.MkdirAll(logdir, 0o755); err != nil {
		r.fatalf("create log dir %s: %v", logdir, err)
	}
	stamp := time.Now().Format("20060102-150405")

	// The same scrubbed git (no inherited GIT_* variables, no fsmonitor) as the
	// worktree check, so the logged HEAD is the one of the directory under test.
	gitHere := func(args ...string) (string, int, error) { return worktree.Run(root, args...) }
	headOut, headCode, headErr := gitHere("rev-parse", "HEAD")
	if headErr != nil || headCode != 0 {
		r.fatalf("git rev-parse HEAD in %s: exit %d, %v", root, headCode, headErr)
	}
	tv := host(t, root, time.Minute, nil, "tart", "--version")
	r.logf("git HEAD: %s", strings.TrimSpace(headOut))
	wt, wtErr := worktree.Check(root, gitHere)
	r.logf("worktree: %s", worktreeState(wt, wtErr))
	r.logf("DMG source: %s", dmgFrom)
	r.logf("tart: %s", strings.TrimSpace(tv.out))
	r.logf("image: %s", pinnedImage)
	// The DMG is read once into a private directory (mode 0700, under the
	// durable log directory) and every later step (digest, mount, guest copy)
	// uses that copy only, so a file replaced in place after the digest was
	// taken is never the one mounted.
	origDMG := dmg
	dmg, hostSum, err := privateCopy(origDMG, filepath.Join(logdir, "dmg-"+stamp))
	if err != nil {
		r.fatalf("copy the DMG %s to a private directory: %v", origDMG, err)
	}
	r.logf("DMG: %s (private copy %s) sha256=%s", origDMG, dmg, hostSum)
	// The build stamp sits next to the DMG that was named, default or override:
	// an override is held to the same digest and HEAD check before it is mounted.
	stampBytes, _ := os.ReadFile(origDMG + ".head")
	msg, built := dmgBuild(string(stampBytes), strings.TrimSpace(headOut), hostSum)
	r.logf("DMG build: %s", msg)
	if !built {
		r.fatalf("the DMG %s is not shown to be built from a clean HEAD: %s", origDMG, msg)
	}

	// pin: the same ldflags the installer binary of the DMG under test was built
	// with, read from that DMG (builds are not reproducible across machines, so a
	// pin read from the local dist/ is the wrong one for a DMG built elsewhere).
	// The private copy of the DMG is mounted only after its digest and stamp
	// were checked above (default and E2E_DMG alike), and the pin is used, or
	// even logged, only once it is exactly the flags cmd/pinldflags writes:
	// -ldflags accepts -o and -extld, so a pin from a DMG built elsewhere is
	// otherwise code execution on this host.
	pinB, pinFrom, err := pinFromDMG(t, dmg, filepath.Join(logdir, "pin-"+stamp))
	if err != nil {
		r.fatalf("read helper.pin from the DMG %s: %v", dmg, err)
	}
	pin, err := pinflags.Validate(strings.TrimSpace(string(pinB)))
	if err != nil {
		r.fatalf("the DMG %s: %v", dmg, err)
	}
	r.logf("pin source: %s", pinFrom)
	r.logf("pin ldflags: %s", pin)

	// --- host builds: GUI back-end test binary (with the pin) and the probe --
	bdir := filepath.Join(logdir, "build-"+stamp)
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		r.fatalf("create build dir: %v", err)
	}
	guiTest := filepath.Join(bdir, "gui.test")
	probe := filepath.Join(bdir, "probe")
	if x := host(t, root, 10*time.Minute, []string{"CGO_ENABLED=1"}, "go", "test", "-c", "-tags", "e2e", "-ldflags="+pin, "-o", guiTest, "./cmd/claimward-installer"); !x.ok() {
		r.fatalf("build gui.test: %s", x)
	}
	if x := host(t, root, 10*time.Minute, []string{"GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0"}, "go", "build", "-o", probe, "./e2e/probe"); !x.ok() {
		r.fatalf("build probe: %s", x)
	}

	// --- the VM -------------------------------------------------------------
	name := fmt.Sprintf("claimward-e2e-%d", time.Now().Unix())
	if x := host(t, root, 30*time.Minute, nil, "tart", "clone", pinnedImage, name); !x.ok() {
		r.fatalf("tart clone: %s", x)
	}
	var runCmd *exec.Cmd
	t.Cleanup(func() {
		host(t, root, 2*time.Minute, nil, "tart", "stop", name)
		if runCmd != nil && runCmd.Process != nil {
			done := make(chan struct{})
			go func() { _ = runCmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(60 * time.Second):
				_ = runCmd.Process.Kill()
			}
		}
		x := host(t, root, 5*time.Minute, nil, "tart", "delete", name)
		t.Logf("cleanup: tart delete %s -> %s", name, x)
	})
	console, err := os.Create(filepath.Join(logdir, name+"-console.log"))
	if err != nil {
		r.fatalf("create console log: %v", err)
	}
	defer console.Close()
	runCmd = exec.Command("tart", "run", name, "--no-graphics")
	runCmd.Stdout, runCmd.Stderr = console, console
	if err := runCmd.Start(); err != nil {
		r.fatalf("tart run: %v", err)
	}
	g := &vm{t: t, r: r, name: name}
	ready := false
	for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Second) {
		if g.shIn(nil, 20*time.Second, "true").ok() {
			ready = true
			break
		}
	}
	if !ready {
		r.fatalf("guest %s not ready within 5 minutes", name)
	}
	sw := g.sh("sw_vers; uname -m; csrutil status; spctl --status; id -un")
	r.logf("guest:\n%s", sw.out)

	// --- stage files -----------------------------------------------------------
	g.sh("rm -rf " + gw + " && mkdir -p " + gmnt)
	if x := g.put(dmg, gw+"/in.dmg", "644"); !x.ok() {
		r.fatalf("copy dmg: %s", x)
	}
	guestSum := g.sh("shasum -a 256 " + gw + "/in.dmg")
	r.check("setup: guest DMG sha256 equals host", strings.HasPrefix(guestSum.out, hostSum), guestSum.out+" host="+hostSum)
	g.put(guiTest, gw+"/gui.test", "755")
	g.put(probe, gw+"/probe", "755")
	if x := g.sh("hdiutil attach -readonly -nobrowse -noverify -mountpoint " + gmnt + " " + gw + "/in.dmg"); !x.ok() {
		r.fatalf("hdiutil attach: %s", x)
	}
	mnt := g.sh("/sbin/mount | grep ' " + gmnt + " '")
	r.check("setup: DMG mounted read-only", strings.Contains(mnt.out, "read-only"), mnt.out)

	// helpers over the guest state.
	exe := q(guestExe)
	installerRun := func(action string) res {
		return g.shIn(nil, 4*time.Minute, "sudo "+exe+" "+action)
	}
	state := func() string { return g.sh("sudo launchctl print " + svc).out }
	running := func() (bool, string) {
		out := state()
		return strings.Contains(out, "state = running") && strings.Contains(out, "pid = "), out
	}
	stat := func(p string) string {
		return strings.TrimSpace(g.sh("stat -f '%Su:%Sg %Lp' " + q(p)).out)
	}
	gone := func(paths ...string) (bool, string) {
		var b strings.Builder
		all := true
		for _, p := range paths {
			x := g.sh("test -e " + q(p) + " -o -L " + q(p))
			switch testPresence(x.code) {
			case present:
				all = false
				b.WriteString("PRESENT: " + p + "\n")
			case absent:
				b.WriteString("absent: " + p + "\n")
			default:
				all = false
				b.WriteString("UNREAD: " + p + " (test did not answer: " + x.String() + ")\n")
			}
		}
		return all, b.String()
	}
	// notLoaded is true only on launchctl's own "Could not find service".
	notLoaded := func() (bool, string) {
		lp := g.sh("sudo launchctl print " + svc)
		switch launchctlPresence(lp.code, lp.out) {
		case absent:
			return true, lp.String()
		case present:
			return false, "LOADED: " + lp.String()
		}
		return false, "UNREAD: launchctl did not answer cleanly: " + lp.String()
	}
	reset := func(why string) {
		g.sh("sudo " + exe + " --privileged-uninstall; sudo launchctl bootout " + svc + "; sudo rm -f " + helper + " " + plist + " " + sock + "; sudo rmdir " + sockdir + "; sudo rm -rf /Applications/Claimward.app " + q("/Library/Application Support/Claimward") + " $HOME/Applications; true")
		r.logf("reset guest state (%s)", why)
	}
	settle := func() { time.Sleep(14 * time.Second) } // launchd throttles a crash-looping job by 10 s
	r.logf("guest socket directory before the run: %s", strings.TrimSpace(g.sh("ls -ld "+sockdir).out))
	pre, pe := gone(helper, plist, sock, sockdir, "/Applications/Claimward.app")
	r.check("setup: guest starts with nothing installed", pre, pe)

	// --- P1 ---------------------------------------------------------------------
	x := installerRun("--privileged-install")
	r.check("P1 install as root: exit 0 and output ends OK", x.ok() && x.lastLine() == "OK", x.String())
	r.check("P1 helper binary root:wheel 755", stat(helper) == "root:wheel 755", stat(helper))
	r.check("P1 LaunchDaemon plist root:wheel 644", stat(plist) == "root:wheel 644", stat(plist))
	r.check("P1 /Applications/Claimward.app owned root:wheel", strings.HasPrefix(stat("/Applications/Claimward.app"), "root:wheel"), stat("/Applications/Claimward.app"))
	settle()
	ok, out := running()
	r.check("P1 launchctl print: service running with a pid (after 14 s settle)", ok, out)
	s := g.sh("test -S " + sock + " && ls -l " + sock)
	r.check("P1 socket "+sock+" present", s.ok(), s.String()+" ; helper log: "+g.sh("sudo tail -n 3 /var/log/claimward-helper.log").out)
	r.check("P1 socket root:admin 660 (README claim)", stat(sock) == "root:admin 660", stat(sock))
	r.check("P1 socket directory root:wheel 755 (README claim)", stat(sockdir) == "root:wheel 755", stat(sockdir))
	pr := g.sh(gw + "/probe available")
	r.check("P1 helper answers (helperclient.Available)", pr.ok(), pr.String())

	// --- P2 ---------------------------------------------------------------------
	x = installerRun("--privileged-install")
	r.check("P2 second install: exit 0 and output ends OK", x.ok() && x.lastLine() == "OK", x.String())
	settle()
	ok, out = running()
	r.check("P2 daemon still running after re-install", ok, out)
	pr = g.sh(gw + "/probe available")
	r.check("P2 helper answers after re-install (helperclient.Available)", pr.ok(), pr.String())

	// --- P3 ---------------------------------------------------------------------
	reset("before P3")
	w := g.sh("sudo security authorizationdb write system.privilege.admin allow")
	r.logf("NOTE: system.privilege.admin set to allow (%s): the authorization DIALOG itself is therefore NOT tested", strings.TrimSpace(w.out))
	guiEnv := "E2E_INSTALLER_EXE=" + exe + " "
	gui := func(mode, dest string) res {
		return g.shIn(nil, 5*time.Minute, guiEnv+"E2E_MODE="+mode+" E2E_DEST="+q(dest)+" "+gw+"/gui.test -test.v -test.count=1 -test.run TestE2EGUIBackend")
	}
	hd := strings.TrimSpace(g.sh("echo $HOME").out)
	dest := hd + "/Applications"
	g.sh("mkdir -p " + q(dest))
	app := hd + "/Applications/Claimward.app"
	x = gui("install", dest)
	r.check("P3 Controller.Install (real placeApp + startPrivileged) returns nil", x.ok() && strings.Contains(x.out, "E2E_RESULT mode=install err=<nil>"), x.String())
	st := g.sh("test -d " + q(app) + " && stat -f '%Su:%Sg' " + q(app))
	r.check("P3 app placed in ~/Applications, owned by the user (not root)", st.ok() && strings.HasPrefix(strings.TrimSpace(st.out), "admin:"), st.String())
	r.check("P3 helper binary installed root:wheel 755", stat(helper) == "root:wheel 755", stat(helper))
	settle()
	ok, out = running()
	r.check("P3 helper running", ok, out)
	a, ae := gone("/Applications/Claimward.app")
	r.check("P3 /Applications/Claimward.app NOT created by the GUI path", a, ae)
	x = gui("uninstall", dest)
	r.check("P3 Controller.Uninstall returns nil", x.ok() && strings.Contains(x.out, "E2E_RESULT mode=uninstall err=<nil>"), x.String())
	a, ae = gone(helper, plist, sock, sockdir, app)
	r.check("P3 after GUI uninstall: helper, plist, socket, its directory and ~/Applications/Claimward.app gone", a, ae)

	// --- P4 ---------------------------------------------------------------------
	reset("before P4")
	x = installerRun("--privileged-install")
	r.check("P4 setup: install exit 0 and output ends OK", x.ok() && x.lastLine() == "OK", x.String())
	settle()
	pr = g.sh(gw + "/probe available")
	r.check("P4 setup: helper answers before the uninstall", pr.ok(), pr.String())
	x = installerRun("--privileged-uninstall-helper")
	r.check("P4 uninstall-helper: exit 0 and output ends OK", x.ok() && x.lastLine() == "OK", x.String())
	a, ae = gone(helper, plist, sock, sockdir)
	r.check("P4 helper, plist, socket and its directory gone after helper-only uninstall", a, ae)
	nl, nle := notLoaded()
	r.check("P4 launchctl: service not loaded (Could not find service)", nl, nle)
	ap := g.sh("test -d /Applications/Claimward.app")
	r.check("P4 helper-only uninstall leaves /Applications/Claimward.app", ap.ok(), ap.String())
	x = installerRun("--privileged-uninstall")
	r.check("P4 full uninstall: exit 0 and output ends OK", x.ok() && x.lastLine() == "OK", x.String())
	a, ae = gone(helper, plist, sock, sockdir, "/Applications/Claimward.app")
	r.check("P4 everything gone after full uninstall (socket directory included)", a, ae)
	nl, nle = notLoaded()
	r.check("P4 launchctl: service not loaded after full uninstall", nl, nle)

	// --- P5 ---------------------------------------------------------------------
	reset("before P5")
	tdir := gw + "/tampered"
	g.sh("ditto " + gmnt + " " + tdir)
	th := tdir + "/Claimward.app/Contents/MacOS/claimward-helper"
	fl := g.sh(gw + "/probe flip " + q(th) + " 1000")
	r.check("P5 setup: one byte of the bundled helper flipped in a writable copy", fl.ok(), fl.String())
	same := g.sh("cmp " + q(th) + " " + q(gmnt+"/Claimward.app/Contents/MacOS/claimward-helper"))
	// cmp exits 1 when the files differ and 2 when it cannot read them; a failed
	// `tart exec` or the timeout is neither: UNREAD, not "differs".
	r.check("P5 setup: tampered helper differs from the original (cmp exit 1)", same.code == 1, same.String())
	texe := tdir + "/Claimward Installer.app/Contents/MacOS/claimward-installer"
	x = g.shIn(nil, 4*time.Minute, "sudo "+q(texe)+" --privileged-install")
	r.check("P5 pin mismatch: output ends ERROR naming the mismatch", x.lastLine() != "OK" && strings.HasPrefix(x.lastLine(), "ERROR") && strings.Contains(x.out, "not the one this installer was built with"), x.String())
	a, ae = gone(helper, plist, sock, sockdir, "/Applications/Claimward.app")
	r.check("P5 nothing installed (no helper, plist, socket, socket directory, app)", a, ae)
	nl, nle = notLoaded()
	r.check("P5 no launchd service (Could not find service)", nl, nle)
	pdest := gw + "/p5dest"
	g.sh("mkdir -p " + q(pdest))
	x = g.shIn(nil, 2*time.Minute, "E2E_INSTALLER_EXE="+q(texe)+" E2E_MODE=place E2E_DEST="+q(pdest)+" "+gw+"/gui.test -test.v -test.count=1 -test.run TestE2EGUIBackend")
	r.check("P5 unprivileged PrecheckSource path refuses (pinmismatch=true)", !x.ok() && strings.Contains(x.out, "pinmismatch=true"), x.String())
	a, ae = gone(pdest + "/Claimward.app")
	r.check("P5 no app placed by the refused GUI path", a, ae)

	// --- P6 ---------------------------------------------------------------------
	reset("before P6")
	g.sh("hdiutil detach " + gmnt + " -force")
	en := g.sh("sudo spctl --global-enable; spctl --status")
	r.logf("NOTE: Gatekeeper assessments were disabled in the image; enabled for P6 with `spctl --global-enable`: %s", strings.TrimSpace(en.out))
	g.sh("cp " + gw + "/in.dmg " + gw + "/q.dmg && xattr -w com.apple.quarantine \"0083;$(printf %x $(date +%s));Safari;\" " + gw + "/q.dmg")
	xa := g.sh("xattr -l " + gw + "/q.dmg")
	r.check("P6 setup: DMG copy carries com.apple.quarantine", strings.Contains(xa.out, "com.apple.quarantine"), xa.out)
	g.sh("open " + gw + "/q.dmg")
	vol := "/Volumes/Claimward"
	mounted := false
	for i := 0; i < 30 && !mounted; i++ {
		mounted = g.sh("test -d " + q(vol+"/Claimward Installer.app")).ok()
		if !mounted {
			time.Sleep(2 * time.Second)
		}
	}
	mq := g.sh("/sbin/mount | grep ' " + vol + " '")
	r.check("P6 DMG copy (quarantine xattr set above) mounted by Launch Services, read-only", mounted && strings.Contains(mq.out, "read-only"), mq.out)
	g.sh("nohup open " + q(vol+"/Claimward Installer.app") + " >" + gw + "/open.log 2>&1 </dev/null &")
	var pid, texePath string
	for i := 0; i < 30 && pid == ""; i++ {
		time.Sleep(2 * time.Second)
		pg := g.sh("pgrep -f 'AppTranslocation.*claimward-installer' | head -n 1")
		pid = strings.TrimSpace(pg.out)
		if _, err := strconv.Atoi(pid); err != nil {
			pid = ""
		}
	}
	if pid != "" {
		texePath = strings.TrimSpace(g.sh("ps -p " + pid + " -o command=").out)
	}
	r.check("P6 installer launched through `open` runs from /AppTranslocation/ (guest has SIP disabled: does NOT prove a stock Mac needs no Gatekeeper allow)", pid != "" && strings.Contains(texePath, "/AppTranslocation/"), "pid="+pid+" path="+texePath+" open.log="+g.sh("cat "+gw+"/open.log").out)
	if pid == "" {
		r.skip("P6 SourceApp/mountSource resolution", "installer not translocated, nothing to assert")
	} else {
		texeG := texePath
		if i := strings.Index(texeG, "claimward-installer"); i >= 0 {
			texeG = texeG[:i+len("claimward-installer")]
		}
		p6 := gw + "/p6dest"
		g.sh("mkdir -p " + q(p6))
		x = g.shIn(nil, 2*time.Minute, "E2E_INSTALLER_EXE="+q(texeG)+" E2E_MODE=place E2E_DEST="+q(p6)+" "+gw+"/gui.test -test.v -test.count=1 -test.run TestE2EGUIBackend")
		r.check("P6 translocated installer: placeApp resolves the original DMG folder and places Claimward.app", x.ok() && g.sh("test -d "+q(p6+"/Claimward.app")).ok(), x.String())
		x = g.shIn(nil, 4*time.Minute, "sudo "+q(texeG)+" --privileged-install-helper")
		r.check("P6 translocated installer: privileged install-helper ends OK", x.ok() && x.lastLine() == "OK", x.String())
		x = g.shIn(nil, 4*time.Minute, "sudo "+q(texeG)+" --privileged-uninstall-helper")
		r.check("P6 translocated installer: privileged uninstall-helper ends OK", x.ok() && x.lastLine() == "OK", x.String())
		g.sh("kill " + pid)
	}
	g.sh("hdiutil detach " + vol + " -force")
	r.finish()
}
