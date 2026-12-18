// SPDX-License-Identifier: BSD-3-Clause

// Package worktree decides whether a git worktree equals HEAD. It covers
// exactly these ways of making `git status` say "clean":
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
//   - a cached stat that matches a rewritten file (same size, recorded
//     timestamps, or an fsmonitor that let git refresh the index without
//     reading the file) makes git status call it clean: no tracked file is
//     taken as clean on its stat data, ContentModified hashes its raw content
//     (no clean filter runs) and compares it with the indexed blob;
//   - refs/replace objects would let a replaced HEAD read as the commit it was
//     replaced by: every git call runs with --no-replace-objects;
//   - core.fileMode=false would hide a chmod: it is forced to true;
//   - any untracked file, whatever hides it (.gitignore files, which may
//     themselves be untracked, .git/info/exclude, core.excludesFile): the
//     untracked files are listed with no exclusion source at all, and only
//     AllowedUntracked (the build outputs bin/, dist/, .task/) may be present.
//
// It does not cover: the content of the allowed directories, a submodule's
// own state beyond `--ignore-submodules=none`, or anything changed after Check
// returned. A git that cannot answer is an error, never "clean".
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

// ConfigArgs precede every git command: no fsmonitor, no untracked cache, and
// the executable bit always compared.
var ConfigArgs = []string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.fileMode=true"}

// StatusArgs list the tracked paths that differ from HEAD or the index
// (untracked files are listed by UntrackedArgs).
var StatusArgs = []string{"status", "--porcelain", "--untracked-files=no", "--ignore-submodules=none"}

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
// ContentModified compares each with the file on disk.
var LsStageArgs = []string{"ls-files", "-s", "-z"}

// MaxTracked bounds the index entries ContentModified will compare; a larger
// index is an error (an unread worktree is never a clean one).
var MaxTracked = 1 << 20

// maxBatchBytes bounds the paths handed to one `git hash-object` call.
const maxBatchBytes = 64 << 10

// ContentModified returns the tracked paths whose content on disk is not the
// blob the index records, read from `git ls-files -s -z` output in lsStage.
// `git status` answers from the cached stat data of the index entries and
// reads the file only for an entry that cannot be told apart by it; a file
// rewritten with the same size and the recorded timestamps (or a lying
// fsmonitor, whose "unchanged" lets git refresh the index without reading the
// file) matches its entry and is called clean (racy-git, "Racy Git": only an
// entry whose mtime is not older than the index's is compared by content).
// So no cached stat is trusted here, and the index is not written:
//
//   - a regular file is hashed by `git hash-object --no-filters -- <paths>`,
//     which reads the file and hashes its raw bytes (git-hash-object(1):
//     --no-filters hashes the file as is, whatever the attributes), then
//     compared with the entry's object id. No clean filter runs: one is code
//     taken from .git/config or .git/info/attributes, and may answer the
//     committed blob whatever the file holds. A repository that stores a
//     filtered or CRLF-converted content therefore reads as modified: it fails
//     safe, and this repository tracks no .gitattributes;
//   - a symlink is compared as git stores it, the blob of its target text,
//     hashed here with the repository's own algorithm (40 hex digits: SHA-1,
//     64: SHA-256);
//   - a path that is missing, or is no longer of the recorded kind, is modified;
//   - a gitlink (mode 160000) is left to `git status --ignore-submodules=none`;
//     an unmerged entry (stage > 0) is modified.
//
// A mode change is not a content change and stays with git status, which
// compares the executable bit (ConfigArgs forces core.fileMode=true). An error is returned
// when git cannot hash a file or the index is larger than MaxTracked.
func ContentModified(dir string, run Runner, lsStage string) ([]string, error) {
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
		for i, id := range ids {
			if strings.TrimSpace(id) != batchOID[i] {
				modified = append(modified, batch[i])
			}
		}
		batch, batchOID, batchBytes = batch[:0], batchOID[:0], 0
		return nil
	}
	n := 0
	for _, rec := range strings.Split(lsStage, "\x00") {
		if rec == "" {
			continue
		}
		if n++; n > MaxTracked {
			return nil, fmt.Errorf("more than %d tracked paths: not compared", MaxTracked)
		}
		meta, path, found := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !found || len(f) != 3 || path == "" {
			return nil, fmt.Errorf("unreadable ls-files -s record %q", rec)
		}
		mode, oid, stage := f[0], f[1], f[2]
		if stage != "0" {
			modified = append(modified, path)
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(path))
		fi, err := os.Lstat(full)
		switch {
		case mode == "160000":
			continue
		case err != nil:
			modified = append(modified, path)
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
func Env(environ []string) []string {
	var keep []string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GIT_EXEC_PATH=") {
			continue
		}
		keep = append(keep, kv)
	}
	return keep
}

// Command is `git --no-replace-objects -C dir <ConfigArgs> args...` with a
// scrubbed environment.
func Command(dir string, args ...string) *exec.Cmd {
	full := append([]string{"--no-replace-objects", "-C", dir}, ConfigArgs...)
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
	Changed   int // tracked paths differing from HEAD or the index, per git status
	Hidden    int // tracked paths marked skip-worktree/assume-unchanged, or not plainly cached
	Untracked int // untracked paths outside AllowedUntracked, whatever excludes them
	Modified  int // tracked paths whose content on disk is not the indexed blob, whatever their cached stat says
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
func Check(dir string, run Runner) (Report, error) {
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
	out, err := ok(run, "status", StatusArgs)
	if err != nil {
		return r, err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			r.Changed++
		}
	}
	ls, err := ok(run, "ls-files -v", LsFilesArgs)
	if err != nil {
		return r, err
	}
	r.Hidden = len(Hidden(ls))
	stage, err := ok(run, "ls-files -s", LsStageArgs)
	if err != nil {
		return r, err
	}
	mod, err := ContentModified(dir, run, stage)
	if err != nil {
		return r, err
	}
	r.Modified = len(mod)
	un, err := ok(run, "ls-files --others", UntrackedArgs)
	if err != nil {
		return r, err
	}
	r.Untracked = len(Untracked(un))
	return r, nil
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
