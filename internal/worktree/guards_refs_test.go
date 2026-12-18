// SPDX-License-Identifier: BSD-3-Clause

package worktree

// Guards of the ref reader, on hand-built git directories (no git involved).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestLocate(t *testing.T) {
	top := func() string {
		d := t.TempDir()
		return d
	}
	// a plain directory
	d := top()
	if err := os.MkdirAll(filepath.Join(d, ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	g, err := locate(d)
	if err != nil || g.gitDir != filepath.Join(d, ".git") || g.commonDir != g.gitDir {
		t.Fatalf("directory: %+v, %v", g, err)
	}
	// a missing .git
	_, err = locate(top())
	wantErr(t, err, "not the top of a git worktree", "no .git")

	// a gitdir file, relative and absolute, with CRLF
	d = top()
	real := filepath.Join(d, "meta")
	if err := os.MkdirAll(filepath.Join(real, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(d, ".git"), "gitdir: meta\r\n")
	if g, err := locate(d); err != nil || g.gitDir != real {
		t.Errorf("relative gitdir: %+v, %v", g, err)
	}
	put(t, filepath.Join(d, ".git"), "gitdir: "+real+"\n")
	if g, err := locate(d); err != nil || g.gitDir != real {
		t.Errorf("absolute gitdir: %+v, %v", g, err)
	}
	for name, c := range map[string]string{
		"no prefix":  "meta\n",
		"empty path": "gitdir: \n",
		"NUL":        "gitdir: me\x00ta\n",
		"too big":    "gitdir: " + strings.Repeat("a", maxRefBytes) + "\n",
	} {
		put(t, filepath.Join(d, ".git"), c)
		_, err := locate(d)
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	put(t, filepath.Join(d, ".git"), "gitdir: meta"+strings.Repeat("\n", maxRefBytes-len("gitdir: meta")))
	if g, err := locate(d); err != nil || g.gitDir != real {
		t.Errorf("a gitdir file of exactly the maximum size: %+v, %v", g, err)
	}
	put(t, filepath.Join(d, ".git"), "gitdir: meta"+strings.Repeat("\n", maxRefBytes-len("gitdir: meta")+1))
	if _, err := locate(d); err == nil {
		t.Error("a gitdir file one byte over the maximum: no error")
	}

	// a symlink is neither
	d = top()
	if err := os.MkdirAll(filepath.Join(d, "real", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(d, ".git")); err != nil {
		t.Fatal(err)
	}
	_, err = locate(d)
	wantErr(t, err, "neither a directory nor a gitdir file", "a .git symlink")

	// commondir: relative, absolute, a directory, absent objects
	d = top()
	common := filepath.Join(d, "common")
	if err := os.MkdirAll(filepath.Join(common, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(d, ".git", "commondir"), "../common\n")
	if g, err := locate(d); err != nil || g.commonDir != filepath.Join(d, "common") || g.gitDir != filepath.Join(d, ".git") {
		t.Errorf("relative commondir: %+v, %v", g, err)
	}
	put(t, filepath.Join(d, ".git", "commondir"), common+"\r\n")
	if g, err := locate(d); err != nil || g.commonDir != common {
		t.Errorf("absolute commondir: %+v, %v", g, err)
	}
	if err := os.Remove(filepath.Join(d, ".git", "commondir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d, ".git", "commondir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := locate(d); err == nil {
		t.Error("a commondir that is a directory: no error")
	}
	d = top()
	if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = locate(d)
	wantErr(t, err, "holds no objects directory", "no objects")
	put(t, filepath.Join(d, ".git", "objects"), "")
	_, err = locate(d)
	wantErr(t, err, "holds no objects directory", "objects is a file")
}

func TestValidRefName(t *testing.T) {
	for _, n := range []string{"HEAD", "refs/heads/main", "refs/heads/a.b", "refs/heads/a@", "refs/tags/v1.0.0", "refs/heads/a-b_c", "refs/heads/a/b"} {
		if !validRefName(n) {
			t.Errorf("%q refused", n)
		}
	}
	bad := []string{"foo", "refs", "", "head", "refs/heads/", "refs/heads/a.", "refs/heads/a.lock", "refs/heads/a..b", "refs/heads/a@{b",
		"refs//x", "refs/./x", "refs/heads/.x", "refs/heads/x/.y", "refs/heads/a b", "refs/heads/a\x1fb", "refs/heads/a\x7fb", "refs/heads/a\x00b"}
	for _, c := range " ~^:?*[\\" {
		bad = append(bad, "refs/heads/a"+string(c)+"b")
	}
	for _, n := range bad {
		if validRefName(n) {
			t.Errorf("%q accepted", n)
		}
	}
	if !validRefName("refs/heads/a\x20"[:len("refs/heads/a")]) {
		t.Error("control")
	}
	// the boundary characters around the forbidden control range
	if !validRefName("refs/heads/a\x80b") {
		t.Error("0x80 refused")
	}
}

func gitdirOf(t *testing.T) (gitDirs, string) {
	t.Helper()
	d := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d, ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	g, err := locate(d)
	if err != nil {
		t.Fatal(err)
	}
	return g, filepath.Join(d, ".git")
}

func TestHeadResolution(t *testing.T) {
	g, gd := gitdirOf(t)
	put(t, filepath.Join(gd, "HEAD"), sha+"\n")
	if id, err := g.head(); err != nil || id != sha {
		t.Errorf("detached: %q, %v", id, err)
	}
	// chains of symbolic refs: 5 are followed, 6 are not
	chain := func(n int) {
		put(t, filepath.Join(gd, "HEAD"), "ref: refs/heads/r1\n")
		for i := 1; i < n; i++ {
			put(t, filepath.Join(gd, "refs", "heads", fmt.Sprintf("r%d", i)), fmt.Sprintf("ref: refs/heads/r%d\n", i+1))
		}
		put(t, filepath.Join(gd, "refs", "heads", fmt.Sprintf("r%d", n)), sha+"\n")
	}
	chain(5)
	if id, err := g.head(); err != nil || id != sha {
		t.Errorf("5 symrefs: %q, %v", id, err)
	}
	chain(6)
	_, err := g.head()
	wantErr(t, err, "nested deeper than 5", "6 symrefs")

	put(t, filepath.Join(gd, "HEAD"), "ref: nonsense\n")
	_, err = g.head()
	wantErr(t, err, "not a valid ref name", "an invalid symref target")
	put(t, filepath.Join(gd, "HEAD"), "ref:  refs/heads/main \n")
	put(t, filepath.Join(gd, "refs", "heads", "main"), sha)
	if id, err := g.head(); err != nil || id != sha {
		t.Errorf("a spaced symref: %q, %v", id, err)
	}

	// HEAD is never searched in packed-refs
	g2, gd2 := gitdirOf(t)
	put(t, filepath.Join(gd2, "packed-refs"), sha+" HEAD\n")
	_, err = g2.head()
	wantErr(t, err, "ref HEAD", "a missing HEAD")
	if err != nil && strings.Contains(err.Error(), "packed") {
		t.Errorf("HEAD looked in packed-refs: %v", err)
	}
	// an unborn branch
	put(t, filepath.Join(gd2, "HEAD"), "ref: refs/heads/none\n")
	put(t, filepath.Join(gd2, "packed-refs"), "# pack-refs with: peeled\n"+sha+" refs/heads/other\n")
	_, err = g2.head()
	wantErr(t, err, "not found", "an unborn branch")
}

func TestCheckID(t *testing.T) {
	ok := []string{sha, strings.Repeat("0123456789abcdef", 2) + "01234567", sha + "\n", "  " + sha + " \r\n", strings.Repeat("0", 40), strings.Repeat("9", 40), strings.Repeat("f", 40)}
	for _, s := range ok {
		if id, err := checkID("HEAD", s); err != nil || id != strings.TrimSpace(s) {
			t.Errorf("%q: %q, %v", s, id, err)
		}
	}
	_, err := checkID("HEAD", strings.Repeat("a", 64))
	wantErr(t, err, "SHA-256", "64 digits")
	for _, s := range []string{"", sha[:39], sha + "a", strings.ToUpper(sha), sha[:39] + "g", sha[:39] + "/", sha[:39] + ":", sha[:39] + "`", sha[:39] + "@", "ref: x"} {
		_, err := checkID("HEAD", s)
		wantErr(t, err, "not an object id", fmt.Sprintf("%q", s))
	}
}

func TestReadPackedRefs(t *testing.T) {
	g, gd := gitdirOf(t)
	other := strings.Repeat("b", 40)
	put(t, filepath.Join(gd, "packed-refs"),
		"# pack-refs with: peeled fully-peeled sorted\n"+
			other+" refs/heads/main-2\n"+
			"\n"+
			"#"+sha+" refs/heads/commented\n"+
			"^"+sha+" refs/heads/peeled\n"+
			"noseparator\n"+
			sha+" refs/heads/main\n"+
			sha+" refs/heads/main\r\n")
	if c, err := g.read("refs/heads/main"); err != nil || c != sha {
		t.Errorf("a packed ref: %q, %v", c, err)
	}
	if c, err := g.read("refs/heads/main-2"); err != nil || c != other {
		t.Errorf("a packed ref with a shared prefix: %q, %v", c, err)
	}
	for _, n := range []string{"refs/heads/commented", "refs/heads/peeled", "refs/heads/mai", "refs/heads/noseparator", "refs/heads/zzz"} {
		_, err := g.read(n)
		wantErr(t, err, "not found", n)
	}
	// a loose ref wins over the packed one
	put(t, filepath.Join(gd, "refs", "heads", "main"), other)
	if c, err := g.read("refs/heads/main"); err != nil || c != other {
		t.Errorf("loose over packed: %q, %v", c, err)
	}
	// a loose ref that is a directory is an error, not an absence
	if err := os.MkdirAll(filepath.Join(gd, "refs", "heads", "dir", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := g.read("refs/heads/dir"); err == nil || strings.Contains(err.Error(), "not found") {
		t.Errorf("a directory as a ref: %v", err)
	}
	// without packed-refs
	g3, _ := gitdirOf(t)
	_, err := g3.read("refs/heads/x")
	wantErr(t, err, "neither a loose ref nor packed-refs", "no packed-refs")
}

func TestReadWorktreeLocalRefs(t *testing.T) {
	d := t.TempDir()
	gitDir, common := filepath.Join(d, "wt"), filepath.Join(d, "common")
	g := gitDirs{gitDir: gitDir, commonDir: common}
	other := strings.Repeat("c", 40)
	for _, n := range []string{"refs/bisect/bad", "refs/worktree/w", "refs/rewritten/r"} {
		put(t, filepath.Join(gitDir, filepath.FromSlash(n)), sha)
		put(t, filepath.Join(common, filepath.FromSlash(n)), other)
		if c, err := g.read(n); err != nil || c != sha {
			t.Errorf("%s read from %q, %v; want the worktree's own", n, c, err)
		}
	}
	put(t, filepath.Join(gitDir, "refs", "heads", "x"), sha)
	put(t, filepath.Join(common, "refs", "heads", "x"), other)
	if c, err := g.read("refs/heads/x"); err != nil || c != other {
		t.Errorf("a shared ref: %q, %v", c, err)
	}
	put(t, filepath.Join(gitDir, "HEAD"), sha)
	put(t, filepath.Join(common, "HEAD"), other)
	if c, err := g.read("HEAD"); err != nil || c != sha {
		t.Errorf("HEAD: %q, %v", c, err)
	}
}

func TestReadSmallBound(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "f")
	put(t, p, strings.Repeat("x", 10))
	if b, err := readSmall(p, 10); err != nil || len(b) != 10 {
		t.Errorf("exactly the maximum: %d, %v", len(b), err)
	}
	if _, err := readSmall(p, 9); err == nil {
		t.Error("one byte over the maximum: no error")
	}
	if _, err := readSmall(d, 100); err == nil {
		t.Error("a directory: no error")
	}
	if _, err := readSmall(filepath.Join(d, "none"), 10); !os.IsNotExist(err) {
		t.Errorf("a missing file: %v", err)
	}
}
