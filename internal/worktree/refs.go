// SPDX-License-Identifier: BSD-3-Clause

package worktree

// HEAD resolution without git: the files backend only (HEAD, loose refs,
// packed-refs). refs/replace is never read, so a replaced HEAD reads as itself.
// A repository with another ref backend (reftable) has no HEAD file git would
// accept here, and is an error. See https://git-scm.com/docs/gitrepository-layout.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxRefBytes bounds a loose ref, HEAD and a .git file; maxPackedRefs bounds packed-refs.
const (
	maxRefBytes   = 4096
	maxPackedRefs = 64 << 20
	maxSymrefs    = 5
)

// gitDirs locates a repository: gitDir holds HEAD and the index, commonDir the
// refs and objects (the same directory but for a linked worktree).
type gitDirs struct{ gitDir, commonDir string }

func readSmall(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readBounded(f, path, max)
}

// locate finds the git directory of the worktree whose top is dir: dir/.git is a
// directory, or a file `gitdir: <path>` (a submodule or a linked worktree).
// Nothing is searched upward: dir itself must be the top.
func locate(dir string) (gitDirs, error) {
	dotgit := filepath.Join(dir, ".git")
	st, err := os.Lstat(dotgit)
	if err != nil {
		return gitDirs{}, fmt.Errorf("%s is not the top of a git worktree: %w", dir, err)
	}
	var d gitDirs
	switch {
	case st.IsDir():
		d.gitDir = dotgit
	case st.Mode().IsRegular():
		b, err := readSmall(dotgit, maxRefBytes)
		if err != nil {
			return d, err
		}
		p, ok := strings.CutPrefix(strings.TrimRight(string(b), "\r\n"), "gitdir: ")
		if !ok || p == "" || strings.ContainsRune(p, 0) {
			return d, fmt.Errorf("%s: not a `gitdir: <path>` file", dotgit)
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, filepath.FromSlash(p))
		}
		d.gitDir = p
	default:
		return d, fmt.Errorf("%s is neither a directory nor a gitdir file", dotgit)
	}
	d.commonDir = d.gitDir
	if b, err := readSmall(filepath.Join(d.gitDir, "commondir"), maxRefBytes); err == nil {
		c := strings.TrimRight(string(b), "\r\n")
		if !filepath.IsAbs(c) {
			c = filepath.Join(d.gitDir, filepath.FromSlash(c))
		}
		d.commonDir = c
	} else if !errors.Is(err, os.ErrNotExist) {
		return d, err
	}
	if st, err := os.Stat(filepath.Join(d.commonDir, "objects")); err != nil || !st.IsDir() {
		return d, fmt.Errorf("%s holds no objects directory", d.commonDir)
	}
	return d, nil
}

func validRefName(name string) bool {
	if name != "HEAD" && !strings.HasPrefix(name, "refs/") {
		return false
	}
	if strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") || strings.Contains(name, "..") || strings.Contains(name, "@{") {
		return false
	}
	for _, c := range []byte(name) {
		if c < 0x20 || c == 0x7f || strings.IndexByte(" ~^:?*[\\", c) >= 0 {
			return false
		}
	}
	for _, comp := range strings.Split(name, "/") {
		if comp == "" || comp == "." || strings.HasPrefix(comp, ".") {
			return false
		}
	}
	return true
}

// head resolves HEAD to the object id it names, following at most maxSymrefs
// symbolic refs. A 64-digit id (SHA-256) is refused.
func (d gitDirs) head() (string, error) {
	name := "HEAD"
	for i := 0; i <= maxSymrefs; i++ {
		content, err := d.read(name)
		if err != nil {
			return "", fmt.Errorf("ref %s: %w", name, err)
		}
		if target, ok := strings.CutPrefix(content, "ref: "); ok {
			name = strings.TrimSpace(target)
			if !validRefName(name) {
				return "", fmt.Errorf("symbolic ref names %q: not a valid ref name", name)
			}
			continue
		}
		return checkID(name, content)
	}
	return "", errors.New("symbolic refs nested deeper than 5")
}

func checkID(name, s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) == 64 {
		return "", fmt.Errorf("ref %s: SHA-256 repositories are not supported", name)
	}
	if len(s) != 40 || strings.Trim(s, "0123456789abcdef") != "" {
		return "", fmt.Errorf("ref %s holds %q, not an object id", name, s)
	}
	return s, nil
}

// read returns the content of one ref: its loose file, else its packed-refs line.
func (d gitDirs) read(name string) (string, error) {
	base := d.commonDir
	if name == "HEAD" || strings.HasPrefix(name, "refs/bisect/") || strings.HasPrefix(name, "refs/worktree/") || strings.HasPrefix(name, "refs/rewritten/") {
		base = d.gitDir
	}
	b, err := readSmall(filepath.Join(base, filepath.FromSlash(name)), maxRefBytes)
	if err == nil {
		return string(b), nil
	}
	if !errors.Is(err, os.ErrNotExist) || name == "HEAD" {
		return "", err
	}
	pr, err := readSmall(filepath.Join(d.commonDir, "packed-refs"), maxPackedRefs)
	if err != nil {
		return "", fmt.Errorf("neither a loose ref nor packed-refs: %w", err)
	}
	for _, line := range bytes.Split(pr, []byte("\n")) {
		if len(line) == 0 || line[0] == '#' || line[0] == '^' {
			continue
		}
		id, ref, ok := bytes.Cut(line, []byte(" "))
		if ok && string(ref) == name {
			return string(id), nil
		}
	}
	return "", fmt.Errorf("ref %s not found (an unborn branch, or a ref backend other than files)", name)
}
