// SPDX-License-Identifier: BSD-3-Clause

// Command dmgstamp writes the build stamp of the installer DMG,
// "<HEAD> clean|dirty <sha256 of the DMG>", which the e2e test reads before it
// trusts the DMG. `task dmg:installer` runs it after hdiutil, so the digest is of
// the bytes that ship.
//
//	dmgstamp -dmg dist/Claimward-Installer.dmg -out dist/Claimward-Installer.dmg.head
//
// A git that fails is an error and no stamp is written: a failed `git status`
// is never read as a clean worktree. "clean" is sampled when the stamp is
// written; ignored files (go.work, a gitignored dist/) are not covered.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

var osExit = os.Exit

// gitRun runs git with args and returns its output and exit code; err is set
// when git could not be run at all.
type gitRun func(args ...string) (out string, code int, err error)

func execGit(args ...string) (string, int, error) {
	c := exec.Command("git", args...)
	b, err := c.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return string(b), ee.ExitCode(), nil
	}
	return string(b), 0, err
}

func main() {
	if err := run(os.Args[1:], os.Stderr, execGit); err != nil {
		fmt.Fprintln(os.Stderr, "dmgstamp:", err)
		osExit(1)
	}
}

// worktree is "clean" only when git status answered (exit 0) with no output.
func worktree(git gitRun) (string, error) {
	out, code, err := git("status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	if code != 0 {
		return "", fmt.Errorf("git status exited %d", code)
	}
	if strings.TrimSpace(out) == "" {
		return "clean", nil
	}
	return "dirty", nil
}

func stamp(dmg []byte, git gitRun) (string, error) {
	head, code, err := git("rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	head = strings.TrimSpace(head)
	if code != 0 || head == "" {
		return "", fmt.Errorf("git rev-parse HEAD exited %d", code)
	}
	state, err := worktree(git)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(dmg)
	return head + " " + state + " " + hex.EncodeToString(h[:]) + "\n", nil
}

func run(args []string, stderr io.Writer, git gitRun) error {
	fs := flag.NewFlagSet("dmgstamp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dmg := fs.String("dmg", "", "the DMG to stamp")
	out := fs.String("out", "", "where to write the stamp")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *dmg == "" || *out == "" {
		return errors.New("-dmg and -out are required")
	}
	b, err := os.ReadFile(*dmg)
	if err != nil {
		return err
	}
	s, err := stamp(b, git)
	if err != nil {
		return err
	}
	return os.WriteFile(*out, []byte(s), 0o644)
}
