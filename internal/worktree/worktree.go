// SPDX-License-Identifier: BSD-3-Clause

// Package worktree decides whether a git worktree equals HEAD. Hardening:
// compare against the HEAD tree, never run filters, ignore the commit-graph.
// It covers exactly these ways of making `git status` say "clean":
//
//   - a tracked file marked `--skip-worktree` or `--assume-unchanged` (so also
//     a sparse checkout) is reported unchanged whatever its content: read with
//     `ls-files -v`, any tag but a plain `H` counts;
//   - `core.fsmonitor` and the untracked cache answer from a cache: git runs
//     with both off;
//   - GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE... inherited from the environment
//     point git at another repository: they are scrubbed and git runs with
//     `-C <dir>`;
//   - `core.worktree`, or a directory below the top of the worktree, make git
//     look at another tree or at a part of it: `rev-parse --show-toplevel`
//     must be the very directory asked about, or Check is an error;
//   - a cached stat that matches a rewritten file, or an index entry that was
//     rewritten to name the blob of the modified content (git status skips a
//     subtree its cache-tree extension says equals HEAD's): neither the stat
//     data nor the index is trusted. The committed tree is read with
//     `git ls-tree -r HEAD`, the index must list exactly the same paths, modes
//     and object ids (stage 0), and every file on disk is hashed raw and
//     compared with HEAD's object id;
//   - a clean filter (`filter.<driver>.clean` from .git/config with
//     .git/info/attributes) is code that would run inside `git status`: Check
//     never runs `git status` or anything else that applies attributes, and the
//     files are hashed with `git hash-object --no-filters`;
//   - a forged commit-graph could name another root tree for HEAD:
//     `core.commitGraph=false` on every git call;
//   - refs/replace objects would let a replaced HEAD read as the commit it was
//     replaced by: every git call runs with --no-replace-objects;
//   - core.fileMode=false would hide a chmod: it is forced to true, and the
//     executable bit of every file on disk is compared with HEAD's mode;
//   - a promisor remote and a missing object make git fetch lazily, running
//     remote.<name>.uploadpack from .git/config: `--no-lazy-fetch` and
//     GIT_NO_LAZY_FETCH=1 on every call, so a missing object is an error;
//   - `git ls-files --others` lists neither a FIFO/device/socket nor a `.git`
//     entry inside a tracked directory: Odd walks the worktree with lstat;
//   - any untracked file, whatever hides it (.gitignore files, which may
//     themselves be untracked, .git/info/exclude, core.excludesFile): the
//     untracked files are listed with no exclusion source at all, and only
//     AllowedUntracked (the build outputs bin/, dist/, .task/) may be present.
//
// It does not cover: the content of the allowed directories, the integrity of
// the object database itself (a rewritten object file), or anything changed
// after Check returned. A gitlink (submodule) is clean only if the submodule
// is itself a clean worktree at the committed commit. A git that cannot answer
// is an error, never "clean".
package worktree

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // git's own object id, not a security use
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Timeout bounds every git command run by Run.
var Timeout = 2 * time.Minute

// WaitDelay is how long Run waits, after Timeout has killed git, for git's
// output pipe to close: a grandchild (a filter, a hook) that inherited it
// would otherwise keep Run blocked long after the deadline (os/exec Cmd.WaitDelay).
var WaitDelay = 5 * time.Second

// AllowedUntracked are the top-level directories the build writes; untracked
// files inside them do not make a worktree dirty. Anything else untracked does.
var AllowedUntracked = []string{"bin/", "dist/", ".task/"}

// ConfigArgs precede every git command: no fsmonitor, no untracked cache, no
// commit-graph (a forged one could name another root tree for HEAD; see
// git-config(1) core.commitGraph), and the executable bit always compared.
var ConfigArgs = []string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.commitGraph=false", "-c", "core.fileMode=true"}

// LsTreeArgs read the committed tree: `<mode> SP <type> SP <object> TAB <path>`
// for every blob, symlink and gitlink of HEAD (git-ls-tree(1)), whatever the
// index says.
var LsTreeArgs = []string{"ls-tree", "-r", "-z", "--full-tree", "HEAD"}

// ToplevelArgs ask git for the top of the worktree it is looking at.
var ToplevelArgs = []string{"rev-parse", "--show-toplevel"}

// LsFilesArgs are the arguments of the git command whose output Hidden reads.
// `-v` tags assume-unchanged files in lowercase; `-f` would do the same for
// fsmonitor-valid files, which are not hidden, so `-f` must never be used
// (git-ls-files(1)). `-z` keeps odd file names in one record.
var LsFilesArgs = []string{"ls-files", "-v", "-z"}

// UntrackedArgs list every untracked file: with no --exclude* option git reads
// no exclusion source, so no .gitignore (tracked or not), .git/info/exclude or
// core.excludesFile hides anything.
var UntrackedArgs = []string{"ls-files", "--others", "-z"}

// Untracked returns the paths of `git ls-files --others -z` that are not
// inside an AllowedUntracked directory.
func Untracked(out string) []string {
	var paths []string
recs:
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		for _, a := range AllowedUntracked {
			if strings.HasPrefix(rec, a) {
				continue recs
			}
		}
		paths = append(paths, rec)
	}
	return paths
}

// Hidden returns the paths that the output of `git ls-files -v -z` shows with
// any tag other than a plain `H` (cached): `S` skip-worktree, a lowercase tag
// assume-unchanged (`s` is both), `M` unmerged, `R`, `C`, `K`, `?`. Only `H`
// is a tracked file that `git status` compares with the index. A record
// without a tag and a path is returned whole, since it cannot be shown
// ordinary.
func Hidden(out string) []string {
	var paths []string
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		if len(rec) > 2 && rec[0] == 'H' && rec[1] == ' ' {
			continue
		}
		paths = append(paths, rec)
	}
	return paths
}

// LsStageArgs list every index entry as `<mode> <object id> <stage>\t<path>`;
// IndexDiffers compares them with HEAD's tree.
var LsStageArgs = []string{"ls-files", "-s", "-z"}

// MaxTracked bounds the entries compared; a larger tree or index is an error
// (an unread worktree is never a clean one).
var MaxTracked = 1 << 20

// MaxDepth bounds how deep nested submodules are followed.
const MaxDepth = 4

// maxBatchBytes bounds the paths handed to one `git hash-object` call.
const maxBatchBytes = 64 << 10

// Entry is one record of `git ls-tree` or `git ls-files -s`.
type Entry struct {
	Mode  string
	OID   string
	Stage string // "0" for a tree entry
	Path  string
}

func splitRecords(out string, what string, fields int, oidAt, stageAt int) ([]Entry, error) {
	var es []Entry
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		if len(es) >= MaxTracked {
			return nil, fmt.Errorf("more than %d tracked paths: not compared", MaxTracked)
		}
		meta, path, found := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		n := len(f)
		f = append(f, "", "", "") // so that the indexing below cannot panic: the guard is what refuses
		if !found || n != fields || path == "" {
			return nil, fmt.Errorf("unreadable %s record %q", what, rec)
		}
		e := Entry{Mode: f[0], OID: f[oidAt], Stage: "0", Path: path}
		if stageAt >= 0 {
			e.Stage = f[stageAt]
		}
		es = append(es, e)
	}
	return es, nil
}

// ParseTree reads the output of `git ls-tree -r -z`.
func ParseTree(out string) ([]Entry, error) {
	return splitRecords(out, "ls-tree", 3, 2, -1)
}

// ParseStage reads the output of `git ls-files -s -z`.
func ParseStage(out string) ([]Entry, error) {
	return splitRecords(out, "ls-files -s", 3, 1, 2)
}

// IndexDiffers returns the paths where the index is not HEAD's tree: an
// unmerged entry, a path on one side only, or another mode or object id. The
// index is read entry by entry (`ls-files -s`), never through its cache-tree
// extension, which `git status` trusts to skip a subtree.
func IndexDiffers(tree, stage []Entry) []string {
	head := make(map[string]Entry, len(tree))
	for _, e := range tree {
		head[e.Path] = e
	}
	seen := make(map[string]bool, len(stage))
	diff := make(map[string]bool)
	var paths []string
	add := func(p string) {
		if !diff[p] {
			diff[p] = true
			paths = append(paths, p)
		}
	}
	for _, e := range stage {
		h, ok := head[e.Path]
		if e.Stage != "0" || !ok || h.Mode != e.Mode || h.OID != e.OID {
			add(e.Path)
			continue
		}
		seen[e.Path] = true
	}
	for _, e := range tree {
		if !seen[e.Path] {
			add(e.Path)
		}
	}
	return paths
}

// ContentModified returns the paths of HEAD's tree (output of LsTreeArgs in
// lsTree) whose file on disk is not what HEAD records. Nothing is read from the
// index and no cached stat is trusted (racy-git; a lying fsmonitor; a forged
// index), and nothing is written:
//
//   - a regular file is hashed by `git hash-object --no-filters -- <paths>`,
//     which reads the file and hashes its raw bytes (git-hash-object(1):
//     --no-filters hashes the file as is, whatever the attributes), then
//     compared with HEAD's object id. No clean filter runs: one is code taken
//     from .git/config or .git/info/attributes (gitattributes(5),
//     filter.<driver>.clean), and may answer the committed blob whatever the
//     file holds. A repository that stores a filtered or CRLF-converted
//     content therefore reads as modified: it fails safe, and this repository
//     tracks no .gitattributes. Its executable bit must be HEAD's mode
//     (100755 or 100644);
//   - a symlink is compared as git stores it, the blob of its target text,
//     hashed here with the repository's own algorithm (40 hex digits: SHA-1,
//     64: SHA-256);
//   - a path that is missing, or is no longer of the recorded kind, is modified;
//   - a gitlink (mode 160000) is modified unless the submodule is itself a
//     clean worktree whose HEAD is the recorded commit.
//
// An error is returned when git cannot hash a file or the tree is larger than
// MaxTracked.
func ContentModified(dir string, run Runner, lsTree string) ([]string, error) {
	tree, err := ParseTree(lsTree)
	if err != nil {
		return nil, err
	}
	return contentModified(dir, run, tree, 0)
}

func contentModified(dir string, run Runner, tree []Entry, depth int) ([]string, error) {
	var modified, batch []string
	var batchOID []string
	batchBytes := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		out, err := ok(run, "hash-object", append([]string{"hash-object", "--no-filters", "--"}, batch...))
		if err != nil {
			return err
		}
		ids := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(ids) != len(batch) {
			return fmt.Errorf("git hash-object answered %d ids for %d paths", len(ids), len(batch))
		}
		// padded so that a wrong count reads as a difference, never as a panic: the guard above is what refuses
		ids = append(ids, make([]string, len(batch))...)
		for i := range batch {
			if strings.TrimSpace(ids[i]) != batchOID[i] {
				modified = append(modified, batch[i])
			}
		}
		batch, batchOID, batchBytes = batch[:0], batchOID[:0], 0
		return nil
	}
	for _, e := range tree {
		path, mode, oid := e.Path, e.Mode, e.OID
		full := filepath.Join(dir, filepath.FromSlash(path))
		fi, err := os.Lstat(full)
		switch {
		case err != nil:
			modified = append(modified, path)
		case mode == "160000":
			if !fi.IsDir() || depth >= MaxDepth || !submoduleClean(full, run, path, oid, depth) {
				modified = append(modified, path)
			}
		case mode == "120000":
			if fi.Mode()&os.ModeSymlink == 0 {
				modified = append(modified, path)
				continue
			}
			target, err := os.Readlink(full)
			if err != nil {
				modified = append(modified, path)
				continue
			}
			id, err := blobID(len(oid), []byte(target))
			if err != nil {
				return nil, err
			}
			if id != oid {
				modified = append(modified, path)
			}
		case !fi.Mode().IsRegular():
			modified = append(modified, path)
		case (mode != "100644" && mode != "100755") || (fi.Mode()&0o100 != 0) != (mode == "100755"):
			modified = append(modified, path)
		default:
			batch = append(batch, path)
			batchOID = append(batchOID, oid)
			if batchBytes += len(path) + 1; batchBytes >= maxBatchBytes {
				if err := flush(); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return modified, nil
}

// submoduleClean: the submodule at path is a worktree of its own whose HEAD is
// oid and which is itself clean. Any failure to read it is "not clean".
func submoduleClean(full string, run Runner, path, oid string, depth int) bool {
	sub := func(args ...string) (string, int, error) {
		return run(append([]string{"-C", filepath.FromSlash(path)}, args...)...)
	}
	head, code, err := sub("rev-parse", "HEAD")
	if err != nil || code != 0 || strings.TrimSpace(head) != oid {
		return false
	}
	r, err := check(full, sub, depth+1)
	return err == nil && r.Clean()
}

// blobID is the object id git gives a blob holding data: a hash of
// "blob <size>\x00<data>", SHA-1 for a 40-digit id, SHA-256 for 64.
func blobID(hexLen int, data []byte) (string, error) {
	var h hash.Hash
	switch hexLen {
	case 40:
		h = sha1.New()
	case 64:
		h = sha256.New()
	default:
		return "", fmt.Errorf("object id of %d digits: neither SHA-1 nor SHA-256", hexLen)
	}
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Env returns environ without the GIT_ variables that redirect git to another
// repository or configuration; GIT_EXEC_PATH only locates git's own programs.
// GIT_NO_LAZY_FETCH=1 is always set: a missing object must be an error, never a
// fetch that runs the remote.<name>.uploadpack of the repository's own config
// (git(1), GIT_NO_LAZY_FETCH; git --no-lazy-fetch).
func Env(environ []string) []string {
	var keep []string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GIT_EXEC_PATH=") {
			continue
		}
		keep = append(keep, kv)
	}
	return append(keep, "GIT_NO_LAZY_FETCH=1")
}

// Command is `git --no-replace-objects --no-lazy-fetch -C dir <ConfigArgs>
// args...` with a scrubbed environment.
func Command(dir string, args ...string) *exec.Cmd {
	full := append([]string{"--no-replace-objects", "--no-lazy-fetch", "-C", dir}, ConfigArgs...)
	c := exec.Command("git", append(full, args...)...)
	c.Env = Env(os.Environ())
	return c
}

// MaxOutput bounds the stdout Run keeps; git is killed when it writes more, and
// Run returns an error (an unread answer is never a clean one).
var MaxOutput = 128 << 20

// capWriter keeps at most max bytes and calls over once, at the first excess.
type capWriter struct {
	buf  bytes.Buffer
	max  int
	over func()
	full bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		if !w.full {
			w.full = true
			w.over()
		}
		return 0, errors.New("output limit reached")
	}
	return w.buf.Write(p)
}

// Run runs Command, killed after Timeout, and returns its stdout and exit
// code; err is set when git could not be run at all, ran out of time or wrote
// more than MaxOutput bytes.
func Run(dir string, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	c := Command(dir, args...)
	cc := exec.CommandContext(ctx, c.Path, c.Args[1:]...)
	cc.Env = c.Env
	cc.WaitDelay = WaitDelay
	w := &capWriter{max: MaxOutput, over: cancel}
	cc.Stdout = w
	err := cc.Run()
	if w.full {
		return "", 0, fmt.Errorf("git %s: more than %d bytes of output", strings.Join(args, " "), MaxOutput)
	}
	if ctx.Err() != nil {
		return "", 0, fmt.Errorf("git %s: %w", strings.Join(args, " "), ctx.Err())
	}
	b := w.buf.Bytes()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return string(b), ee.ExitCode(), nil
	}
	return string(b), 0, err
}

// Runner runs git with args (as Run, with the directory bound).
type Runner func(args ...string) (out string, code int, err error)

// Report counts what keeps a worktree from equalling HEAD.
type Report struct {
	Changed   int // paths where the index is not HEAD's tree (staged, unmerged, added, removed)
	Hidden    int // tracked paths marked skip-worktree/assume-unchanged, or not plainly cached
	Untracked int // untracked paths outside AllowedUntracked, whatever excludes them
	Modified  int // tracked paths whose file on disk is not what HEAD records, whatever the index and cached stat say
}

// Clean is true only when all four counts are zero.
func (r Report) Clean() bool {
	return r.Changed == 0 && r.Hidden == 0 && r.Untracked == 0 && r.Modified == 0
}

// SameDir reports whether a and b name the same directory once symlinks are
// resolved; a path that cannot be resolved is an error.
func SameDir(a, b string) (bool, error) {
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false, err
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false, err
	}
	return filepath.Clean(ra) == filepath.Clean(rb), nil
}

// Check runs the git commands against the worktree whose top is dir: git must
// report dir itself as its toplevel, or Check is an error (core.worktree and a
// subdirectory both make git answer about something else). Any git that fails
// to run or exits non-zero is an error: an unread worktree is never a clean one.
// It never runs `git status`, which applies clean filters.
func Check(dir string, run Runner) (Report, error) { return check(dir, run, 0) }

func check(dir string, run Runner, depth int) (Report, error) {
	var r Report
	top, err := ok(run, "rev-parse --show-toplevel", ToplevelArgs)
	if err != nil {
		return r, err
	}
	same, err := SameDir(dir, strings.TrimSpace(top))
	if err != nil {
		return r, fmt.Errorf("git toplevel %q: %w", strings.TrimSpace(top), err)
	}
	if !same {
		return r, fmt.Errorf("%s is not the top of its git worktree (git says %s)", dir, strings.TrimSpace(top))
	}
	lt, err := ok(run, "ls-tree", LsTreeArgs)
	if err != nil {
		return r, err
	}
	tree, err := ParseTree(lt)
	if err != nil {
		return r, err
	}
	st, err := ok(run, "ls-files -s", LsStageArgs)
	if err != nil {
		return r, err
	}
	stage, err := ParseStage(st)
	if err != nil {
		return r, err
	}
	r.Changed = len(IndexDiffers(tree, stage))
	ls, err := ok(run, "ls-files -v", LsFilesArgs)
	if err != nil {
		return r, err
	}
	r.Hidden = len(Hidden(ls))
	mod, err := contentModified(dir, run, tree, depth)
	if err != nil {
		return r, err
	}
	r.Modified = len(mod)
	un, err := ok(run, "ls-files --others", UntrackedArgs)
	if err != nil {
		return r, err
	}
	r.Untracked = len(Untracked(un))
	odd, err := Odd(dir, tree)
	if err != nil {
		return r, err
	}
	r.Untracked += len(odd)
	return r, nil
}

// isDotGit reports whether git treats the name as a `.git` entry on a case
// insensitive or normalising filesystem (APFS, HFS+, NTFS): a case variant, one
// with the ignorable code points HFS+ drops (git's is_hfs_dotgit, utf8.c), or
// the NTFS short name git~1. Git skips such an entry, so ls-files never sees it.
// The test is deliberately wider than git's, and whatever the setting of
// core.ignoreCase: a false positive only makes a tree dirty.
func isDotGit(name string) bool {
	s := strings.Map(func(r rune) rune {
		switch {
		case r >= 0x200c && r <= 0x200f, r >= 0x202a && r <= 0x202e,
			r >= 0x206a && r <= 0x206f, r == 0xfeff:
			return -1
		}
		return r
	}, name)
	return strings.EqualFold(s, ".git") || strings.EqualFold(s, "git~1")
}

// Odd walks the worktree with lstat, never following a symlink, and returns
// what `git ls-files --others` does not report and no commit can hold: a FIFO,
// device or socket, and a `.git` entry of any kind below the top (the top .git
// is git's own). A gitlink's directory is left to the submodule's own check, and
// the AllowedUntracked directories are not entered. More than MaxTracked
// entries, or an unreadable directory, is an error.
func Odd(dir string, tree []Entry) ([]string, error) {
	links := map[string]bool{}
	for _, e := range tree {
		if e.Mode == "160000" {
			links[e.Path] = true
		}
	}
	var odd []string
	seen := 0
	var walk func(rel string) error
	walk = func(rel string) error {
		ents, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("worktree directory %q not readable: %w", rel, err)
		}
		for _, de := range ents {
			name := de.Name()
			// The top .git is git's own and, on a case-insensitive filesystem, a
			// case variant of it cannot coexist with it: the exact name is enough.
			if rel == "" && name == ".git" {
				continue
			}
			p := name
			if rel != "" {
				p = rel + "/" + name
			}
			if seen++; seen > MaxTracked {
				return fmt.Errorf("more than %d entries in the worktree (at %q): not walked", MaxTracked, p)
			}
			if isDotGit(name) {
				odd = append(odd, p)
				continue
			}
			t := de.Type()
			switch {
			case t.IsDir():
				if links[p] || (rel == "" && allowedDir(p)) {
					continue
				}
				if err := walk(p); err != nil {
					return err
				}
			case t&(os.ModeSymlink) != 0 || t.IsRegular():
			default:
				odd = append(odd, p)
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	return odd, nil
}

func allowedDir(p string) bool {
	for _, a := range AllowedUntracked {
		if p+"/" == a {
			return true
		}
	}
	return false
}

func ok(run Runner, what string, args []string) (string, error) {
	out, code, err := run(args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", what, err)
	}
	if code != 0 {
		return "", fmt.Errorf("git %s exited %d", what, code)
	}
	return out, nil
}
