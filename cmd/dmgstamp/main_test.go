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
)

const head = "0123456789abcdef0123456789abcdef01234567"

const cachedOnly = "H a.go\x00H dir/b.go\x00"

// fakeGit answers rev-parse with head, status with the given output and code,
// and ls-files -v with every file cached.
func fakeGit(statusOut string, statusCode int, statusErr error) gitRun {
	return fakeGitLs(statusOut, statusCode, statusErr, cachedOnly, 0, nil)
}

// fakeGitLs also answers ls-files -v -z (and --others with nothing).
func fakeGitLs(statusOut string, statusCode int, statusErr error, lsOut string, lsCode int, lsErr error) gitRun {
	return fakeGitAll(statusOut, statusCode, statusErr, lsOut, lsCode, lsErr, "", 0, nil)
}

// fakeGitAll also answers ls-files --others -z.
func fakeGitAll(statusOut string, statusCode int, statusErr error, lsOut string, lsCode int, lsErr error, othersOut string, othersCode int, othersErr error) gitRun {
	return func(args ...string) (string, int, error) {
		switch args[0] {
		case "rev-parse":
			if args[1] == "--show-toplevel" {
				wd, _ := os.Getwd()
				return wd + "\n", 0, nil
			}
			return head + "\n", 0, nil
		case "ls-files":
			for _, a := range args {
				if a == "--others" {
					return othersOut, othersCode, othersErr
				}
				if a == "-s" {
					return "", 0, nil // no entry to compare with the disk
				}
			}
			return lsOut, lsCode, lsErr
		}
		// The worktree check reads `git ls-tree`: a non-empty statusOut
		// stands for a HEAD entry the (empty) index lacks, so it is dirty.
		if statusOut != "" && statusCode == 0 && statusErr == nil {
			return "100644 blob " + strings.Repeat("1", 40) + "\tmissing.go\x00", 0, nil
		}
		return "", statusCode, statusErr
	}
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// exec drives RootCmd with args, returning what it printed and its error.
func execute(args []string, git gitRun) (string, error) {
	c := newRootCmd(git)
	var buf bytes.Buffer
	c.SetOut(&buf)
	c.SetErr(&buf)
	c.SetArgs(args)
	err := c.Execute()
	return buf.String(), err
}

func TestStamp(t *testing.T) {
	dmg := []byte("dmg bytes")
	for name, tc := range map[string]struct {
		git  gitRun
		want string
	}{
		"clean": {fakeGit("", 0, nil), head + " clean " + digest(dmg) + "\n"},
		"dirty": {fakeGit(" M a.go\n?? b\n", 0, nil), head + " dirty " + digest(dmg) + "\n"},
		// git status is empty for a file under --skip-worktree or
		// --assume-unchanged; only ls-files -v shows it.
		"skip-worktree":    {fakeGitLs("", 0, nil, "H a.go\x00S b.go\x00", 0, nil), head + " dirty " + digest(dmg) + "\n"},
		"assume-unchanged": {fakeGitLs("", 0, nil, "h a.go\x00H b.go\x00", 0, nil), head + " dirty " + digest(dmg) + "\n"},
		// an untracked file hidden only by an exclude file is not in the
		// status, but is in the --others listing.
		"untracked": {fakeGitAll("", 0, nil, cachedOnly, 0, nil, "x.go\x00", 0, nil), head + " dirty " + digest(dmg) + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := stamp(dmg, tc.git)
			if err != nil || got != tc.want {
				t.Errorf("stamp = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A git that FAILS is not a clean worktree: no stamp comes out of it, whether
// git answered with an exit code and no output or could not run.
func TestFailingGitIsNeverClean(t *testing.T) {
	for name, git := range map[string]gitRun{
		"status exit 128":     fakeGit("", 128, nil),
		"status exit 1":       fakeGit("", 1, nil),
		"status cannot run":   fakeGit("", 0, errors.New("not found")),
		"ls-files exit 128":   fakeGitLs("", 0, nil, "", 128, nil),
		"ls-files exit 1":     fakeGitLs("", 0, nil, "", 1, nil),
		"ls-files cannot run": fakeGitLs("", 0, nil, "", 0, errors.New("not found")),
		"others exit 128":     fakeGitAll("", 0, nil, cachedOnly, 0, nil, "", 128, nil),
		"others cannot run":   fakeGitAll("", 0, nil, cachedOnly, 0, nil, "", 0, errors.New("not found")),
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
	if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeGit("", 0, nil)); err != nil {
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
	if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeGit(" M a\n", 0, nil)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); !strings.Contains(string(b), " dirty ") {
		t.Errorf("second stamp = %q", b)
	}
	if ents, _ := os.ReadDir(d); len(ents) != 2 {
		t.Errorf("the directory holds %d entries, want the DMG and the stamp only", len(ents))
	}
	// A failing git leaves no stamp.
	os.Remove(out)
	if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeGit("", 128, nil)); err == nil {
		t.Error("a failing git status was accepted")
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a stamp was written after a git failure")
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
		_, err := execute(c.args, fakeGit("", 0, nil))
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
	_, err := execute([]string{"--dmg", dmg, "--out", link}, fakeGit("", 0, nil))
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
	if _, err := execute([]string{"--dmg", dmg, "--out", dangling}, fakeGit("", 0, nil)); err == nil {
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
		if _, err := execute([]string{"--dmg", dmg, "--out", out}, fakeGit("", 0, nil)); err == nil {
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
	if _, err := execute([]string{"--dmg", dmg, "--out", dir}, fakeGit("", 0, nil)); err == nil {
		t.Error("a directory was accepted as --out")
	}
	if ents, _ := os.ReadDir(d); len(ents) != 3 {
		t.Errorf("a failed write left %d entries (a.dmg, file, adir and no temp file expected)", len(ents))
	}
}

func TestRevParseCannotRun(t *testing.T) {
	git := func(args ...string) (string, int, error) {
		if args[0] == "rev-parse" {
			return head, 0, errors.New("cannot run")
		}
		return "", 0, nil
	}
	if got, err := stamp([]byte("x"), git); err == nil {
		t.Errorf("stamp = %q, nil; want an error", got)
	}
}

// execGit reports git's own exit code with no error, and an error only when git
// cannot run at all.
func TestExecGit(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
	if _, code, err := execGit("rev-parse", "HEAD"); err != nil || code == 0 {
		t.Errorf("rev-parse outside a repository: code %d, err %v; want a non-zero code and no error", code, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, _, err := execGit("status"); err == nil {
		t.Error("a git that cannot run was not an error")
	}
}

// A working directory that cannot be read is an error: git must never be run
// in an unknown place.
func TestExecGitNeedsAWorkingDirectory(t *testing.T) {
	old := getwd
	defer func() { getwd = old }()
	getwd = func() (string, error) { return "", errors.New("no cwd") }
	if out, code, err := execGit("rev-parse", "HEAD"); err == nil || out != "" || code != 0 {
		t.Errorf("execGit = %q, %d, %v; want an error", out, code, err)
	}
}

// The real git, in a real repository, sees the two markings that `git status`
// does not.
func TestRealGitSeesHiddenFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			d := t.TempDir()
			t.Chdir(d)
			t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(d))
			for _, args := range [][]string{
				{"init", "-q"},
				{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "i"},
			} {
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			if err := os.WriteFile("f", []byte("1"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{
				{"add", "f"},
				{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "f"},
			} {
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			if got, err := state(execGit); err != nil || got != "clean" {
				t.Fatalf("state = %q, %v; want clean", got, err)
			}
			if out, err := exec.Command("git", "update-index", flag, "f").CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if err := os.WriteFile("f", []byte("2"), 0o644); err != nil {
				t.Fatal(err)
			}
			if st, _, _ := execGit("status", "--porcelain"); strings.TrimSpace(st) != "" {
				t.Fatalf("git status now shows %q: the premise of this test is gone", st)
			}
			if got, err := state(execGit); err != nil || got != "dirty" {
				t.Errorf("state = %q, %v; want dirty", got, err)
			}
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
	d := t.TempDir()
	t.Chdir(d)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(d))
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "i"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile("x.dmg", []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	old, oldArgs := osExit, os.Args
	defer func() { osExit, os.Args = old, oldArgs }()
	osExit = func(c int) { t.Errorf("osExit(%d) on a good run", c) }
	os.Args = []string{"dmgstamp", "--dmg", "x.dmg", "--out", "x.head"}
	main()
	b, err := os.ReadFile("x.head")
	// x.dmg and x.head are untracked, so the tree is dirty.
	if err != nil || !strings.Contains(string(b), " dirty "+digest([]byte("b"))) {
		t.Errorf("stamp = %q, %v", b, err)
	}
}
