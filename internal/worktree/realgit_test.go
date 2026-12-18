// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git's own checksum
	"encoding/hex"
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
	c.Env = fixtureEnv()
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// fixtureEnv is the environment without any GIT_ variable, so a fixture is
// built in the directory it is given, whatever the caller exported. (git is
// used to BUILD fixtures only; the package itself never runs it.)
func fixtureEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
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
	r, err := Check(d)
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

// A gitlink is clean only when the submodule is at the committed commit AND is
// itself a clean worktree (submoduleClean checks both).
func TestGitlinkIsCleanOnlyForACleanSubmoduleAtTheRecordedCommit(t *testing.T) {
	d := realRepo(t)
	sub := filepath.Join(d, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, sub, "init", "-q")
	write(t, sub, "s.txt", "s")
	git(t, sub, "add", "s.txt")
	git(t, sub, "commit", "-q", "-m", "s")
	git(t, d, "add", "sub")
	git(t, d, "commit", "-q", "-m", "sub")
	cleanWant(t, d, true, "clean gitlink")
	write(t, sub, "s.txt", "t")
	cleanWant(t, d, false, "tracked file edited inside the submodule")
	write(t, sub, "s.txt", "s")
	cleanWant(t, d, true, "submodule restored")
	write(t, sub, "extra", "x")
	cleanWant(t, d, false, "untracked file inside the submodule")
	_ = os.Remove(filepath.Join(sub, "extra"))
	mkfifo(t, filepath.Join(sub, "pipe"))
	cleanWant(t, d, false, "FIFO inside the submodule")
	_ = os.Remove(filepath.Join(sub, "pipe"))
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
// bytes differ, so the verdict fails safe to dirty and counts the file as
// Modified (a git that normalises line endings could call it clean).
func TestCRLFUnderTextAttributeCountsAsModified(t *testing.T) {
	d := realRepo(t)
	if err := os.WriteFile(filepath.Join(d, ".git", "info", "attributes"), []byte("t.txt text eol=lf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, d, "config", "core.autocrlf", "input")
	write(t, d, "t.txt", "a\nb\n")
	git(t, d, "add", "t.txt")
	git(t, d, "commit", "-q", "-m", "t")
	cleanWant(t, d, true, "LF file")
	write(t, d, "t.txt", "a\r\nb\r\n")
	t.Logf("plain git status says %q", plainStatus(t, d))
	cleanWant(t, d, false, "CRLF on disk, LF committed")
	if r := verdict(t, d); r.Modified != 1 {
		t.Errorf("Check = %+v: want the CRLF file counted as Modified", r)
	}
}

// secRepo makes a repository with sub/f and g, committed, in a durable
// directory under the test's own temporary directory.
func secRepo(t *testing.T) string {
	t.Helper()
	d := realRepo(t)
	if err := os.Mkdir(filepath.Join(d, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, d, "sub/f", "7") // a blob no other file shares: a patch of its id touches one entry
	write(t, d, "g", "g")
	git(t, d, "add", ".")
	git(t, d, "commit", "-q", "-m", "A")
	return d
}

// blobHex is the object id of a blob holding data.
func blobHex(data string) string { return blobID([]byte(data)) }

const zeroID = "0000000000000000000000000000000000000000"

// patchFile replaces every occurrence of the raw bytes old by new in the git
// file p (an index or a commit-graph) and rewrites its trailing SHA-1 checksum.
func patchFile(t *testing.T, p string, old, new []byte) int {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	n := bytes.Count(b[:len(b)-20], old)
	body := bytes.ReplaceAll(b[:len(b)-20], old, new)
	sum := sha1.Sum(body) //nolint:gosec // git's own checksum
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(body, sum[:]...), 0o644); err != nil {
		t.Fatal(err)
	}
	return n
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An index entry rewritten to name the blob of the modified content, with the
// cache-tree extension untouched, makes `git status` skip the subtree. The
// index is compared with HEAD's tree entry by entry, never through its
// cache-tree, so the entry no longer being HEAD's makes the tree dirty.
func TestForgedIndexBehindCacheTreeIsDirty(t *testing.T) {
	d := secRepo(t)
	git(t, d, "read-tree", "HEAD") // primes a complete cache-tree
	if n := patchFile(t, filepath.Join(d, ".git", "index"), unhex(t, blobHex("7")), unhex(t, blobHex("2"))); n == 0 {
		t.Fatal("the index holds no entry to forge")
	}
	write(t, d, "sub/f", "2")
	if st := plainStatus(t, d); st != "" {
		t.Skipf("git status sees the change (%q): no premise", st)
	}
	r := verdict(t, d)
	if r.Clean() || r.Changed == 0 {
		t.Errorf("Check = %+v: a forged index entry must read as differing from HEAD", r)
	}
	// With the working tree back at HEAD's content the forged entry alone
	// still makes it dirty.
	write(t, d, "sub/f", "7")
	if r := verdict(t, d); r.Clean() {
		t.Errorf("Check = %+v: clean with a forged index entry", r)
	}
}

// A commit-graph naming another root tree for HEAD must be ignored: HEAD's tree
// is the real one, so a worktree and index holding the other commit's content
// are dirty. This is a guard on the verdict: the reader opens the commit object
// itself and has no code that reads a commit-graph.
func TestForgedCommitGraphIsIgnored(t *testing.T) {
	d := secRepo(t)
	a := strings.TrimSpace(git(t, d, "rev-parse", "HEAD^{tree}"))
	git(t, d, "checkout", "-q", "-b", "b")
	write(t, d, "sub/f", "2")
	git(t, d, "commit", "-q", "-am", "B")
	b := strings.TrimSpace(git(t, d, "rev-parse", "HEAD^{tree}"))
	git(t, d, "checkout", "-q", "-")
	git(t, d, "commit-graph", "write", "--reachable")
	if n := patchFile(t, filepath.Join(d, ".git", "objects", "info", "commit-graph"), unhex(t, a), unhex(t, b)); n == 0 {
		t.Fatal("the commit-graph holds no root tree id to forge")
	}
	git(t, d, "read-tree", "b")
	write(t, d, "sub/f", "2")
	// Premise (git 2.54): the forged graph makes a plain `git status` read the
	// other commit's tree; if it no longer does, the verdict below still holds.
	t.Logf("plain git status with the forged graph: %q", plainStatus(t, d))
	if r := verdict(t, d); r.Clean() {
		t.Errorf("Check = %+v: clean although HEAD's real tree holds sub/f = \"7\"", r)
	}
}

// A clean filter from .git/config and .git/info/attributes is code: it must
// not run during Check (it ran inside `git status`), and the file it would
// have restored stays as found, so the tree reads dirty.
func TestCleanFilterIsNeverRun(t *testing.T) {
	d := secRepo(t)
	marker := filepath.Join(d, ".git", "FILTER-RAN")
	git(t, d, "config", "filter.x.clean", "cat >/dev/null; touch .git/FILTER-RAN; printf 1")
	if err := os.WriteFile(filepath.Join(d, ".git", "info", "attributes"), []byte("sub/f filter=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, d, "sub/f", "2")
	r := verdict(t, d)
	if _, err := os.Stat(marker); err == nil {
		t.Error("the clean filter ran inside Check")
	}
	if r.Clean() {
		t.Errorf("Check = %+v: clean although sub/f was edited", r)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "sub", "f")); string(b) != "2" {
		t.Errorf("sub/f = %q: Check changed the worktree", b)
	}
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

// Many files are all compared, and the rewritten one is found among them.
func TestManyPathsAreCompared(t *testing.T) {
	d := realRepo(t)
	name := func(i int) string { return strings.Repeat("n", 60) + strconv.Itoa(i) }
	const n = 2500
	for i := 0; i < n; i++ {
		write(t, d, name(i), "x")
	}
	git(t, d, "add", "-A")
	git(t, d, "commit", "-q", "-m", "many")
	cleanWant(t, d, true, "many files")
	write(t, d, name(n-1), "y")
	if r := verdict(t, d); r.Modified != 1 {
		t.Errorf("Check = %+v; want exactly the one rewritten file Modified", r)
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

// The index must be HEAD's tree entry for entry: an unmerged entry, a path on
// one side only, another mode or another object id all differ.
func TestIndexDiffers(t *testing.T) {
	a := Entry{Mode: "100644", OID: zeroID, Stage: "0", Path: "a"}
	for name, tc := range map[string]struct {
		tree, stage []Entry
		want        int
	}{
		"equal":      {[]Entry{a}, []Entry{a}, 0},
		"unmerged":   {[]Entry{a}, []Entry{{Mode: "100644", OID: zeroID, Stage: "2", Path: "a"}}, 1},
		"added":      {nil, []Entry{a}, 1},
		"removed":    {[]Entry{a}, nil, 1},
		"other oid":  {[]Entry{a}, []Entry{{Mode: "100644", OID: strings.Repeat("1", 40), Stage: "0", Path: "a"}}, 1},
		"other mode": {[]Entry{a}, []Entry{{Mode: "100755", OID: zeroID, Stage: "0", Path: "a"}}, 1},
	} {
		if got := IndexDiffers(tc.tree, tc.stage); len(got) != tc.want {
			t.Errorf("%s: IndexDiffers = %q; want %d path(s)", name, got, tc.want)
		}
	}
}
