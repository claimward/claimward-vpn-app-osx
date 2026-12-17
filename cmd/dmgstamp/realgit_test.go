// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// git runs the real git in dir with a fixed identity.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// repo makes a repository with the committed file f (content "1") and
// makes it the working directory.
func repo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	d := t.TempDir()
	git(t, d, "init", "-q")
	if err := os.WriteFile(filepath.Join(d, "f"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, d, "add", "f")
	git(t, d, "commit", "-q", "-m", "f")
	t.Chdir(d)
	return d
}

func wantState(t *testing.T, want string) {
	t.Helper()
	if got, err := state(execGit); err != nil || got != want {
		t.Errorf("state = %q, %v; want %q", got, err, want)
	}
}

// An fsmonitor that reports nothing changed makes a plain `git status` call a
// modified tracked file clean; the stamp must not believe it.
func TestFsmonitorCannotHideAChange(t *testing.T) {
	d := repo(t)
	yes, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true(1)")
	}
	git(t, d, "config", "core.fsmonitor", yes)
	git(t, d, "config", "core.fsmonitorHookVersion", "1")
	git(t, d, "status", "--porcelain") // records the fsmonitor token in the index
	if err := os.WriteFile("f", []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := git(t, d, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Skipf("this git does not let the hook hide the change (status %q): no premise", st)
	}
	wantState(t, "dirty")
}

// GIT_DIR in the environment points git at another repository; a clean one
// must not answer for the working directory.
func TestInheritedGitDirIsIgnored(t *testing.T) {
	d := repo(t)
	if err := os.WriteFile("f", []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	git(t, other, "init", "-q")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "i")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	wantState(t, "dirty")
	if out, _, err := execGit("rev-parse", "--show-toplevel"); err != nil || strings.TrimSpace(out) == "" ||
		!strings.HasSuffix(strings.TrimSpace(out), filepath.Base(d)) {
		t.Errorf("git looked at %q, %v; want the repository of the working directory %s", out, err, d)
	}
}

// A stray source file hidden by .git/info/exclude is not in `git status`, but
// it would be built: the stamp is dirty. A .gitignore'd file (dist/) is not.
func TestExcludeFileCannotHideAnUntrackedFile(t *testing.T) {
	d := repo(t)
	if err := os.WriteFile(filepath.Join(d, ".gitignore"), []byte("dist/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, d, "add", ".gitignore")
	git(t, d, "commit", "-q", "-m", "ignore")
	if err := os.MkdirAll(filepath.Join(d, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "dist", "a.dmg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantState(t, "clean")
	if err := os.WriteFile(filepath.Join(d, "stray.go"), []byte("package x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, ".git", "info", "exclude"), []byte("*.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := git(t, d, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("git status shows %q: the premise of this test is gone", st)
	}
	wantState(t, "dirty")
}

// An untracked .gitignore hides itself and its neighbours from git status and
// from --exclude-per-directory, yet `go build ./...` compiles evil.go.
func TestUntrackedGitignoreCannotHideFiles(t *testing.T) {
	for name, rules := range map[string]string{
		"star":         "*\n",
		"names itself": ".gitignore\nevil.go\n",
	} {
		t.Run(name, func(t *testing.T) {
			d := repo(t)
			wantState(t, "clean")
			pkg := filepath.Join(d, "pkg")
			if err := os.Mkdir(pkg, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkg, ".gitignore"), []byte(rules), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkg, "evil.go"), []byte("package pkg"), 0o644); err != nil {
				t.Fatal(err)
			}
			if st := git(t, d, "status", "--porcelain"); strings.TrimSpace(st) != "" {
				t.Fatalf("git status shows %q: the premise of this test is gone", st)
			}
			wantState(t, "dirty")
		})
	}
}

// The build outputs are allowed; the same name deeper in the tree is not.
func TestBuildOutputsAreAllowedElsewhereNot(t *testing.T) {
	d := repo(t)
	for _, p := range []string{"bin/app", "dist/Claimward.app/x", ".task/checksum/a"} {
		if err := os.MkdirAll(filepath.Join(d, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, p), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wantState(t, "clean")
	if err := os.MkdirAll(filepath.Join(d, "src", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "src", "dist", "a.go"), []byte("package x"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantState(t, "dirty")
}

// core.worktree points git at another tree: `git -C d` is then not about d.
func TestCoreWorktreeIsRefused(t *testing.T) {
	d := repo(t)
	other := t.TempDir()
	git(t, d, "config", "core.worktree", other)
	if got, err := state(execGit); err == nil {
		t.Errorf("state = %q, nil; want an error (core.worktree)", got)
	}
}

// From a subdirectory git lists only that directory: refused.
func TestSubdirectoryIsRefused(t *testing.T) {
	d := repo(t)
	sub := filepath.Join(d, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if got, err := state(execGit); err == nil {
		t.Errorf("state = %q, nil; want an error (not the top of the worktree)", got)
	}
}

// A sparse checkout leaves tracked files out of the worktree under
// skip-worktree: the stamp is dirty.
func TestSparseCheckoutIsDirty(t *testing.T) {
	d := repo(t)
	if err := os.WriteFile(filepath.Join(d, "g"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, d, "add", "g")
	git(t, d, "commit", "-q", "-m", "g")
	git(t, d, "sparse-checkout", "set", "--no-cone", "g")
	wantState(t, "dirty")
}
