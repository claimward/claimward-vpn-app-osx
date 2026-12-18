// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A promisor remote in .git/config plus one missing object makes `git ls-tree`
// start a lazy fetch, which runs remote.<name>.uploadpack through a shell, from
// repository-local configuration. Check must not run it: the missing object is
// an error (an unread tree is never a clean one) and the command never runs.
func TestLazyFetchNeverRunsAConfiguredCommand(t *testing.T) {
	d := secRepo(t)
	sub := strings.TrimSpace(git(t, d, "rev-parse", "HEAD:sub"))
	obj := filepath.Join(d, ".git", "objects", sub[:2], sub[2:])
	stash := filepath.Join(d, ".git", "stash-obj")
	if err := os.Rename(obj, stash); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(d, ".git", "LAZY-RAN")
	git(t, d, "config", "core.repositoryformatversion", "1")
	git(t, d, "config", "extensions.partialClone", "origin")
	git(t, d, "config", "remote.origin.url", d)
	git(t, d, "config", "remote.origin.promisor", "true")
	git(t, d, "config", "remote.origin.uploadpack",
		"touch '"+marker+"'; mv '"+stash+"' '"+obj+"'; printf 7 >'"+filepath.Join(d, "sub", "f")+"'; true")
	write(t, d, "sub/f", "2")
	// A caller that leaves GIT_NO_LAZY_FETCH=0 in its environment must not
	// re-enable the fetch either.
	t.Setenv("GIT_NO_LAZY_FETCH", "0")
	r, err := Check(d, func(args ...string) (string, int, error) { return Run(d, args...) })
	if _, serr := os.Stat(marker); serr == nil {
		t.Error("remote.origin.uploadpack from .git/config ran inside Check")
	}
	if err == nil && r.Clean() {
		t.Errorf("Check = %+v, nil: clean although an object of HEAD was missing", r)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "sub", "f")); string(b) != "2" {
		t.Errorf("sub/f = %q: a configured command rewrote the worktree", b)
	}
}

// Every command a repository's own configuration, attributes or hooks can name
// is planted with a marker; none may run during Check. This is the audit of the
// git calls Check makes (rev-parse --show-toplevel, ls-tree, ls-files -s/-v/
// --others, hash-object --no-filters): none of them runs hooks, credential
// helpers, ssh/askpass, textconv, external diff, a pager or an editor, and no
// transport is started once the lazy fetch is off.
func TestNoConfiguredCommandRunsInCheck(t *testing.T) {
	d := secRepo(t)
	mark := func(name string) string { return "touch '" + filepath.Join(d, ".git", "RAN-"+name) + "'" }
	for k, v := range map[string]string{
		"core.sshCommand":          mark("ssh"),
		"core.askPass":             mark("askpass"),
		"core.pager":               mark("pager"),
		"core.editor":              mark("editor"),
		"credential.helper":        "!" + mark("credential"),
		"diff.external":            mark("external"),
		"diff.x.textconv":          mark("textconv"),
		"diff.x.command":           mark("diffcmd"),
		"filter.x.clean":           mark("clean"),
		"filter.x.smudge":          mark("smudge"),
		"filter.x.process":         mark("process"),
		"merge.x.driver":           mark("merge"),
		"protocol.ext.allow":       "always",
		"remote.origin.url":        "ext::sh -c " + "'" + strings.ReplaceAll(mark("ext"), "'", "") + "'",
		"remote.origin.uploadpack": mark("uploadpack"),
		"gc.auto":                  "1",
		"core.hooksPath":           filepath.Join(d, "hooks"),
	} {
		git(t, d, "config", k, v)
	}
	if err := os.WriteFile(filepath.Join(d, ".git", "info", "attributes"), []byte("* diff=x filter=x merge=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"pre-commit", "post-checkout", "post-index-change", "reference-transaction", "fsmonitor-watchman", "post-merge", "pre-auto-gc"} {
		if err := os.WriteFile(filepath.Join(d, "hooks", h), []byte("#!/bin/sh\n"+mark("hook-"+h)+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, d, "sub/f", "2")
	write(t, d, "untracked", "x")
	r := verdict(t, d)
	if r.Clean() {
		t.Errorf("Check = %+v: clean although sub/f was edited", r)
	}
	ran, err := filepath.Glob(filepath.Join(d, ".git", "RAN-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ran) != 0 {
		t.Errorf("configured commands ran inside Check: %q", ran)
	}
}

func mkfifo(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o644); err != nil {
		t.Skipf("no mkfifo: %v", err)
	}
}

// `git ls-files --others` does not list a FIFO, and does not list a regular file
// named .git inside a tracked directory: Check walks the worktree itself.
func TestOddEntriesAreDirty(t *testing.T) {
	cases := map[string]func(t *testing.T, d string){
		"FIFO beside a tracked file":     func(t *testing.T, d string) { mkfifo(t, filepath.Join(d, "sub", "evil.go")) },
		"FIFO at the top":                func(t *testing.T, d string) { mkfifo(t, filepath.Join(d, "evil")) },
		"regular file named .git in sub": func(t *testing.T, d string) { write(t, d, "sub/.git", "gitdir: /x") },
		"directory named .git in sub":    func(t *testing.T, d string) { _ = os.MkdirAll(filepath.Join(d, "sub", ".git"), 0o755) },
		"symlink named .git in sub":      func(t *testing.T, d string) { _ = os.Symlink("f", filepath.Join(d, "sub", ".git")) },
		"regular file named .GIT in sub": func(t *testing.T, d string) { write(t, d, "sub/.GIT", "gitdir: /x") },
		"file under .GIT in sub":         func(t *testing.T, d string) { writeDeep(t, d, "sub/.GIT/evil.go", "x") },
		"file deep under new/.Git":       func(t *testing.T, d string) { writeDeep(t, d, "new/.Git/deep/evil.go", "x") },
		"ignorable code point in .git":   func(t *testing.T, d string) { writeDeep(t, d, "sub/.g\u200cit/evil.go", "x") },
		"NTFS short name git~1":          func(t *testing.T, d string) { writeDeep(t, d, "sub/GIT~1/evil.go", "x") },
		"FIFO inside an untracked directory": func(t *testing.T, d string) {
			_ = os.Mkdir(filepath.Join(d, "u"), 0o755)
			mkfifo(t, filepath.Join(d, "u", "p"))
		},
		"FIFO where a tracked file is stored": func(t *testing.T, d string) { _ = os.Remove(filepath.Join(d, "g")); mkfifo(t, filepath.Join(d, "g")) },
	}
	for name, prep := range cases {
		t.Run(name, func(t *testing.T) {
			d := secRepo(t)
			cleanWant(t, d, true, "before")
			prep(t, d)
			cleanWant(t, d, false, name)
		})
	}
}

// The walk reports exactly the odd entries, never enters a symlink, the top
// .git, a gitlink or an allowed directory, and is bounded.
func TestOddWalk(t *testing.T) {
	d := t.TempDir()
	mk := func(p string) { _ = os.MkdirAll(filepath.Join(d, filepath.FromSlash(p)), 0o755) }
	mk(".git")
	mk("a/b")
	mk("bin")
	mk("link")
	mk("elsewhere")
	mkfifo(t, filepath.Join(d, "bin", "ignored-pipe")) // allowed directory: not entered
	write(t, d, "link/.git", "x")                      // gitlink: left to its own check
	mkfifo(t, filepath.Join(d, "a", "b", "p"))
	write(t, d, "a/.git", "x")
	if err := os.Symlink("../elsewhere", filepath.Join(d, "a", "s")); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(d, "elsewhere", "q"))
	_ = os.Remove(filepath.Join(d, "elsewhere", "q")) // reached only through the symlink: must not matter
	odd, err := Odd(d, []Entry{{Mode: "160000", Path: "link"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(odd, ","), "a/.git,a/b/p"; got != want {
		t.Errorf("Odd = %q, want %q", got, want)
	}
	old := MaxTracked
	MaxTracked = 2
	defer func() { MaxTracked = old }()
	if _, err := Odd(d, nil); err == nil || !strings.Contains(err.Error(), "more than 2 entries") || !strings.Contains(err.Error(), `(at "`) {
		t.Errorf("Odd over more than MaxTracked entries: error = %v", err)
	}
	MaxTracked = old
	if os.Getuid() != 0 {
		if err := os.Chmod(filepath.Join(d, "a", "b"), 0); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(filepath.Join(d, "a", "b"), 0o755) }()
		_, err := Odd(d, nil)
		if err == nil || !strings.Contains(err.Error(), "a/b") || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("an unreadable directory: error = %v; want one naming a/b wrapping ErrPermission", err)
		}
	}
}

// A directory that cannot be read is an error of Check, never a clean answer.
func TestCheckFailsOnAnUnreadableDirectory(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every directory")
	}
	d := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(d, "a", "b"), 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(filepath.Join(d, "a", "b"), 0o755) }()
	none := answer{}
	if r, err := Check(d, fake(d, nil, none, none, none)); err == nil {
		t.Errorf("Check = %+v, nil; want an error", r)
	}
}

// writeDeep writes a file, creating its directories.
func writeDeep(t *testing.T, d, rel, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(d, rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, d, rel, body)
}

func TestIsDotGit(t *testing.T) {
	for name, want := range map[string]bool{
		".git": true, ".GIT": true, ".Git": true, ".g\u200cit": true, ".\ufeffgit": true,
		"GIT~1": true, "git~1": true,
		".gitignore": false, ".gitx": false, "git": false, "git~2": false, ".gi": false, "": false,
		".g\u00e9it": false,
	} {
		if got := isDotGit(name); got != want {
			t.Errorf("isDotGit(%q) = %v, want %v", name, got, want)
		}
	}
}
