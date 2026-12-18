// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/claimward/claimward-vpn-app-osx/internal/worktree"
)

const head = "0123456789abcdef0123456789abcdef01234567"

// answer is what a fake repository says: HEAD and the check's report or error.
type answer struct {
	head    string
	headErr error
	report  worktree.Report
	err     error
}

var (
	clean   = answer{head: head}
	dirty   = answer{head: head, report: worktree.Report{Modified: 1}}
	failing = answer{head: head, err: errors.New("unreadable")}
)

func fakeRepo(c answer) repo {
	return repo{
		head:  func(string) (string, error) { return c.head, c.headErr },
		check: func(string) (worktree.Report, error) { return c.report, c.err },
	}
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// execute drives the command with args, returning what it printed and its error.
func execute(args []string, r repo) (string, error) {
	c := newRootCmd(r)
	var buf bytes.Buffer
	c.SetOut(&buf)
	c.SetErr(&buf)
	c.SetArgs(args)
	err := c.Execute()
	return buf.String(), err
}

func TestStamp(t *testing.T) {
	dmg := []byte("dmg bytes")
	dirtyStamp := head + " dirty " + digest(dmg) + "\n"
	for name, tc := range map[string]struct {
		r    repo
		want string
	}{
		"clean":     {fakeRepo(clean), head + " clean " + digest(dmg) + "\n"},
		"modified":  {fakeRepo(dirty), dirtyStamp},
		"changed":   {fakeRepo(answer{head: head, report: worktree.Report{Changed: 1}}), dirtyStamp},
		"hidden":    {fakeRepo(answer{head: head, report: worktree.Report{Hidden: 1}}), dirtyStamp},
		"untracked": {fakeRepo(answer{head: head, report: worktree.Report{Untracked: 1}}), dirtyStamp},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := stamp(dmg, tc.r)
			if err != nil || got != tc.want {
				t.Errorf("stamp = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A reader that FAILS is not a clean worktree: no stamp comes out of it.
func TestFailingReaderIsNeverClean(t *testing.T) {
	for name, r := range map[string]repo{
		"check fails":   fakeRepo(failing),
		"head fails":    fakeRepo(answer{headErr: errors.New("no HEAD")}),
		"head is empty": fakeRepo(answer{}),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := stamp([]byte("x"), r)
			if err == nil || strings.Contains(got, "clean") {
				t.Errorf("stamp = %q, %v; want an error and no stamp", got, err)
			}
		})
	}
}

// A working directory that cannot be read is an error: nothing is read in an
// unknown place.
func TestStampNeedsAWorkingDirectory(t *testing.T) {
	old := getwd
	defer func() { getwd = old }()
	getwd = func() (string, error) { return "", errors.New("no cwd") }
	if got, err := stamp([]byte("x"), fakeRepo(clean)); err == nil {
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
	if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeRepo(clean)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil || string(b) != head+" clean "+digest([]byte("bytes"))+"\n" {
		t.Errorf("stamp = %q, %v", b, err)
	}
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("stamp mode = %v, %v; want 0644", fi, err)
	}
	// A second run replaces the stamp in place.
	if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeRepo(dirty)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); !strings.Contains(string(b), " dirty ") {
		t.Errorf("second stamp = %q", b)
	}
	if ents, _ := os.ReadDir(d); len(ents) != 2 {
		t.Errorf("the directory holds %d entries, want the DMG and the stamp only", len(ents))
	}
	// A failing reader leaves no stamp.
	os.Remove(out)
	if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeRepo(failing)); err == nil {
		t.Error("a failing check was accepted")
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a stamp was written after a failure")
	}
}

// Each refusal is read by its message, since a later step would also fail on
// the same input and hide a refusal that had been removed.
func TestRunArguments(t *testing.T) {
	d := t.TempDir()
	dmg := filepath.Join(d, "a.dmg")
	out := filepath.Join(d, "a.dmg.head")
	if err := os.WriteFile(dmg, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--bogus"}, "unknown flag"},
		{[]string{"-dmg", dmg, "-out", out}, "unknown shorthand flag"},
		{[]string{}, "are required"},
		{[]string{"--dmg", dmg}, "are required"},
		{[]string{"--out", out}, "are required"},
		{[]string{"--dmg", dmg, "--out", out, "extra"}, "unknown command"},
		{[]string{"--dmg", filepath.Join(d, "none"), "--out", out}, "no such file"},
	} {
		_, err := execute(c.args, fakeRepo(clean))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("run(%v) = %v; want an error with %q", c.args, err, c.want)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused run wrote a stamp")
	}
}

// --out as a symlink is refused, and neither the link nor its target changes.
func TestSymlinkOutIsRefused(t *testing.T) {
	d := t.TempDir()
	dmg := filepath.Join(d, "a.dmg")
	target := filepath.Join(d, "target")
	link := filepath.Join(d, "a.dmg.head")
	if err := os.WriteFile(dmg, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	_, err := execute([]string{"--dmg", dmg, "--out", link}, fakeRepo(clean))
	if err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("err = %v; want a symlink refusal", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "precious" {
		t.Errorf("the target was written through: %q", b)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("the link was replaced: %q, %v", got, err)
	}
	// A dangling link is a symlink too.
	dangling := filepath.Join(d, "dangling")
	if err := os.Symlink(filepath.Join(d, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, err := execute([]string{"--dmg", dmg, "--out", dangling}, fakeRepo(clean)); err == nil {
		t.Error("a dangling symlink was accepted")
	}
	if _, err := os.Stat(filepath.Join(d, "nowhere")); err == nil {
		t.Error("a dangling symlink was written through")
	}
}

// An --out that cannot be examined or created is an error, not a stamp.
func TestUnwritableOut(t *testing.T) {
	d := t.TempDir()
	dmg := filepath.Join(d, "a.dmg")
	file := filepath.Join(d, "file")
	for _, p := range []string{dmg, file} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, out := range map[string]string{
		"under a file":      filepath.Join(file, "s.head"),
		"missing directory": filepath.Join(d, "no", "dir", "s.head"),
	} {
		if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeRepo(clean)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A directory cannot be replaced by a stamp.
	dir := filepath.Join(d, "adir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := execute([]string{"--dmg", dmg, "--out", dir}, fakeRepo(clean)); err == nil {
		t.Error("a directory was accepted as --out")
	}
	if ents, _ := os.ReadDir(d); len(ents) != 3 {
		t.Errorf("a failed write left %d entries (a.dmg, file, adir and no temp file expected)", len(ents))
	}
}

// The real reader, in a real repository, sees the two markings that `git status`
// does not.
func TestRealReaderSeesHiddenFiles(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			d := repo0(t)
			wantState(t, "clean")
			git(t, d, "update-index", flag, "f")
			if err := os.WriteFile("f", []byte("2"), 0o644); err != nil {
				t.Fatal(err)
			}
			if st := git(t, d, "status", "--porcelain"); strings.TrimSpace(st) != "" {
				t.Fatalf("git status now shows %q: the premise of this test is gone", st)
			}
			wantState(t, "dirty")
		})
	}
}

// main reports an error on stderr and exits 1; a good run exits nowhere.
func TestMainReportsAndExits(t *testing.T) {
	old, oldArgs, oldErr := osExit, os.Args, os.Stderr
	defer func() { osExit, os.Args, os.Stderr = old, oldArgs, oldErr }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	code := -1
	osExit = func(c int) { code = c }
	os.Args = []string{"dmgstamp"}
	main()
	w.Close()
	var buf bytes.Buffer
	buf.ReadFrom(r)
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if !strings.HasPrefix(buf.String(), "dmgstamp: ") || !strings.Contains(buf.String(), "are required") {
		t.Errorf("stderr = %q", buf.String())
	}
}

func TestMainSucceedsQuietly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	d := repo0(t)
	if err := os.WriteFile("x.dmg", []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	old, oldArgs := osExit, os.Args
	defer func() { osExit, os.Args = old, oldArgs }()
	osExit = func(c int) { t.Errorf("osExit(%d) on a good run", c) }
	os.Args = []string{"dmgstamp", "--dmg", "x.dmg", "--out", "x.head"}
	main()
	b, err := os.ReadFile("x.head")
	want := strings.TrimSpace(git(t, d, "rev-parse", "HEAD"))
	// x.dmg and x.head are untracked, so the tree is dirty.
	if err != nil || !strings.HasPrefix(string(b), want+" dirty "+digest([]byte("b"))) {
		t.Errorf("stamp = %q, %v; want HEAD %s", b, err, want)
	}
}
