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
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Timeout bounds every git command run by Run.
var Timeout = 2 * time.Minute

// AllowedUntracked are the top-level directories the build writes; untracked
// files inside them do not make a worktree dirty. Anything else untracked does.
var AllowedUntracked = []string{"bin/", "dist/", ".task/"}

// ConfigArgs precede every git command: no fsmonitor, no untracked cache.
var ConfigArgs = []string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}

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

// Command is `git -C dir <ConfigArgs> args...` with a scrubbed environment.
func Command(dir string, args ...string) *exec.Cmd {
	full := append([]string{"-C", dir}, ConfigArgs...)
	c := exec.Command("git", append(full, args...)...)
	c.Env = Env(os.Environ())
	return c
}

// Run runs Command, killed after Timeout, and returns its stdout and exit
// code; err is set when git could not be run at all or ran out of time.
func Run(dir string, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	c := Command(dir, args...)
	cc := exec.CommandContext(ctx, c.Path, c.Args[1:]...)
	cc.Env = c.Env
	b, err := cc.Output()
	if ctx.Err() != nil {
		return "", 0, fmt.Errorf("git %s: %w", strings.Join(args, " "), ctx.Err())
	}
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
}

// Clean is true only when all three counts are zero.
func (r Report) Clean() bool { return r.Changed == 0 && r.Hidden == 0 && r.Untracked == 0 }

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
