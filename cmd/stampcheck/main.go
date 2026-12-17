// SPDX-License-Identifier: BSD-3-Clause

// Command stampcheck is the release workflow's gate on the installer DMG: it
// reads the stamp written by dmgstamp ("<HEAD> clean|dirty <sha256>") and
// refuses unless the stamp names the commit being released, says "clean", and
// carries the SHA-256 of the DMG bytes that are about to be attached.
//
//	stampcheck --dmg dist/Claimward-Installer.dmg \
//	           --stamp dist/Claimward-Installer.dmg.head --head "$(git rev-parse HEAD)"
//
// Any mismatch, a missing or malformed stamp, or an empty --head is an error
// and exit status 1; on success it prints the verified stamp.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/go-hamadryad/hamadryad/cobra"
)

var osExit = os.Exit

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "stampcheck:", err)
		osExit(1)
	}
}

// RootCmd returns the command; tests drive it with SetArgs/SetOut/SetErr.
func RootCmd() *cobra.Command {
	var dmg, stamp, head string
	cmd := &cobra.Command{
		Use:           "stampcheck --dmg FILE --stamp FILE --head SHA",
		Short:         "Refuse a DMG whose stamp is not clean, for HEAD, and of these bytes",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := os.ReadFile(dmg)
			if err != nil {
				return err
			}
			s, err := os.ReadFile(stamp)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			if err := check(string(s), head, hex.EncodeToString(sum[:])); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), strings.TrimSpace(string(s)))
			return nil
		},
	}
	cmd.Flags().StringVar(&dmg, "dmg", "", "the DMG to attach")
	cmd.Flags().StringVar(&stamp, "stamp", "", "the stamp written by dmgstamp")
	cmd.Flags().StringVar(&head, "head", "", "the commit being released (git rev-parse HEAD)")
	for _, f := range []string{"dmg", "stamp", "head"} {
		_ = cmd.MarkFlagRequired(f)
	}
	return cmd
}

// check judges a stamp against the commit and the digest of the DMG.
func check(stamp, head, sum string) error {
	if head == "" {
		return errors.New("--head is empty")
	}
	fields := strings.Fields(stamp)
	// A fixed array: without the length check a short stamp would read empty
	// fields (a wrong verdict), never index out of range.
	var f [3]string
	copy(f[:], fields)
	if len(fields) != 3 {
		return fmt.Errorf("malformed stamp %q: want \"<HEAD> clean|dirty <sha256>\"", strings.TrimSpace(stamp))
	}
	if f[0] != head {
		return fmt.Errorf("the stamp is for %s, not for %s", f[0], head)
	}
	if f[1] != "clean" {
		return fmt.Errorf("the worktree was %q when the DMG was stamped", f[1])
	}
	if f[2] != sum {
		return fmt.Errorf("the stamp digest %s is not the digest %s of the DMG", f[2], sum)
	}
	return nil
}
