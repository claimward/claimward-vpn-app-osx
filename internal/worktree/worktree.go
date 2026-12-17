// SPDX-License-Identifier: BSD-3-Clause

// Package worktree reads the index flags that hide a tracked file from `git
// status`. A file marked `git update-index --skip-worktree` or
// `--assume-unchanged` is reported as unchanged whatever its content, so a
// worktree whose `git status` is empty is not thereby shown to equal HEAD.
package worktree

import "strings"

// LsFilesArgs are the arguments of the git command whose output Hidden reads.
// `-v` tags assume-unchanged files in lowercase; `-f` would do the same for
// fsmonitor-valid files, which are not hidden, so `-f` must never be used
// (git-ls-files(1)). `-z` keeps odd file names in one record.
var LsFilesArgs = []string{"ls-files", "-v", "-z"}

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
