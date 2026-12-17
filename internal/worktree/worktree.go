// SPDX-License-Identifier: BSD-3-Clause

// Package worktree decides whether a git worktree equals HEAD, against every
// way `git status` can be made to say "clean" about one that does not:
//
//   - a tracked file marked `--skip-worktree` or `--assume-unchanged` is
//     reported unchanged whatever its content (read with `ls-files -v`);
//   - `core.fsmonitor` (a hook, or the builtin daemon) and the untracked cache
//     answer from a cache that can be stale or lie, so git runs with both off;
//   - GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE... inherited from the environment
//     point git at another repository, so they are scrubbed and git runs with
//     `-C <dir>`;
//   - an untracked file hidden by .git/info/exclude or core.excludesFile is
//     not listed by `git status`; only the per-directory .gitignore files,
//     which are tracked content, may hide a file.
package worktree

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ConfigArgs precede every git command: no fsmonitor, no untracked cache.
var ConfigArgs = []string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}

// StatusArgs list the tracked paths that differ from HEAD or the index, and
// every untracked path the .gitignore files and the exclude files let through.
var StatusArgs = []string{"status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none"}

// LsFilesArgs are the arguments of the git command whose output Hidden reads.
// `-v` tags assume-unchanged files in lowercase; `-f` would do the same for
// fsmonitor-valid files, which are not hidden, so `-f` must never be used
// (git-ls-files(1)). `-z` keeps odd file names in one record.
var LsFilesArgs = []string{"ls-files", "-v", "-z"}

// UntrackedArgs list the untracked files with only the per-directory
// .gitignore files applied: without --exclude-standard, .git/info/exclude and
// core.excludesFile hide nothing.
var UntrackedArgs = []string{"ls-files", "--others", "--exclude-per-directory=.gitignore", "-z"}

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

// Run runs Command and returns its stdout and exit code; err is set only when
// git could not be run at all.
func Run(dir string, args ...string) (string, int, error) {
	b, err := Command(dir, args...).Output()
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
	Untracked int // untracked paths, not hidden by a .gitignore
}

// Clean is true only when all three counts are zero.
func (r Report) Clean() bool { return r.Changed == 0 && r.Hidden == 0 && r.Untracked == 0 }

// Check runs the three git commands. Any git that fails to run or exits
// non-zero is an error: an unread worktree is never a clean one.
func Check(run Runner) (Report, error) {
	var r Report
	out, err := ok(run, "status", StatusArgs)
	if err != nil {
		return r, err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "?? ") {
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
	for _, rec := range strings.Split(un, "\x00") {
		if rec != "" {
			r.Untracked++
		}
	}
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
