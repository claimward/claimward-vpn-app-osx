// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// git runs the real git in dir with a fixed identity (and no fsmonitor, so the
// helper never trusts a cache itself).
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	c.Env = Env(os.Environ())
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// realRepo makes a repository whose only commit holds the file f ("1").
func realRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	d := t.TempDir()
	git(t, d, "init", "-q")
	write(t, d, "f", "1")
	git(t, d, "add", "f")
	git(t, d, "commit", "-q", "-m", "f")
	return d
}

func write(t *testing.T, d, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(d, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// verdict is Check's answer on the real worktree d.
func verdict(t *testing.T, d string) Report {
	t.Helper()
	r, err := Check(d, func(args ...string) (string, int, error) { return Run(d, args...) })
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return r
}

// plainStatus is what a stat-trusting `git status` says, with no defence.
func plainStatus(t *testing.T, d string) string {
	t.Helper()
	return strings.TrimSpace(git(t, d, "status", "--porcelain", "--untracked-files=no"))
}

// aged gives f an old modification time and re-records it in the index, so the
// entry is no longer racy: the index file is newer than the file by far.
func aged(t *testing.T, d string) time.Time {
	t.Helper()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(d, "f"), old, old); err != nil {
		t.Fatal(err)
	}
	git(t, d, "update-index", "--refresh")
	return old
}

// The cached stat data of an index entry is all that a stat-trusting git
// compares: a same-size rewrite that gives the file back its recorded mtime
// (touch -r; and the ctime is ignored with core.trustctime=false, as on file
// systems that cannot keep it stable) matches the entry, and git status calls
// the file clean although its content is not the committed one
// (Documentation/technical/racy-git: only an entry whose mtime is not older
// than the index's is compared by content).
func TestSameSizeRewriteWithRestoredStatIsDirty(t *testing.T) {
	d := realRepo(t)
	git(t, d, "config", "core.trustctime", "false")
	old := aged(t, d)
	write(t, d, "f", "2")
	if err := os.Chtimes(filepath.Join(d, "f"), old, old); err != nil {
		t.Fatal(err)
	}
	if st := plainStatus(t, d); st != "" {
		t.Skipf("git status sees the change (%q): no premise", st)
	}
	if r := verdict(t, d); r.Clean() {
		t.Errorf("Check = %+v: clean although f holds \"2\", not the committed \"1\"", r)
	}
}

func cleanWant(t *testing.T, d string, want bool, what string) {
	t.Helper()
	if r := verdict(t, d); r.Clean() != want {
		t.Errorf("%s: Check = %+v, Clean() = %v; want %v", what, r, r.Clean(), want)
	}
}

// A lying fsmonitor lets git refresh the index without reading the file; the
// verdict must still be dirty when it is asked with the fsmonitor off, in every
// run (the sequence used to fail about 1 time in 40).
func TestFsmonitorSequenceIsAlwaysDirty(t *testing.T) {
	yes, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true(1)")
	}
	for i := 0; i < 20; i++ {
		d := realRepo(t)
		git(t, d, "config", "core.fsmonitor", yes)
		git(t, d, "config", "core.fsmonitorHookVersion", "1")
		git(t, d, "status", "--porcelain")
		write(t, d, "f", "2")
		git(t, d, "status", "--porcelain")
		cleanWant(t, d, false, "after a hidden rewrite")
	}
}

func TestUnmodifiedRepositoryIsClean(t *testing.T) {
	cleanWant(t, realRepo(t), true, "fresh commit")
}

func TestDeletedFileIsDirty(t *testing.T) {
	d := realRepo(t)
	if err := os.Remove(filepath.Join(d, "f")); err != nil {
		t.Fatal(err)
	}
	cleanWant(t, d, false, "deleted")
}

func TestExecutableBitChangeIsDirty(t *testing.T) {
	d := realRepo(t)
	if err := os.Chmod(filepath.Join(d, "f"), 0o755); err != nil {
		t.Fatal(err)
	}
	cleanWant(t, d, false, "chmod +x")
}

func TestSymlinks(t *testing.T) {
	d := realRepo(t)
	if err := os.Symlink("aa", filepath.Join(d, "l")); err != nil {
		t.Fatal(err)
	}
	git(t, d, "add", "l")
	git(t, d, "commit", "-q", "-m", "l")
	cleanWant(t, d, true, "unchanged symlink")
	if err := os.Remove(filepath.Join(d, "l")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bb", filepath.Join(d, "l")); err != nil { // same length, other target
		t.Fatal(err)
	}
	cleanWant(t, d, false, "retargeted symlink")
	if err := os.Remove(filepath.Join(d, "l")); err != nil {
		t.Fatal(err)
	}
	write(t, d, "l", "aa") // a regular file where a symlink is recorded
	cleanWant(t, d, false, "symlink replaced by a file")
}

func TestGitlinkIsLeftToStatus(t *testing.T) {
	d := realRepo(t)
	sub := filepath.Join(d, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, sub, "init", "-q")
	git(t, sub, "commit", "-q", "--allow-empty", "-m", "s")
	git(t, d, "add", "sub")
	git(t, d, "commit", "-q", "-m", "sub")
	cleanWant(t, d, true, "clean gitlink")
	git(t, sub, "commit", "-q", "--allow-empty", "-m", "s2")
	cleanWant(t, d, false, "gitlink moved")
}

// #62's verdicts: a skip-worktree or assume-unchanged file is dirty, whatever
// its content.
func TestSkipWorktreeAndAssumeUnchangedStayDirty(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		d := realRepo(t)
		git(t, d, "update-index", flag, "f")
		cleanWant(t, d, false, flag+" unmodified")
	}
}

// No clean filter runs: the raw bytes are compared, so a filter that answers
// the committed blob whatever the file holds cannot make an edit read clean.
func TestCleanFilterCannotHideAnEdit(t *testing.T) {
	d := realRepo(t)
	if err := os.WriteFile(filepath.Join(d, ".git", "info", "attributes"), []byte("* filter=orig\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, d, "config", "filter.orig.clean", "git cat-file blob HEAD:%f")
	write(t, d, "f", "2") // same size as the committed "1"
	if st := plainStatus(t, d); st != "" {
		t.Logf("git status already sees the change (%q)", st)
	}
	cleanWant(t, d, false, "same-size edit behind a clean filter")
}

// A CRLF file under a text attribute is not the committed LF blob: the raw
// bytes differ, and the verdict fails safe to dirty.
func TestCRLFUnderTextAttributeIsDirty(t *testing.T) {
	d := realRepo(t)
	if err := os.WriteFile(filepath.Join(d, ".git", "info", "attributes"), []byte("t.txt text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, d, "t.txt", "a\nb\n")
	git(t, d, "add", "t.txt")
	git(t, d, "commit", "-q", "-m", "t")
	cleanWant(t, d, true, "LF file")
	write(t, d, "t.txt", "a\r\nb\r\n")
	cleanWant(t, d, false, "CRLF on disk, LF committed")
}

// refs/replace must not change what HEAD is: after `git replace A B` a plain
// git status compares with B, and calls a worktree holding B's files clean.
func TestReplaceObjectsAreIgnored(t *testing.T) {
	d := realRepo(t) // commit A: f = "1"
	a := strings.TrimSpace(git(t, d, "rev-parse", "HEAD"))
	write(t, d, "f", "2")
	git(t, d, "commit", "-q", "-a", "-m", "B")
	b := strings.TrimSpace(git(t, d, "rev-parse", "HEAD"))
	git(t, d, "reset", "-q", "--hard", a)
	write(t, d, "f", "2")
	git(t, d, "add", "f")
	git(t, d, "replace", a, b)
	if st := plainStatus(t, d); st != "" {
		t.Skipf("git status sees the change (%q): no premise", st)
	}
	cleanWant(t, d, false, "worktree holds B's content, HEAD is A (replaced by B)")
}

// core.fileMode=false hides a chmod from git status; Check must not.
func TestFileModeFalseDoesNotHideChmod(t *testing.T) {
	d := realRepo(t)
	git(t, d, "config", "core.fileMode", "false")
	if err := os.Chmod(filepath.Join(d, "f"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := plainStatus(t, d); st != "" {
		t.Skipf("git status sees the chmod (%q): no premise", st)
	}
	cleanWant(t, d, false, "chmod 755 with core.fileMode=false")
}

// Run stops git and fails when it writes more than MaxOutput bytes.
func TestRunBoundsItsOutput(t *testing.T) {
	d := realRepo(t)
	old := MaxOutput
	MaxOutput = 1024
	defer func() { MaxOutput = old }()
	done := make(chan error, 1)
	go func() {
		_, _, err := Run(d, "-c", "alias.big=!yes", "big")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "bytes of output") {
			t.Errorf("Run err = %v; want the output bound error", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return: the output is not bounded")
	}
	if out, code, err := Run(d, "rev-parse", "--is-inside-work-tree"); err != nil || code != 0 || out != "true\n" {
		t.Errorf("a small answer = %q, %d, %v", out, code, err)
	}
}

// More paths than one hash-object call takes still all get compared, and the
// rewritten one is found among them.
func TestManyPathsAreBatched(t *testing.T) {
	d := realRepo(t)
	name := func(i int) string { return strings.Repeat("n", 60) + strconv.Itoa(i) }
	const n = 2500 // ~165 KB of names: three batches
	for i := 0; i < n; i++ {
		write(t, d, name(i), "x")
	}
	git(t, d, "add", "-A")
	git(t, d, "commit", "-q", "-m", "many")
	cleanWant(t, d, true, "many files")
	write(t, d, name(n-1), "y")
	ls := git(t, d, "ls-files", "-s", "-z")
	mod, err := ContentModified(d, func(args ...string) (string, int, error) { return Run(d, args...) }, ls)
	if err != nil || len(mod) != 1 || mod[0] != name(n-1) {
		t.Errorf("ContentModified = %q, %v; want just %q", mod, err, name(n-1))
	}
}

// The index is read, never written: the verdict leaves the file untouched.
func TestCheckDoesNotWriteTheIndex(t *testing.T) {
	d := realRepo(t)
	before, err := os.ReadFile(filepath.Join(d, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	verdict(t, d)
	after, _ := os.ReadFile(filepath.Join(d, ".git", "index"))
	if string(before) != string(after) {
		t.Error("Check wrote the index")
	}
}

// A grandchild that keeps git's output pipe open must not keep Run blocked
// after the timeout has killed git.
func TestRunReturnsAfterTimeoutDespiteAGrandchild(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep(1)")
	}
	oldT, oldW := Timeout, WaitDelay
	Timeout, WaitDelay = 200*time.Millisecond, 200*time.Millisecond
	defer func() { Timeout, WaitDelay = oldT, oldW }()
	start := time.Now()
	_, _, err := Run(t.TempDir(), "-c", "alias.hang=!sleep 4", "hang")
	if err == nil {
		t.Error("Run succeeded; want a timeout error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Run returned after %v, held by the grandchild", d)
	}
}

func TestContentModifiedRefusals(t *testing.T) {
	d := t.TempDir()
	write(t, d, "a", "x")
	sha1id := strings.Repeat("0", 40)
	never := func(args ...string) (string, int, error) { t.Fatalf("git ran: %v", args); return "", 0, nil }
	for name, tc := range map[string]struct {
		ls   string
		run  Runner
		max  int
		want string
	}{
		"bad record":      {"H a\x00", never, 0, "unreadable"},
		"short fields":    {"100644 " + sha1id + "\ta\x00", never, 0, "unreadable"},
		"odd id length":   {"120000 " + strings.Repeat("0", 41) + " 0\tl\x00", never, 0, "neither SHA-1"},
		"too many":        {"100644 " + sha1id + " 0\ta\x00100644 " + sha1id + " 0\ta\x00", never, 1, "more than"},
		"hash fails":      {"100644 " + sha1id + " 0\ta\x00", func(...string) (string, int, error) { return "", 128, nil }, 0, "exited 128"},
		"hash short":      {"100644 " + sha1id + " 0\ta\x00", func(...string) (string, int, error) { return "a\nb\n", 0, nil }, 0, "answered"},
		"hash cannot run": {"100644 " + sha1id + " 0\ta\x00", func(...string) (string, int, error) { return "", 0, errors.New("boom") }, 0, "boom"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.max > 0 {
				old := MaxTracked
				MaxTracked = tc.max
				defer func() { MaxTracked = old }()
			}
			if tc.want == "neither SHA-1" {
				if err := os.Symlink("t", filepath.Join(d, "l")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ContentModified(d, tc.run, tc.ls); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v; want one containing %q", err, tc.want)
			}
		})
	}
	t.Run("unmerged", func(t *testing.T) {
		mod, err := ContentModified(d, never, "100644 "+sha1id+" 2\ta\x00")
		if err != nil || len(mod) != 1 {
			t.Errorf("= %q, %v; want the unmerged path", mod, err)
		}
	})
}

// A batch that fills up mid-scan is hashed at once, and its failure ends the
// scan: it must not be left for a later, luckier batch to mask.
func TestContentModifiedFailureOfAFullBatchIsAnError(t *testing.T) {
	d := t.TempDir()
	zero := strings.Repeat("0", 40)
	var ls strings.Builder
	for i := 0; ls.Len() < 2*maxBatchBytes; i++ {
		name := strings.Repeat("n", 240) + strconv.Itoa(i)
		write(t, d, name, "x")
		ls.WriteString("100644 " + zero + " 0\t" + name + "\x00")
	}
	calls := 0
	run := func(args ...string) (string, int, error) {
		calls++
		if calls == 1 {
			return "", 128, nil
		}
		return strings.Repeat(zero+"\n", len(args)-2), 0, nil
	}
	if _, err := ContentModified(d, run, ls.String()); err == nil || !strings.Contains(err.Error(), "exited 128") {
		t.Errorf("err = %v; want the first batch's failure", err)
	}
}

// Check passes on the failures of the two commands it added.
func TestCheckStageFailuresAreErrors(t *testing.T) {
	d := t.TempDir()
	base := fake(d, nil, answer{}, answer{}, answer{})
	stage := func(out string, code int, err error) Runner {
		return func(args ...string) (string, int, error) {
			if args[0] == "ls-files" {
				for _, x := range args {
					if x == "-s" {
						return out, code, err
					}
				}
			}
			return base(args...)
		}
	}
	for name, tc := range map[string]struct {
		run  Runner
		want string
	}{
		"stage exit":   {stage("", 128, nil), "git ls-files -s exited 128"},
		"stage run":    {stage("", 0, errors.New("boom")), "git ls-files -s: boom"},
		"stage record": {stage("garbage\x00", 0, nil), "unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Check(d, tc.run); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v; want one containing %q", err, tc.want)
			}
		})
	}
}
