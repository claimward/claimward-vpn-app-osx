// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"bytes"
	"compress/zlib"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The package must never start a process: a repository's configuration can
// then not make anything run on its behalf. This reads the non-test sources and
// fails on the os/exec import and on every direct way to start a process.
func TestNoProcessIsStarted(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	banned := map[string]bool{
		"os.StartProcess": true, "syscall.Exec": true, "syscall.ForkExec": true,
		"syscall.StartProcess": true, "unix.Exec": true, "unix.ForkExec": true,
	}
	scanned := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		scanned++
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); p == "os/exec" || p == "plugin" {
				t.Errorf("%s imports %s", f, p)
			}
		}
		ast.Inspect(af, func(n ast.Node) bool {
			if se, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := se.X.(*ast.Ident); ok && banned[id.Name+"."+se.Sel.Name] {
					t.Errorf("%s: %s.%s", fset.Position(se.Pos()), id.Name, se.Sel.Name)
				}
			}
			return true
		})
	}
	if scanned < 4 {
		t.Errorf("scanned %d sources, want at least 4: the guard read nothing", scanned)
	}
}

// gitErr runs git to BUILD a fixture and returns its failure instead of ending
// the test.
func gitErr(dir string, args ...string) (string, error) {
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	c.Env = fixtureEnv()
	out, err := c.CombinedOutput()
	return string(out), err
}

// writeLoose stores a loose object of any content under any id.
func writeLoose(t *testing.T, d, id string, raw []byte) {
	t.Helper()
	p := filepath.Join(d, ".git", "objects", id[:2], id[2:])
	_ = os.Chmod(p, 0o644)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	zw := zlib.NewWriter(&b)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	if err := os.WriteFile(p, b.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
}

func mustFail(t *testing.T, d, what string) {
	t.Helper()
	if r, err := Check(d); err == nil {
		t.Errorf("%s: Check = %+v, nil; want an error", what, r)
	}
}

// An object whose content does not hash to its id is a forged database.
func TestForgedObjectIsRefused(t *testing.T) {
	for _, rev := range []string{"HEAD", "HEAD^{tree}"} {
		d := realRepo(t)
		id := strings.TrimSpace(git(t, d, "rev-parse", rev))
		writeLoose(t, d, id, []byte("blob 3\x00abc"))
		mustFail(t, d, "forged "+rev)
	}
	d := realRepo(t)
	id := strings.TrimSpace(git(t, d, "rev-parse", "HEAD:f"))
	writeLoose(t, d, id, []byte("blob 1\x002")) // the worktree matches the forgery, not the commit
	write(t, d, "f", "2")
	if r, err := Check(d); err == nil && r.Clean() {
		t.Errorf("forged blob and matching worktree: clean")
	}
}

func TestAlternatesAreRefused(t *testing.T) {
	for _, name := range []string{"alternates", "http-alternates"} {
		d := realRepo(t)
		if err := os.MkdirAll(filepath.Join(d, ".git", "objects", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(d, ".git", "objects", "info"), name, d+"/.git/objects\n")
		mustFail(t, d, name)
	}
}

func TestMissingObjectIsAnError(t *testing.T) {
	d := realRepo(t)
	id := strings.TrimSpace(git(t, d, "rev-parse", "HEAD^{tree}"))
	if err := os.Remove(filepath.Join(d, ".git", "objects", id[:2], id[2:])); err != nil {
		_ = os.Chmod(filepath.Join(d, ".git", "objects", id[:2]), 0o755)
		if err := os.Remove(filepath.Join(d, ".git", "objects", id[:2], id[2:])); err != nil {
			t.Fatal(err)
		}
	}
	mustFail(t, d, "missing tree")
}

func TestSHA256IsRefused(t *testing.T) {
	d := t.TempDir()
	if _, err := gitErr(d, "init", "-q", "--object-format=sha256"); err != nil {
		t.Skip("this git has no sha256 repositories")
	}
	write(t, d, "f", "1")
	git(t, d, "add", "f")
	git(t, d, "commit", "-q", "-m", "f")
	mustFail(t, d, "sha256")
}

func TestReftableIsRefused(t *testing.T) {
	d := t.TempDir()
	if _, err := gitErr(d, "init", "-q", "--ref-format=reftable"); err != nil {
		t.Skip("this git has no reftable")
	}
	write(t, d, "f", "1")
	git(t, d, "add", "f")
	git(t, d, "commit", "-q", "-m", "f")
	mustFail(t, d, "reftable")
}

// Packed objects and packed refs are the common state of a real clone.
func TestPackedObjectsAndRefs(t *testing.T) {
	d := realRepo(t)
	write(t, d, "g", "2")
	git(t, d, "add", "g")
	git(t, d, "commit", "-q", "-m", "g")
	write(t, d, "f", "11")
	git(t, d, "commit", "-q", "-a", "-m", "f again")
	git(t, d, "gc", "-q", "--aggressive", "--prune=now")
	git(t, d, "pack-refs", "--all")
	cleanWant(t, d, true, "after gc")
	write(t, d, "g", "3")
	cleanWant(t, d, false, "edit after gc")
	head, err := Head(d)
	if err != nil || head != strings.TrimSpace(git(t, d, "rev-parse", "HEAD")) {
		t.Errorf("Head = %q, %v", head, err)
	}
}

func TestDetachedHeadAndLinkedWorktree(t *testing.T) {
	d := realRepo(t)
	git(t, d, "checkout", "-q", "--detach")
	cleanWant(t, d, true, "detached")
	l := filepath.Join(t.TempDir(), "linked")
	git(t, d, "worktree", "add", "-q", "-b", "other", l)
	cleanWant(t, l, true, "linked worktree")
	write(t, l, "f", "x")
	cleanWant(t, l, false, "edited linked worktree")
	h, err := Head(l)
	if err != nil || h != strings.TrimSpace(git(t, l, "rev-parse", "HEAD")) {
		t.Errorf("Head(linked) = %q, %v", h, err)
	}
}

func TestStagedAndIntentToAddAreDirty(t *testing.T) {
	d := realRepo(t)
	write(t, d, "f", "2")
	git(t, d, "add", "f") // staged and in the worktree, not committed
	cleanWant(t, d, false, "staged change")
	git(t, d, "reset", "-q", "--hard")
	cleanWant(t, d, true, "reset")
	write(t, d, "n", "new")
	git(t, d, "add", "-N", "n")
	cleanWant(t, d, false, "intent to add")
	git(t, d, "reset", "-q", "n")
	git(t, d, "rm", "-q", "--cached", "f")
	cleanWant(t, d, false, "removed from the index")
}

func TestUnmergedIsDirty(t *testing.T) {
	d := realRepo(t)
	git(t, d, "checkout", "-q", "-b", "b")
	write(t, d, "f", "b")
	git(t, d, "commit", "-q", "-a", "-m", "b")
	git(t, d, "checkout", "-q", "-")
	write(t, d, "f", "a")
	git(t, d, "commit", "-q", "-a", "-m", "a")
	if _, err := gitErr(d, "merge", "b"); err == nil {
		t.Fatal("merge did not conflict")
	}
	cleanWant(t, d, false, "unmerged")
}

func TestBoundsAreRefusals(t *testing.T) {
	d := realRepo(t)
	defer func(v int) { MaxObject = v }(MaxObject)
	MaxObject = 0
	write(t, d, "f", "1")
	mustFail(t, d, "object larger than MaxObject")
	MaxObject = 64 << 20

	defer func(v int) { MaxTracked = v }(MaxTracked)
	write(t, d, "u1", "")
	write(t, d, "u2", "")
	MaxTracked = 1
	mustFail(t, d, "more entries than MaxTracked")
}

func TestOversizedIndexIsRefused(t *testing.T) {
	d := realRepo(t)
	defer func(v int64) { MaxIndexBytes = v }(MaxIndexBytes)
	MaxIndexBytes = 16
	mustFail(t, d, "index over MaxIndexBytes")
}

func TestUnreadableRepositoriesAreErrors(t *testing.T) {
	d := t.TempDir()
	mustFail(t, d, "no .git")
	if err := os.WriteFile(filepath.Join(d, ".git"), []byte("gitdir: /nonexistent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustFail(t, d, "gitdir to nowhere")
	if _, err := Head(d); err == nil {
		t.Error("Head of a broken gitdir: nil")
	}
}

func FuzzParseIndex(f *testing.F) {
	f.Add([]byte("DIRC\x00\x00\x00\x02\x00\x00\x00\x00"))
	f.Add([]byte("DIRC\x00\x00\x00\x04\x00\x00\x00\x01"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		es, err := ParseIndex(b)
		if err == nil && len(es) > MaxTracked {
			t.Fatalf("%d entries over the bound", len(es))
		}
	})
}

func FuzzParseTree(f *testing.F) {
	f.Add([]byte("100644 f\x00" + strings.Repeat("a", 20)))
	f.Add([]byte("40000 d\x00" + strings.Repeat("b", 20) + "160000 s\x00" + strings.Repeat("c", 20)))
	f.Add([]byte("100644 \x00"))
	f.Fuzz(func(t *testing.T, b []byte) {
		es, err := parseTree(b)
		if err == nil {
			for _, e := range es {
				if e.name == "" || strings.ContainsRune(e.name, '/') || isDotGit(e.name) {
					t.Fatalf("accepted entry name %q", e.name)
				}
			}
		}
	})
}

func FuzzApplyDelta(f *testing.F) {
	f.Add([]byte("hello world"), []byte{11, 5, 0x91, 0, 5})
	f.Add([]byte{}, []byte{0, 3, 3, 'a', 'b', 'c'})
	f.Add([]byte("x"), []byte{1, 0xff, 0x80})
	f.Fuzz(func(t *testing.T, base, d []byte) {
		out, err := applyDelta(base, d)
		if err == nil && len(out) > MaxObject {
			t.Fatalf("delta produced %d bytes over the bound", len(out))
		}
	})
}

// FuzzPack feeds arbitrary bytes as an index and a pack: opening and reading
// must return an error, never panic or run away.
func FuzzPack(f *testing.F) {
	f.Add([]byte("\xfftOc\x00\x00\x00\x02"), []byte("PACK\x00\x00\x00\x02\x00\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, idx, pk []byte) {
		p, err := newPack(bytes.NewReader(idx), int64(len(idx)), bytes.NewReader(pk), int64(len(pk)))
		if err != nil {
			return
		}
		var id [20]byte
		if off, ok, err := p.find(id); err == nil && ok {
			_, _, _ = p.readAt(&store{}, off)
		}
	})
}
