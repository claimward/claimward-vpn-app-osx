// SPDX-License-Identifier: BSD-3-Clause

package worktree

// Every refusal of the index and tree parsers is asserted by its OWN message
// (a malformed input is an error through several paths, so "an error" proves
// nothing about one guard), and each boundary is tried on both sides.

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the index's own checksum
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type ie struct {
	path   string
	stage  uint16
	assume bool
	ext    uint16 // nonzero: an extended entry carrying these flags
}

func oidOf(path string) []byte {
	h := sha1.Sum([]byte(path)) //nolint:gosec // a fixture id
	return h[:]
}

func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func be16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }

// entryBytes encodes one index entry. In a version 4 index the path is
// prefix-compressed against prev (strip counts below 128 only).
func entryBytes(ver uint32, prev string, e ie) []byte {
	var b bytes.Buffer
	b.Write(make([]byte, 24))
	b.Write(be32(0o100644))
	b.Write(make([]byte, 12))
	b.Write(oidOf(e.path))
	n := len(e.path)
	if n > flagNameMask {
		n = flagNameMask
	}
	flags := uint16(n) | e.stage<<12
	if e.assume {
		flags |= flagAssumeValid
	}
	if e.ext != 0 {
		flags |= flagExtended
	}
	b.Write(be16(flags))
	if e.ext != 0 {
		b.Write(be16(e.ext))
	}
	if ver == 4 {
		common := 0
		for common < len(prev) && common < len(e.path) && prev[common] == e.path[common] {
			common++
		}
		b.WriteByte(byte(len(prev) - common))
		b.WriteString(e.path[common:])
		b.WriteByte(0)
		return b.Bytes()
	}
	b.WriteString(e.path)
	for target := (b.Len() + 8) &^ 7; b.Len() < target; {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func indexOf(ver, count uint32, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString("DIRC")
	b.Write(be32(ver))
	b.Write(be32(count))
	b.Write(body)
	sum := sha1.Sum(b.Bytes()) //nolint:gosec // see above
	b.Write(sum[:])
	return b.Bytes()
}

func buildIndex(ver uint32, tail []byte, es ...ie) []byte {
	var body bytes.Buffer
	prev := ""
	for _, e := range es {
		body.Write(entryBytes(ver, prev, e))
		prev = e.path
	}
	body.Write(tail)
	return indexOf(ver, uint32(len(es)), body.Bytes())
}

func extBytes(sig string, size uint32, data string) []byte {
	return append(append([]byte(sig), be32(size)...), data...)
}

func wantErr(t *testing.T, err error, sub, what string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), sub) {
		t.Errorf("%s: error %v, want one containing %q", what, err, sub)
	}
}

func TestParseIndexAccepts(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	var lens []ie
	for n := 1; n <= 17; n++ {
		lens = append(lens, ie{path: long(n)})
	}
	tree := extBytes("TREE", 3, "abc")
	cases := []struct {
		name  string
		b     []byte
		paths []string
	}{
		{"no entries", buildIndex(2, nil), nil},
		{"two entries", buildIndex(2, nil, ie{path: "a"}, ie{path: "b/c"}), []string{"a", "b/c"}},
		{"every padding length", indexOf(2, 17, func() []byte {
			var b []byte
			for _, e := range lens {
				b = append(b, entryBytes(2, "", e)...)
			}
			return b
		}()), nil},
		{"version 3", buildIndex(3, nil, ie{path: "a"}), []string{"a"}},
		{"version 4 prefixes", buildIndex(4, nil, ie{path: "dir/a"}, ie{path: "dir/b"}, ie{path: "e"}), []string{"dir/a", "dir/b", "e"}},
		{"version 4 strips the whole previous path", buildIndex(4, nil, ie{path: "ab"}, ie{path: "c"}), []string{"ab", "c"}},
		{"name of 4094 bytes", buildIndex(2, nil, ie{path: long(4094)}), []string{long(4094)}},
		{"name of 4095 bytes", buildIndex(2, nil, ie{path: long(4095)}), []string{long(4095)}},
		{"name of 4096 bytes", buildIndex(2, nil, ie{path: long(4096)}), []string{long(4096)}},
		{"stages of one path", buildIndex(2, nil, ie{path: "a", stage: 1}, ie{path: "a", stage: 2}, ie{path: "a", stage: 3}), []string{"a", "a", "a"}},
		{"optional extensions", buildIndex(2, append(append(tree, extBytes("AAAA", 0, "")...), extBytes("ZZZZ", 1, "x")...), ie{path: "a"}), []string{"a"}},
		{"sdir is the one required extension read", buildIndex(2, extBytes("sdir", 0, "")), nil},
		{"extension of zero bytes ends the file", buildIndex(2, extBytes("TREE", 0, "")), nil},
	}
	for _, c := range cases {
		es, err := ParseIndex(c.b)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.paths == nil {
			continue
		}
		if len(es) != len(c.paths) {
			t.Errorf("%s: %d entries, want %d", c.name, len(es), len(c.paths))
			continue
		}
		for i, e := range es {
			if e.Path != c.paths[i] || e.Mode != "100644" || e.OID != hex.EncodeToString(oidOf(c.paths[i])) {
				t.Errorf("%s: entry %d = %+v", c.name, i, e)
			}
		}
	}
	es, err := ParseIndex(indexOf(2, 17, func() []byte {
		var b []byte
		for _, e := range lens {
			b = append(b, entryBytes(2, "", e)...)
		}
		return b
	}()))
	if err != nil || len(es) != 17 {
		t.Errorf("17 names of 1..17 bytes: %d entries, %v", len(es), err)
	}
}

func TestParseIndexFlags(t *testing.T) {
	es, err := ParseIndex(buildIndex(3, nil,
		ie{path: "a", assume: true},
		ie{path: "b", ext: extSkipWorktree},
		ie{path: "c", ext: extIntentToAdd},
		ie{path: "d", ext: 1},
		ie{path: "e", stage: 2}))
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		hidden bool
		stage  string
	}{{true, "0"}, {true, "0"}, {false, "i"}, {false, "0"}, {false, "2"}}
	for i, w := range want {
		if es[i].Hidden != w.hidden || es[i].Stage != w.stage {
			t.Errorf("entry %d = hidden %v stage %q, want %v %q", i, es[i].Hidden, es[i].Stage, w.hidden, w.stage)
		}
	}
}

func TestParseIndexRefuses(t *testing.T) {
	h := func(path string) []byte { return entryBytes(2, "", ie{path: path})[:62] }
	bad := func(b []byte, i int) []byte {
		c := append([]byte{}, b...)
		c[i] ^= 0xff
		return c
	}
	good := buildIndex(2, nil, ie{path: "a"})
	padded := entryBytes(2, "", ie{path: "abc"})
	padded[len(padded)-1] = 1
	h3ext := make([]byte, 62)
	h3ext[60] = 0x40
	cases := []struct {
		name string
		b    []byte
		want string
	}{
		{"31 bytes", indexOf(2, 0, nil)[:31], "too short"},
		{"signature", bad(good, 0), "bad signature"},
		{"version 1", indexOf(1, 0, nil), "version 1"},
		{"version 5", indexOf(5, 0, nil), "version 5"},
		{"checksum", bad(good, len(good)-1), "checksum"},
		{"checksum covers the body", bad(good, 50), "checksum"},
		{"checksum covers the header", bad(good, 11), "checksum"},
		{"count beyond the body", indexOf(2, 1, nil), "more than the file holds"},
		{"second entry truncated", indexOf(2, 2, append(entryBytes(2, "", ie{path: "a"}), make([]byte, 61)...)), "truncated entry"},
		{"extended entry of 62 bytes", indexOf(3, 1, h3ext), "truncated entry"},
		{"extended entry of 63 bytes", indexOf(3, 1, append(h3ext, 0)), "truncated entry"},
		{"extended entry of 64 bytes", indexOf(3, 1, append(h3ext, 0, 0)), "unterminated path"},
		{"extended flags in version 2", buildIndex(2, nil, ie{path: "a", ext: 1}), "extended flags in a version 2"},
		{"version 4 without a prefix length", indexOf(4, 1, make([]byte, 62)), "bad path prefix length"},
		{"version 4 strip beyond the previous path", indexOf(4, 1, append(h("a"), 1, 'a', 0)), "bad path prefix length"},
		{"version 4 second strip beyond", indexOf(4, 2, append(append(h("a"), 0, 'a', 0), append(h("b"), 2, 'b', 0)...)), "bad path prefix length"},
		{"version 4 unterminated", indexOf(4, 1, append(h("a"), 0, 'a', 'b')), "unterminated path"},
		{"version 2 name cut short", indexOf(2, 1, append(h("ab"), 'a', 'b')), "unterminated path"},
		{"version 2 name not closed", indexOf(2, 1, append(h("ab"), 'a', 'b', 'X')), "unterminated path"},
		{"version 2 long name not closed", indexOf(2, 1, append(entryBytes(2, "", ie{path: strings.Repeat("a", 4095)})[:62], bytes.Repeat([]byte{'a'}, 5000)...)), "unterminated path"},
		{"padding", indexOf(2, 1, padded), "padding is not NUL"},
		{"padding cut short", indexOf(2, 1, entryBytes(2, "", ie{path: "abc"})[:66]), "truncated entry"},
		{"empty path", buildIndex(2, nil, ie{path: ""}), "bad path"},
		{"path of 4097 bytes", buildIndex(2, nil, ie{path: strings.Repeat("a", 4097)}), "bad path"},
		{"descending", buildIndex(2, nil, ie{path: "b"}, ie{path: "a"}), "out of order"},
		{"repeated", buildIndex(2, nil, ie{path: "a"}, ie{path: "a"}), "out of order"},
		{"stage descending", buildIndex(2, nil, ie{path: "a", stage: 2}, ie{path: "a", stage: 1}), "out of order"},
		{"stage repeated", buildIndex(2, nil, ie{path: "a", stage: 1}, ie{path: "a", stage: 1}), "out of order"},
		{"extension of 7 bytes", buildIndex(2, []byte("TREE\x00\x00\x00")), "truncated extension"},
		{"extension overruns", buildIndex(2, extBytes("TREE", 5, "abcd")), "overruns"},
		{"link", buildIndex(2, extBytes("link", 0, "")), "split index"},
		{"lower-case extension", buildIndex(2, extBytes("abcd", 0, "")), "unknown required extension"},
		{"extension below A", buildIndex(2, extBytes("@AAA", 0, "")), "unknown required extension"},
		{"extension above Z", buildIndex(2, extBytes("[AAA", 0, "")), "unknown required extension"},
		{"extension of digits", buildIndex(2, extBytes("1AAA", 0, "")), "unknown required extension"},
	}
	for _, c := range cases {
		_, err := ParseIndex(c.b)
		wantErr(t, err, c.want, c.name)
	}
}

func TestParseIndexBounds(t *testing.T) {
	defer func(v int) { MaxTracked = v }(MaxTracked)
	MaxTracked = 2
	if _, err := ParseIndex(buildIndex(2, nil, ie{path: "a"}, ie{path: "b"})); err != nil {
		t.Errorf("as many entries as MaxTracked: %v", err)
	}
	_, err := ParseIndex(buildIndex(2, nil, ie{path: "a"}, ie{path: "b"}, ie{path: "c"}))
	wantErr(t, err, "more than", "one more entry than MaxTracked")
}

func TestReadIndexBounds(t *testing.T) {
	dir := t.TempDir()
	b := buildIndex(2, nil, ie{path: "a"})
	p := filepath.Join(dir, "index")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(v int64) { MaxIndexBytes = v }(MaxIndexBytes)
	MaxIndexBytes = int64(len(b))
	if es, err := ReadIndex(p); err != nil || len(es) != 1 {
		t.Errorf("a file of exactly MaxIndexBytes: %v, %v", es, err)
	}
	MaxIndexBytes = int64(len(b)) - 1
	_, err := ReadIndex(p)
	wantErr(t, err, "at most", "a file one byte over MaxIndexBytes")
	MaxIndexBytes = 1 << 30
	_, err = ReadIndex(dir)
	wantErr(t, err, "not a regular file", "a directory")
	if _, err := ReadIndex(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Errorf("a missing index: %v", err)
	}
}

func TestIndexVarint(t *testing.T) {
	ok := []struct {
		b    []byte
		v    uint64
		n    int
		what string
	}{
		{[]byte{0x00}, 0, 1, "zero"},
		{[]byte{0x7f}, 127, 1, "one byte"},
		{[]byte{0x81, 0x00}, 256, 2, "two bytes"},
		{[]byte{0x80, 0x00, 'x'}, 128, 2, "stops at the last byte"},
		{append(bytes.Repeat([]byte{0x80}, 8), 0), 0, 9, "nine bytes"},
	}
	for _, c := range ok {
		v, n, err := indexVarint(c.b)
		if err != nil || n != c.n || (c.v != 0 && v != c.v) {
			t.Errorf("%s: %d, %d, %v; want %d, %d", c.what, v, n, err, c.v, c.n)
		}
	}
	if v, _, _ := indexVarint([]byte{0x81, 0x00}); v != 256 {
		t.Errorf("0x81 0x00 = %d, want 256 (the offset encoding)", v)
	}
	for _, b := range [][]byte{nil, {0x80}, {0xff, 0xff}, append(bytes.Repeat([]byte{0x80}, 9), 0)} {
		if _, _, err := indexVarint(b); err == nil {
			t.Errorf("% x: no error", b)
		}
	}
}

func treeRec(mode, name string, id byte) []byte {
	return append([]byte(mode+" "+name+"\x00"), bytes.Repeat([]byte{id}, 20)...)
}

func TestParseTreeAccepts(t *testing.T) {
	var b []byte
	for i, m := range []string{"100644", "100755", "120000", "160000", "40000"} {
		b = append(b, treeRec(m, "n"+m, byte(i+1))...)
	}
	b = append(b, treeRec("100644", ".gitignore", 9)...)
	b = append(b, treeRec("100644", "..a", 9)...)
	b = append(b, treeRec("100644", "a b", 9)...)
	b = append(b, treeRec("100644", "git~2", 9)...)
	es, err := parseTree(b)
	if err != nil || len(es) != 9 {
		t.Fatalf("%d entries, %v", len(es), err)
	}
	if es[4].mode != "40000" || es[4].name != "n40000" || es[4].id != strings.Repeat("05", 20) {
		t.Errorf("entry 4 = %+v", es[4])
	}
	if es, err := parseTree(nil); err != nil || len(es) != 0 {
		t.Errorf("an empty tree: %v, %v", es, err)
	}
}

func TestParseTreeRefuses(t *testing.T) {
	id := bytes.Repeat([]byte{7}, 20)
	cases := []struct {
		name string
		b    []byte
		want string
	}{
		{"no space", []byte("100644"), "bad mode"},
		{"mode of 7 digits", append([]byte("1006440 f\x00"), id...), "bad mode"},
		{"empty mode", append([]byte(" f\x00"), id...), "unsupported mode"},
		{"unknown mode", append([]byte("100664 f\x00"), id...), "unsupported mode"},
		{"no NUL", []byte("100644 f"), "truncated entry"},
		{"id of 19 bytes", append([]byte("100644 f\x00"), id[:19]...), "truncated entry"},
		{"no id", []byte("100644 f\x00"), "truncated entry"},
		{"empty name", treeRec("100644", "", 1), "entry name"},
		{"dot", treeRec("100644", ".", 1), "entry name"},
		{"dot dot", treeRec("100644", "..", 1), "entry name"},
		{"slash", treeRec("100644", "a/b", 1), "entry name"},
		{".git", treeRec("100644", ".git", 1), "entry name"},
		{".GIT", treeRec("40000", ".GIT", 1), "entry name"},
		{"git~1", treeRec("100644", "git~1", 1), "entry name"},
	}
	for _, c := range cases {
		_, err := parseTree(c.b)
		wantErr(t, err, c.want, c.name)
	}
	defer func(v int) { MaxTracked = v }(MaxTracked)
	MaxTracked = 2
	two := append(treeRec("100644", "a", 1), treeRec("100644", "b", 1)...)
	if _, err := parseTree(two); err != nil {
		t.Errorf("as many entries as MaxTracked: %v", err)
	}
	_, err := parseTree(append(two, treeRec("100644", "c", 1)...))
	wantErr(t, err, "more than", "one more entry than MaxTracked")
}
