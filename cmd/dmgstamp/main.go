// SPDX-License-Identifier: BSD-3-Clause

// Command dmgstamp writes the build stamp of the installer DMG,
// "<HEAD> clean|dirty <sha256 of the DMG>", which the e2e test reads before it
// trusts the DMG. `task dmg:installer` runs it after hdiutil, so the digest is of
// the bytes that ship.
//
//	dmgstamp --dmg dist/Claimward-Installer.dmg --out dist/Claimward-Installer.dmg.head
//
// A git that fails is an error and no stamp is written: a failed `git status`
// is never read as a clean worktree. "clean" is sampled when the stamp is
// written; ignored files (go.work, a gitignored dist/) are not covered. A
// tracked file marked `--skip-worktree` or `--assume-unchanged` is invisible to
// `git status`, so it is read from `git ls-files -v` and the stamp is "dirty".
// --out is refused when it is a symlink, and the stamp is written to a temporary
// file renamed into place, so nothing is ever written through a link.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/claimward/claimward-vpn-app-osx/internal/worktree"
	"github.com/go-hamadryad/hamadryad/cobra"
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
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "dmgstamp:", err)
		osExit(1)
	}
}

// RootCmd returns the command; tests drive it with SetArgs/SetOut/SetErr.
func RootCmd() *cobra.Command { return newRootCmd(execGit) }

func newRootCmd(git gitRun) *cobra.Command {
	var dmg, out string
	cmd := &cobra.Command{
		Use:           "dmgstamp --dmg FILE --out FILE",
		Short:         "Write the build stamp of the installer DMG",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(dmg, out, git)
		},
	}
	cmd.Flags().StringVar(&dmg, "dmg", "", "the DMG to stamp")
	cmd.Flags().StringVar(&out, "out", "", "where to write the stamp (not a symlink)")
	return cmd
}

// state is "clean" only when git status answered (exit 0) with no output AND
// no tracked file is marked skip-worktree or assume-unchanged, which git status
// does not report; any such file makes it "dirty".
func state(git gitRun) (string, error) {
	out, code, err := git("status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	if code != 0 {
		return "", fmt.Errorf("git status exited %d", code)
	}
	ls, code, err := git(worktree.LsFilesArgs...)
	if err != nil {
		return "", fmt.Errorf("git ls-files: %w", err)
	}
	if code != 0 {
		return "", fmt.Errorf("git ls-files exited %d", code)
	}
	if strings.TrimSpace(out) == "" && len(worktree.Hidden(ls)) == 0 {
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
	wt, err := state(git)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(dmg)
	return head + " " + wt + " " + hex.EncodeToString(h[:]) + "\n", nil
}

func run(dmg, out string, git gitRun) error {
	if dmg == "" || out == "" {
		return errors.New("--dmg and --out are required")
	}
	b, err := os.ReadFile(dmg)
	if err != nil {
		return err
	}
	s, err := stamp(b, git)
	if err != nil {
		return err
	}
	return writeStamp(out, s)
}

// writeStamp refuses a symlink at path, then renames a temporary file of the
// same directory onto it: the rename replaces a directory entry and never
// follows one, so even a link planted after the check is not written through.
func writeStamp(path, s string) error {
	fi, err := os.Lstat(path)
	switch {
	case err == nil && fi.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink: refusing to write through it", path)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dmgstamp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.WriteString(s)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
