// SPDX-License-Identifier: BSD-3-Clause

// Package worktree decides whether a git worktree equals HEAD, in pure Go: it
// never starts git, so no repository configuration (core.fsmonitor, a clean
// filter, a promisor remote's uploadpack, an alias, a hook, a pager...) can make
// anything run or answer in our place. Three earlier fixes each closed one such
// way; this closes the class. It reads the repository's files itself:
//
//   - HEAD from the files ref backend (HEAD, loose refs, packed-refs); refs/replace,
//     the commit-graph, grafts, shallow files, alternates (refused) and promisor
//     remotes are never consulted, and a missing object is an error, never a fetch;
//   - the commit and its tree, recursively, from loose objects and version-2 pack
//     indexes; every object read is hashed and must equal its id, so a forged or
//     corrupt object database is an error;
//   - the index entry by entry (versions 2 to 4): the stage-0 entries must list
//     exactly HEAD's paths, modes and object ids (a staged change, an unmerged or
//     intent-to-add entry is dirty), and any entry marked skip-worktree or
//     assume-unchanged (so a sparse checkout) is dirty. Neither the cache-tree
//     nor any other extension nor any cached stat data is used, and the index is
//     never written;
//   - every tracked file on disk, hashed here ("blob <size>\0" and the raw bytes,
//     SHA-1) and compared with HEAD's object id: no filter, no core.autocrlf, so a
//     filtered or CRLF-converted file reads dirty. The executable bit must be
//     HEAD's mode (core.fileMode is not read: it is always true here); a symlink
//     is compared by the hash of its target text; a gitlink (submodule) is clean
//     only if the directory is itself a clean worktree whose HEAD is the
//     recorded commit (the same reader, recursively);
//   - the worktree is walked with lstat (no symlink is followed): any untracked
//     file, whatever hides it (.gitignore, .git/info/exclude, core.excludesFile
//     are never read), a FIFO, device or socket, and a `.git` entry (any case or
//     HFS/NTFS spelling) below the top, are dirty. Only AllowedUntracked (the
//     build outputs bin/, dist/, .task/ at the top) may be present.
//
// The directory must be the top of the worktree: dir/.git is a directory or a
// `gitdir:` file, and nothing is searched upward, so core.worktree is moot.
//
// It does not cover: SHA-256 repositories (an error), the content of the allowed
// directories, a deliberate SHA-1 collision (plain SHA-1, not git's
// collision-detecting one), the reftable ref backend (an error), a split index
// (an error), or anything changed after Check returned. An unreadable input is an
// error, never "clean".
package worktree

import (
	"crypto/sha1" //nolint:gosec // git's own object id, not a security use
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// AllowedUntracked are the top-level directories the build writes; untracked
// files inside them do not make a worktree dirty. Anything else untracked does.
var AllowedUntracked = []string{"bin/", "dist/", ".task/"}

// MaxTracked bounds the entries compared; a larger tree, index or worktree is an
// error (an unread worktree is never a clean one).
var MaxTracked = 1 << 20

// MaxDepth bounds how deep nested submodules are followed.
const MaxDepth = 4

// Entry is one record of a tree or of the index.
type Entry struct {
	Mode  string
	OID   string
	Stage string // "0" for a tree entry
	Path  string
}

// IndexDiffers returns the paths where the index is not HEAD's tree: an
// unmerged or intent-to-add entry, a path on one side only, or another mode or
// object id.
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

// Report counts what keeps a worktree from equalling HEAD.
type Report struct {
	Changed   int // paths where the index is not HEAD's tree (staged, unmerged, added, removed)
	Hidden    int // tracked paths marked skip-worktree or assume-unchanged
	Untracked int // untracked paths outside AllowedUntracked, whatever excludes them
	Modified  int // tracked paths whose file on disk is not what HEAD records, whatever the index says
}

// Clean is true only when all four counts are zero.
func (r Report) Clean() bool {
	return r.Changed == 0 && r.Hidden == 0 && r.Untracked == 0 && r.Modified == 0
}

// Head returns the commit id HEAD names in the worktree whose top is dir.
func Head(dir string) (string, error) {
	d, err := locate(dir)
	if err != nil {
		return "", err
	}
	return d.head()
}

// Check compares the worktree whose top is dir with its HEAD. It starts no
// process; see the package comment for what it reads and what it refuses.
func Check(dir string) (Report, error) { return check(dir, 0) }

func check(dir string, depth int) (Report, error) {
	var r Report
	d, err := locate(dir)
	if err != nil {
		return r, err
	}
	s, err := openStore(d.commonDir)
	if err != nil {
		return r, err
	}
	defer s.Close()
	head, err := d.head()
	if err != nil {
		return r, err
	}
	t, commit, err := s.get(head)
	if err != nil {
		return r, err
	}
	if t != typeCommit {
		return r, fmt.Errorf("HEAD %s is a %s, not a commit", head, t)
	}
	treeID, ok := strings.CutPrefix(string(firstLine(commit)), "tree ")
	if !ok {
		return r, fmt.Errorf("commit %s: no tree line", head)
	}
	tree, err := flatten(s, treeID)
	if err != nil {
		return r, err
	}
	idx, err := ReadIndex(filepath.Join(d.gitDir, "index"))
	if err != nil {
		return r, fmt.Errorf("index: %w", err)
	}
	stage := make([]Entry, len(idx))
	for i, e := range idx {
		stage[i] = e.Entry
		if e.Hidden {
			r.Hidden++
		}
	}
	r.Changed = len(IndexDiffers(tree, stage))
	mod, err := contentModified(dir, tree, depth)
	if err != nil {
		return r, err
	}
	r.Modified = len(mod)
	odd, un, err := Walk(dir, tree)
	if err != nil {
		return r, err
	}
	r.Untracked = len(odd) + len(un)
	return r, nil
}

func firstLine(b []byte) []byte {
	for i, c := range b {
		if c == '\n' {
			return b[:i]
		}
	}
	return b
}

// ContentModified returns the paths of tree whose file under dir is not what
// the tree records (see the package comment). Nothing is read from the index
// and no cached stat is trusted. An error is returned when a file cannot be
// read.
func ContentModified(dir string, tree []Entry) ([]string, error) {
	return contentModified(dir, tree, 0)
}

func contentModified(dir string, tree []Entry, depth int) ([]string, error) {
	var modified []string
	for _, e := range tree {
		path, mode, oid := e.Path, e.Mode, e.OID
		full := filepath.Join(dir, filepath.FromSlash(path))
		fi, err := os.Lstat(full)
		switch {
		case err != nil:
			modified = append(modified, path)
		case mode == "160000":
			if !fi.IsDir() || depth >= MaxDepth || !submoduleClean(full, oid, depth) {
				modified = append(modified, path)
			}
		case mode == "120000":
			if fi.Mode()&os.ModeSymlink == 0 {
				modified = append(modified, path)
				continue
			}
			target, err := os.Readlink(full)
			if err != nil || blobID([]byte(target)) != oid {
				modified = append(modified, path)
			}
		case !fi.Mode().IsRegular():
			modified = append(modified, path)
		case (mode != "100644" && mode != "100755") || (fi.Mode()&0o100 != 0) != (mode == "100755"):
			modified = append(modified, path)
		default:
			id, same, err := hashFile(full, fi)
			if err != nil {
				return nil, err
			}
			if !same || id != oid {
				modified = append(modified, path)
			}
		}
	}
	return modified, nil
}

// hashFile returns git's blob id of the raw content of the regular file at full,
// which Lstat reported as fi. same is false when the file is no longer that
// file or changed size while it was read (a race: reported as modified).
func hashFile(full string, fi os.FileInfo) (id string, same bool, err error) {
	f, err := os.Open(full)
	if err != nil {
		return "", false, fmt.Errorf("hash %s: %w", full, err)
	}
	defer f.Close()
	return hashOpen(f, full, fi)
}

// hashOpen is hashFile once the file is open; f is an interface so that a test
// can make Stat or Read fail, or the file shrink under the read.
func hashOpen(f statReader, full string, fi os.FileInfo) (id string, same bool, err error) {
	st, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !os.SameFile(fi, st) || !st.Mode().IsRegular() || st.Size() != fi.Size() {
		return "", false, nil
	}
	h := sha1.New() //nolint:gosec // see the package imports
	fmt.Fprintf(h, "blob %d\x00", st.Size())
	n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
	if err != nil {
		return "", false, fmt.Errorf("hash %s: %w", full, err)
	}
	if n != st.Size() {
		return "", false, nil
	}
	return fmt.Sprintf("%x", h.Sum(nil)), true, nil
}

// submoduleClean: the submodule at full is a worktree of its own whose HEAD is
// oid and which is itself clean. Any failure to read it is "not clean".
func submoduleClean(full, oid string, depth int) bool {
	head, err := Head(full)
	if err != nil || head != oid {
		return false
	}
	r, err := check(full, depth+1)
	return err == nil && r.Clean()
}

// isDotGit reports whether git treats the name as a `.git` entry on a case
// insensitive or normalising filesystem (APFS, HFS+, NTFS): a case variant, one
// with the ignorable code points HFS+ drops (git's is_hfs_dotgit, utf8.c), or
// the NTFS short name git~1. The test is deliberately wider than git's, and
// whatever the setting of core.ignoreCase: a false positive only makes a tree
// dirty.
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

// Odd returns what no commit can hold: a FIFO, device or socket, and a `.git`
// entry of any kind below the top (the top .git is git's own). See Walk.
func Odd(dir string, tree []Entry) ([]string, error) {
	odd, _, err := Walk(dir, tree)
	return odd, err
}

// Walk walks the worktree with lstat, never following a symlink, and returns
// odd entries (see Odd) and untracked files and symlinks: those whose path is
// not in tree. A gitlink's directory is left to the submodule's own check, and
// the AllowedUntracked directories are not entered. More than MaxTracked
// entries, or an unreadable directory, is an error. An empty untracked
// directory is not an entry.
func Walk(dir string, tree []Entry) (odd, untracked []string, err error) {
	tracked := make(map[string]bool, len(tree))
	for _, e := range tree {
		tracked[e.Path] = true
	}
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
				if tracked[p] || (rel == "" && allowedDir(p)) {
					continue // a gitlink (the only tracked directory), or build output
				}
				if err := walk(p); err != nil {
					return err
				}
			case t&os.ModeSymlink != 0 || t.IsRegular():
				if !tracked[p] {
					untracked = append(untracked, p)
				}
			default:
				odd = append(odd, p)
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, nil, err
	}
	return odd, untracked, nil
}

func allowedDir(p string) bool {
	for _, a := range AllowedUntracked {
		if p+"/" == a {
			return true
		}
	}
	return false
}
