// SPDX-License-Identifier: BSD-3-Clause

package worktree

// Guards of the tree flattening and of Check's own error paths, asserted by
// message.

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func treeOf(entries ...[]byte) []byte { return bytes.Join(entries, nil) }

func rec(mode, name, hexid string) []byte {
	b, _ := hex.DecodeString(hexid)
	return append([]byte(mode+" "+name+"\x00"), b...)
}

func TestFlatten(t *testing.T) {
	d := newDB(t)
	blob := d.put(typeBlob, []byte("b"))
	sub := d.put(typeTree, treeOf(rec("100644", "x", blob), rec("100755", "y", blob)))
	root := d.put(typeTree, treeOf(rec("100644", "a", blob), rec("40000", "d", sub), rec("120000", "l", blob), rec("160000", "m", strings.Repeat("1", 40))))
	got, err := flatten(d.s, root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "100644", "d/x": "100644", "d/y": "100755", "l": "120000", "m": "160000"}
	if len(got) != len(want) {
		t.Fatalf("%d entries: %+v", len(got), got)
	}
	for _, e := range got {
		if want[e.Path] != e.Mode || e.Stage != "0" {
			t.Errorf("%+v", e)
		}
	}

	// not a tree, a missing subtree, a bad subtree
	_, err = flatten(d.s, blob)
	wantErr(t, err, "is a blob, not a tree", "a blob as a tree")
	missing := d.put(typeTree, treeOf(rec("40000", "gone", strings.Repeat("9", 40))))
	_, err = flatten(d.s, missing)
	wantErr(t, err, "object missing", "a missing subtree")
	badTree := d.put(typeTree, []byte("100644 a\x00short"))
	_, err = flatten(d.s, badTree)
	wantErr(t, err, "tree "+badTree+":", "a truncated tree")

	// a path listed twice (a file, then the same name again via a sibling tree)
	dup := d.put(typeTree, treeOf(rec("100644", "a", blob), rec("100644", "a", blob)))
	_, err = flatten(d.s, dup)
	wantErr(t, err, "twice", "a file listed twice")
	inner := d.put(typeTree, treeOf(rec("100644", "x", blob)))
	dup2 := d.put(typeTree, treeOf(rec("40000", "d", inner), rec("40000", "d", inner)))
	_, err = flatten(d.s, dup2)
	wantErr(t, err, "twice", "a directory listed twice")

	// depth: 256 levels below the root are read, 257 are not
	chain := func(n int) string {
		id := d.put(typeTree, treeOf(rec("100644", "f", blob)))
		for i := 0; i < n; i++ {
			id = d.put(typeTree, treeOf(rec("40000", "d", id)))
		}
		return id
	}
	if _, err := flatten(d.s, chain(MaxTreeDepth)); err != nil {
		t.Errorf("%d levels: %v", MaxTreeDepth, err)
	}
	_, err = flatten(d.s, chain(MaxTreeDepth+1))
	wantErr(t, err, "deeper than", "257 levels")

	// path length: exactly MaxPathBytes is fine, one more is not
	long := func(n int) string {
		return d.put(typeTree, treeOf(rec("100644", strings.Repeat("n", n), blob)))
	}
	if _, err := flatten(d.s, long(MaxPathBytes)); err != nil {
		t.Errorf("a path of %d bytes: %v", MaxPathBytes, err)
	}
	_, err = flatten(d.s, long(MaxPathBytes+1))
	wantErr(t, err, "path of more than", "a path one byte too long")
	nested := d.put(typeTree, treeOf(rec("40000", strings.Repeat("n", MaxPathBytes-1), long(1))))
	_, err = flatten(d.s, nested)
	wantErr(t, err, "path of more than", "a prefix and a name over the bound")
	nested = d.put(typeTree, treeOf(rec("40000", strings.Repeat("n", MaxPathBytes-2), long(1))))
	if _, err = flatten(d.s, nested); err != nil {
		t.Errorf("a prefix and a name of exactly the bound: %v", err)
	}

	// MaxTracked counts directories as well as files
	defer func(v int) { MaxTracked = v }(MaxTracked)
	MaxTracked = 3
	if _, err := flatten(d.s, root); err == nil {
		t.Error("5 entries under MaxTracked 3: no error")
	}
	two := d.put(typeTree, treeOf(rec("100644", "a", blob), rec("40000", "d", inner)))
	MaxTracked = 3
	if _, err := flatten(d.s, two); err != nil {
		t.Errorf("3 entries (one directory) under MaxTracked 3: %v", err)
	}
	MaxTracked = 2
	_, err = flatten(d.s, two)
	wantErr(t, err, "tracked paths", "a directory counts")
	// parseTree's own bound
	MaxTracked = 1
	_, err = parseTree(treeOf(rec("100644", "a", blob), rec("100644", "b", blob)))
	wantErr(t, err, "more than 1 entries", "parseTree bound")
	if es, err := parseTree(rec("100644", "a", blob)); err != nil || len(es) != 1 {
		t.Errorf("one entry under MaxTracked 1: %v", err)
	}
}

// loose commit fixtures: a repository with no git involved.
func fixtureDB(t *testing.T) (dir string, db *testDB) {
	t.Helper()
	dir = t.TempDir()
	obj := filepath.Join(dir, ".git", "objects")
	if err := os.MkdirAll(obj, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, &testDB{t, &store{objDir: obj}}
}

func TestCheckErrors(t *testing.T) {
	_, err := Check(t.TempDir())
	wantErr(t, err, "not the top of a git worktree", "no repository")
	_, err = Head(t.TempDir())
	wantErr(t, err, "not the top of a git worktree", "Head, no repository")

	dir, db := fixtureDB(t)
	gd := filepath.Join(dir, ".git")
	put(t, filepath.Join(gd, "HEAD"), "garbage\n")
	_, err = Check(dir)
	wantErr(t, err, "not an object id", "garbage HEAD")
	if _, err := Head(dir); err == nil {
		t.Error("Head over garbage")
	}

	put(t, filepath.Join(gd, "HEAD"), sha+"\n")
	_, err = Check(dir)
	wantErr(t, err, "object missing", "a missing commit")

	blob := db.put(typeBlob, []byte("x"))
	treeID := db.put(typeTree, rec("100644", "f", blob))
	put(t, filepath.Join(gd, "HEAD"), treeID+"\n")
	_, err = Check(dir)
	wantErr(t, err, "is a tree, not a commit", "HEAD naming a tree")

	nt := db.put(typeCommit, []byte("parent "+sha+"\n\nmsg\n"))
	put(t, filepath.Join(gd, "HEAD"), nt+"\n")
	_, err = Check(dir)
	wantErr(t, err, "no tree line", "a commit without a tree line")

	c := db.put(typeCommit, []byte("tree "+treeID+"\n\nmsg\n"))
	put(t, filepath.Join(gd, "HEAD"), c+"\n")
	if id, err := Head(dir); err != nil || id != c {
		t.Errorf("Head = %q, %v", id, err)
	}
	_, err = Check(dir)
	wantErr(t, err, "index:", "a missing index")

	put(t, filepath.Join(gd, "index"), "junk")
	_, err = Check(dir)
	wantErr(t, err, "index:", "a junk index")

	// a commit whose tree is broken
	bad := db.put(typeCommit, []byte("tree "+strings.Repeat("7", 40)+"\n\nmsg\n"))
	put(t, filepath.Join(gd, "HEAD"), bad+"\n")
	_, err = Check(dir)
	wantErr(t, err, "object missing", "a missing tree")
}

func TestCheckUnreadableTrackedFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	d := realRepo(t)
	if err := os.Chmod(filepath.Join(d, "f"), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(d, "f"), 0o644)
	_, err := Check(d)
	wantErr(t, err, "hash ", "an unreadable tracked file")
}

func TestHashFile(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "f")
	put(t, p, "hello\n")
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	id, same, err := hashFile(p, fi)
	if err != nil || !same || id != blobID([]byte("hello\n")) {
		t.Errorf("hashFile = %q, %v, %v", id, same, err)
	}
	// an empty file
	e := filepath.Join(d, "e")
	put(t, e, "")
	efi, _ := os.Lstat(e)
	if id, same, err := hashFile(e, efi); err != nil || !same || id != "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391" {
		t.Errorf("empty: %q, %v, %v", id, same, err)
	}
	// open error
	_, _, err = hashFile(filepath.Join(d, "none"), fi)
	wantErr(t, err, "hash ", "a missing file")
	// the stat is another file's
	o := filepath.Join(d, "o")
	put(t, o, "hello\n")
	if _, same, err := hashFile(o, fi); err != nil || same {
		t.Errorf("another file: same=%v err=%v", same, err)
	}
	// the file grew since the stat
	put(t, p, "hello\nmore\n")
	if _, same, err := hashFile(p, fi); err != nil || same {
		t.Errorf("a grown file: same=%v err=%v", same, err)
	}
	// a directory is not a regular file
	dfi, _ := os.Lstat(d)
	if _, same, err := hashFile(d, dfi); err != nil || same {
		t.Errorf("a directory: same=%v err=%v", same, err)
	}
}

// fakeFile is an open file whose Stat and Read are replaced by the test.
type fakeFile struct {
	st     func() (os.FileInfo, error)
	reader *bytes.Reader
	rerr   error
}

func (f *fakeFile) Stat() (os.FileInfo, error) { return f.st() }
func (f *fakeFile) Read(p []byte) (int, error) {
	if f.rerr != nil {
		return 0, f.rerr
	}
	return f.reader.Read(p)
}

type errReadFile struct{ err error }

func (e errReadFile) Stat() (os.FileInfo, error) { return nil, e.err }
func (e errReadFile) Read([]byte) (int, error)   { return 0, e.err }

func TestHashOpenFailures(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "f")
	put(t, p, "hello\n")
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	real := func() (os.FileInfo, error) { return os.Lstat(p) }
	boom := errors.New("boom")

	_, _, err = hashOpen(errReadFile{boom}, p, fi)
	wantErr(t, err, "boom", "a failing Stat")
	_, same, err := hashOpen(&fakeFile{st: real, rerr: boom}, p, fi)
	wantErr(t, err, "boom", "a failing Read")
	if same {
		t.Error("a failing Read reported the file as the same")
	}
	// the file shrank between the Stat and the read: modified, not an error
	_, same, err = hashOpen(&fakeFile{st: real, reader: bytes.NewReader([]byte("hel"))}, p, fi)
	if err != nil || same {
		t.Errorf("a shrunk file: same=%v err=%v", same, err)
	}
	// ... and one that grew past its size is too
	_, same, err = hashOpen(&fakeFile{st: real, reader: bytes.NewReader([]byte("hello\nmore"))}, p, fi)
	if err != nil || same {
		t.Errorf("a grown file: same=%v err=%v", same, err)
	}
	id, same, err := hashOpen(&fakeFile{st: real, reader: bytes.NewReader([]byte("hello\n"))}, p, fi)
	if err != nil || !same || id != blobID([]byte("hello\n")) {
		t.Errorf("an untouched file: %q %v %v", id, same, err)
	}
}

func TestReadBounded(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "f")
	put(t, p, "hello")
	st := func() (os.FileInfo, error) { return os.Lstat(p) }
	boom := errors.New("boom")

	_, err := readBounded(errReadFile{boom}, "n", 10)
	wantErr(t, err, "n: boom", "a failing Stat")
	_, err = readBounded(&fakeFile{st: st, rerr: boom}, "n", 10)
	wantErr(t, err, "n: boom", "a failing Read")
	_, err = readBounded(&fakeFile{st: st, reader: bytes.NewReader(nil)}, "n", 4)
	wantErr(t, err, "at most 4 bytes", "a file over the bound")
	dst := func() (os.FileInfo, error) { return os.Lstat(d) }
	_, err = readBounded(&fakeFile{st: dst, reader: bytes.NewReader(nil)}, "n", 10)
	wantErr(t, err, "not a regular file", "a directory")
	// it grew after the Stat
	_, err = readBounded(&fakeFile{st: st, reader: bytes.NewReader([]byte("0123456789012"))}, "n", 10)
	wantErr(t, err, "grew past 10 bytes", "a file that grew while it was read")
	b, err := readBounded(&fakeFile{st: st, reader: bytes.NewReader([]byte("0123456789"))}, "n", 10)
	if err != nil || string(b) != "0123456789" {
		t.Errorf("a file of exactly the bound: %q, %v", b, err)
	}
}

func TestLocateReadErrors(t *testing.T) {
	// a .git file longer than a gitdir file can be
	dir := t.TempDir()
	put(t, filepath.Join(dir, ".git"), "gitdir: "+strings.Repeat("x", maxRefBytes+10))
	_, err := locate(dir)
	wantErr(t, err, "at most", "an oversized .git file")

	// commondir that is not a readable regular file is an error, not an absence
	r := t.TempDir()
	if err := os.MkdirAll(filepath.Join(r, ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(r, ".git", "commondir"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = locate(r)
	wantErr(t, err, "not a regular file", "commondir is a directory")
}
