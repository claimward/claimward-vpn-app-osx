// SPDX-License-Identifier: BSD-3-Clause

// Command dmgstamp writes the build stamp of the installer DMG,
// "<HEAD> clean|dirty <sha256 of the DMG>", which the e2e test reads before it
// trusts the DMG. `task dmg:installer` runs it after hdiutil, so the digest is of
// the bytes that ship.
//
//	dmgstamp --dmg dist/Claimward-Installer.dmg --out dist/Claimward-Installer.dmg.head
//
// git is never run: HEAD and the cleanliness verdict come from the pure-Go
// reader of internal/worktree, which reads the object database, the index and the
// files itself and hashes every tracked file, so no repository configuration
// (fsmonitor, a clean filter, a promisor remote, replace refs, a commit-graph)
// can run code or answer for it. A reader that fails is an error and no stamp is
// written: a failure is never read as a clean worktree. "clean" is sampled when
// the stamp is written. Untracked files are found with no exclusion source at all
// (no .gitignore, .git/info/exclude or core.excludesFile), so none can hide itself
// or a neighbour: any untracked file outside bin/, dist/ and .task/ makes the
// stamp "dirty". The working directory must be the top of its git worktree (it
// holds .git), so a subdirectory is refused. A tracked file marked
// skip-worktree or assume-unchanged (so also a sparse checkout) makes the stamp
// "dirty". --out is refused when it is a symlink, and the stamp is written
// to a temporary file renamed into place, so nothing is ever written through a
// link.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/claimward/claimward-vpn-app-osx/internal/safewrite"
	"github.com/claimward/claimward-vpn-app-osx/internal/worktree"
	"github.com/go-hamadryad/hamadryad/cobra"
)

var (
	osExit = os.Exit
	getwd  = os.Getwd
)

// repo is what the stamp needs of a repository: the commit HEAD names and the
// cleanliness report of the worktree.
type repo struct {
	head  func(dir string) (string, error)
	check func(dir string) (worktree.Report, error)
}

var pureGo = repo{head: worktree.Head, check: worktree.Check}

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "dmgstamp:", err)
		osExit(1)
	}
}

// RootCmd returns the command; tests drive it with SetArgs/SetOut/SetErr.
func RootCmd() *cobra.Command { return newRootCmd(pureGo) }

func newRootCmd(r repo) *cobra.Command {
	var dmg, out string
	cmd := &cobra.Command{
		Use:           "dmgstamp --dmg FILE --out FILE",
		Short:         "Write the build stamp of the installer DMG",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(dmg, out, r)
		},
	}
	cmd.Flags().StringVar(&dmg, "dmg", "", "the DMG to stamp")
	cmd.Flags().StringVar(&out, "out", "", "where to write the stamp (not a symlink)")
	return cmd
}

// state is "clean" only when the report has no difference of any kind.
func state(wd string, r repo) (string, error) {
	rep, err := r.check(wd)
	if err != nil {
		return "", err
	}
	if rep.Clean() {
		return "clean", nil
	}
	return "dirty", nil
}

func stamp(dmg []byte, r repo) (string, error) {
	wd, err := getwd()
	if err != nil {
		return "", err
	}
	head, err := r.head(wd)
	if err != nil {
		return "", fmt.Errorf("HEAD: %w", err)
	}
	if head == "" {
		return "", errors.New("HEAD is empty")
	}
	wt, err := state(wd, r)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(dmg)
	return head + " " + wt + " " + hex.EncodeToString(h[:]) + "\n", nil
}

func run(dmg, out string, r repo) error {
	if dmg == "" || out == "" {
		return errors.New("--dmg and --out are required")
	}
	b, err := os.ReadFile(dmg)
	if err != nil {
		return err
	}
	s, err := stamp(b, r)
	if err != nil {
		return err
	}
	return safewrite.File(out, []byte(s), 0o644)
}
