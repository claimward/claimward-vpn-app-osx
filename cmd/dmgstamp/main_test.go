// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const head = "0123456789abcdef0123456789abcdef01234567"

// fakeGit answers rev-parse with head and status with the given output and code.
func fakeGit(statusOut string, statusCode int, statusErr error) gitRun {
	return func(args ...string) (string, int, error) {
		if args[0] == "rev-parse" {
			return head + "\n", 0, nil
		}
		return statusOut, statusCode, statusErr
	}
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestStamp(t *testing.T) {
	dmg := []byte("dmg bytes")
	for name, tc := range map[string]struct {
		git  gitRun
		want string
	}{
		"clean": {fakeGit("", 0, nil), head + " clean " + digest(dmg) + "\n"},
		"dirty": {fakeGit(" M a.go\n?? b\n", 0, nil), head + " dirty " + digest(dmg) + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := stamp(dmg, tc.git)
			if err != nil || got != tc.want {
				t.Errorf("stamp = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A git status that FAILS is not a clean worktree: no stamp comes out of it,
// whether git answered with an exit code and no output or could not run.
func TestFailingGitStatusIsNeverClean(t *testing.T) {
	for name, git := range map[string]gitRun{
		"exit 128":   fakeGit("", 128, nil),
		"exit 1":     fakeGit("", 1, nil),
		"cannot run": fakeGit("", 0, errors.New("not found")),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := stamp([]byte("x"), git)
			if err == nil || strings.Contains(got, "clean") {
				t.Errorf("stamp = %q, %v; want an error and no stamp", got, err)
			}
		})
	}
}

func TestFailingRevParseWritesNothing(t *testing.T) {
	git := func(args ...string) (string, int, error) {
		if args[0] == "rev-parse" {
			return "", 128, nil
		}
		return "", 0, nil
	}
	if got, err := stamp([]byte("x"), git); err == nil {
		t.Errorf("stamp = %q, nil; want an error", got)
	}
}

func TestRunWritesTheStampOfTheFile(t *testing.T) {
	d := t.TempDir()
	dmg := filepath.Join(d, "a.dmg")
	out := filepath.Join(d, "a.dmg.head")
	if err := os.WriteFile(dmg, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	var se bytes.Buffer
	if err := run([]string{"-dmg", dmg, "-out", out}, &se, fakeGit("", 0, nil)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil || string(b) != head+" clean "+digest([]byte("bytes"))+"\n" {
		t.Errorf("stamp = %q, %v", b, err)
	}
	// A failing git leaves no stamp.
	os.Remove(out)
	if err := run([]string{"-dmg", dmg, "-out", out}, &se, fakeGit("", 128, nil)); err == nil {
		t.Error("a failing git status was accepted")
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a stamp was written after a git failure")
	}
}

func TestRunArguments(t *testing.T) {
	var se bytes.Buffer
	for _, args := range [][]string{{}, {"-dmg", "x"}, {"-dmg", "x", "-out", "y", "z"}, {"-dmg", "/nonexistent", "-out", "y"}} {
		if err := run(args, &se, fakeGit("", 0, nil)); err == nil {
			t.Errorf("run(%v) accepted", args)
		}
	}
}
