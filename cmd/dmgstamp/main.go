// SPDX-License-Identifier: BSD-3-Clause

// Command dmgstamp writes the build stamp of the installer DMG,
// "<HEAD> clean|dirty <sha256 of the DMG>", which the e2e test reads before it
// trusts the DMG. `task dmg:installer` runs it after hdiutil, so the digest is of
// the bytes that ship.
//
//	dmgstamp --dmg dist/Claimward-Installer.dmg --out dist/Claimward-Installer.dmg.head
//
// A git that fails is an error and no stamp is written: a failed git call
// is never read as a clean worktree, and `git status` is never run (it trusts
// the index's cache-tree and runs clean filters): see internal/worktree. "clean" is sampled when the stamp is
// written. Untracked files are listed with no exclusion source at all (no
// .gitignore, .git/info/exclude or core.excludesFile), so none can hide itself or
// a neighbour: any untracked file outside bin/, dist/ and .task/ makes the stamp
// "dirty". The working directory must be the top of its git worktree
// (rev-parse --show-toplevel), so core.worktree or a subdirectory is refused. A tracked
// file marked `--skip-worktree` or `--assume-unchanged` (so also a sparse
// checkout) is invisible to `git status`, so it is read from `git ls-files -v`
// and the stamp is "dirty". git runs without fsmonitor or untracked cache, with
// the GIT_ environment scrubbed, in the working directory (see internal/worktree).
// --out is refused when it is a symlink, and the stamp is written to a temporary
// file renamed into place, so nothing is ever written through a link.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/claimward/claimward-vpn-app-osx/internal/safewrite"
	"github.com/claimward/claimward-vpn-app-osx/internal/worktree"
	"github.com/go-hamadryad/hamadryad/cobra"
)

var (
	osExit = os.Exit
	getwd  = os.Getwd
)

// gitRun runs git with args and returns its output and exit code; err is set
// when git could not be run at all.
type gitRun func(args ...string) (out string, code int, err error)

// execGit runs git in the working directory of the process, with no fsmonitor
// and none of the GIT_ variables that point git elsewhere (see worktree.Run).
func execGit(args ...string) (string, int, error) {
	wd, err := getwd()
	if err != nil {
		return "", 0, err
	}
	return worktree.Run(wd, args...)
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

// state is "clean" only when the HEAD-tree comparison answered with no difference AND
// no tracked file is marked skip-worktree or assume-unchanged (a status ignores
// the content of such a file); any such file makes it "dirty".
func state(git gitRun) (string, error) {
	wd, err := getwd()
	if err != nil {
		return "", err
	}
	r, err := worktree.Check(wd, worktree.Runner(git))
	if err != nil {
		return "", err
	}
	if r.Clean() {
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
	return safewrite.File(out, []byte(s), 0o644)
}
