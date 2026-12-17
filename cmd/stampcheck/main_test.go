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

func digest(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestCheck(t *testing.T) {
	sum := digest([]byte("x"))
	for _, c := range []struct {
		name, stamp, head, want string // want: "" = accepted, else a substring of the error
	}{
		{"ok", head + " clean " + sum + "\n", head, ""},
		{"empty head", head + " clean " + sum, "", "--head is empty"},
		{"other commit", "f" + head[1:] + " clean " + sum, head, "not for"},
		{"dirty", head + " dirty " + sum, head, "dirty"},
		{"other bytes", head + " clean " + digest([]byte("y")), head, "digest"},
		{"too few fields", head + " clean", head, "malformed"},
		{"too many fields", head + " clean " + sum + " extra", head, "malformed"},
		{"empty stamp", "", head, "malformed"},
	} {
		err := check(c.stamp, c.head, sum)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want one containing %q", c.name, err, c.want)
		}
	}
}

// run drives the command on a DMG with the given contents and stamp.
func run(t *testing.T, dmg, stamp string, args ...string) (string, error) {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "a.dmg"), []byte(dmg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "a.dmg.head"), []byte(stamp), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := RootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--dmg", filepath.Join(d, "a.dmg"), "--stamp", filepath.Join(d, "a.dmg.head")}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestCommandAcceptsAndPrintsTheStamp(t *testing.T) {
	st := head + " clean " + digest([]byte("bytes")) + "\n"
	out, err := run(t, "bytes", st, "--head", head)
	if err != nil {
		t.Fatal(err)
	}
	if out != st {
		t.Errorf("output %q, want %q", out, st)
	}
}

func TestCommandRefuses(t *testing.T) {
	st := head + " clean " + digest([]byte("bytes"))
	if _, err := run(t, "other bytes", st, "--head", head); err == nil {
		t.Error("a stamp of other bytes was accepted")
	}
	if _, err := run(t, "bytes", st, "--head", "f"+head[1:]); err == nil {
		t.Error("a stamp of another commit was accepted")
	}
	if _, err := run(t, "bytes", st); err == nil {
		t.Error("a missing --head was accepted")
	}
	if _, err := run(t, "bytes", st, "--head", head, "extra"); err == nil {
		t.Error("a positional argument was accepted")
	}
}

func TestCommandRefusesMissingFiles(t *testing.T) {
	cmd := RootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	d := t.TempDir()
	// The stamp exists and is valid for empty bytes, so only the missing DMG
	// can make this fail.
	st := filepath.Join(d, "a.head")
	if err := os.WriteFile(st, []byte(head+" clean "+digest(nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--dmg", filepath.Join(d, "missing.dmg"), "--stamp", st, "--head", head})
	if err := cmd.Execute(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing DMG: err = %v, want a not-exist error", err)
	}
	dmg := filepath.Join(d, "a.dmg")
	if err := os.WriteFile(dmg, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = RootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--dmg", dmg, "--stamp", filepath.Join(d, "missing.head"), "--head", head})
	if err := cmd.Execute(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing stamp: err = %v, want a not-exist error", err)
	}
}

func TestMainDoesNotExitOnSuccess(t *testing.T) {
	d := t.TempDir()
	dmg, stamp := filepath.Join(d, "a.dmg"), filepath.Join(d, "a.dmg.head")
	if err := os.WriteFile(dmg, []byte("bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stamp, []byte(head+" clean "+digest([]byte("bytes"))+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	called := false
	osExit = func(int) { called = true }
	defer func() { osExit = os.Exit }()
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"stampcheck", "--dmg", dmg, "--stamp", stamp, "--head", head}
	main()
	if called {
		t.Error("main exited on a verified stamp")
	}
}

func TestMainExitsOneOnRefusal(t *testing.T) {
	code := -1
	osExit = func(c int) { code = c }
	defer func() { osExit = os.Exit }()
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"stampcheck", "--dmg", "/nonexistent", "--stamp", "/nonexistent", "--head", head}
	main()
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
}
