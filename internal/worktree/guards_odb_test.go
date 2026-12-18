// SPDX-License-Identifier: BSD-3-Clause

package worktree

// Guards of the object database reader, each asserted by its own message, with
// packs and pack indexes built by hand (no git involved).

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func zl(data []byte) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	_, _ = w.Write(data)
	_ = w.Close()
	return b.Bytes()
}

func packHdr(t, size int) []byte {
	c := byte(t<<4) | byte(size&15)
	size >>= 4
	var out []byte
	for size > 0 {
		out = append(out, c|0x80)
		c = byte(size & 0x7f)
		size >>= 7
	}
	return append(out, c)
}

func ofsEnc(ofs int) []byte {
	buf := []byte{byte(ofs & 0x7f)}
	for ofs >>= 7; ofs > 0; ofs >>= 7 {
		ofs--
		buf = append([]byte{0x80 | byte(ofs&0x7f)}, buf...)
	}
	return buf
}

func dvarint(v int) []byte {
	var b []byte
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}

// mkDelta encodes target as one copy of the common prefix of base and inserts.
func mkDelta(base, target []byte) []byte {
	d := append(dvarint(len(base)), dvarint(len(target))...)
	p := 0
	for p < len(base) && p < len(target) && base[p] == target[p] && p < 0xffff {
		p++
	}
	if p > 0 {
		op, args := byte(0x80), []byte{}
		if p&0xff != 0 {
			op |= 0x10
			args = append(args, byte(p))
		}
		if p>>8 != 0 {
			op |= 0x20
			args = append(args, byte(p>>8))
		}
		d = append(append(d, op), args...)
	}
	for rest := target[p:]; len(rest) > 0; {
		n := min(len(rest), 127)
		d = append(append(d, byte(n)), rest[:n]...)
		rest = rest[n:]
	}
	return d
}

type pk struct{ buf bytes.Buffer }

func newPk() *pk {
	p := &pk{}
	p.buf.WriteString("PACK")
	p.buf.Write(be32(2))
	p.buf.Write(be32(0))
	return p
}

func (p *pk) add(entry ...[]byte) int {
	off := p.buf.Len()
	for _, e := range entry {
		p.buf.Write(e)
	}
	return off
}

func (p *pk) full(t objType, data []byte) int { return p.add(packHdr(int(t), len(data)), zl(data)) }

func (p *pk) ofs(base int, delta []byte) int {
	return p.add(packHdr(6, len(delta)), ofsEnc(p.buf.Len()-base), zl(delta))
}

func (p *pk) ref(id [20]byte, delta []byte) int {
	return p.add(packHdr(7, len(delta)), id[:], zl(delta))
}

func (p *pk) bytes() []byte { return append(append([]byte{}, p.buf.Bytes()...), make([]byte, 20)...) }

type ixe struct {
	id      [20]byte
	off     uint64
	force64 bool
}

func buildIdx(es []ixe) []byte {
	sort.Slice(es, func(i, j int) bool { return bytes.Compare(es[i].id[:], es[j].id[:]) < 0 })
	var b bytes.Buffer
	b.Write([]byte("\xfftOc"))
	b.Write(be32(2))
	var fan [256]uint32
	for _, e := range es {
		for i := int(e.id[0]); i < 256; i++ {
			fan[i]++
		}
	}
	for _, f := range fan {
		b.Write(be32(f))
	}
	for _, e := range es {
		b.Write(e.id[:])
	}
	for range es {
		b.Write(be32(0))
	}
	var big []byte
	for _, e := range es {
		if e.off >= 1<<31 || e.force64 {
			b.Write(be32(0x80000000 | uint32(len(big)/8)))
			big = binary.BigEndian.AppendUint64(big, e.off)
		} else {
			b.Write(be32(uint32(e.off)))
		}
	}
	b.Write(big)
	b.Write(make([]byte, 40))
	return b.Bytes()
}

func openPk(t *testing.T, p *pk, es []ixe) (*pack, error) {
	t.Helper()
	idx, pb := buildIdx(es), p.bytes()
	return newPack(bytes.NewReader(idx), int64(len(idx)), bytes.NewReader(pb), int64(len(pb)))
}

func idOfByte(first, rest byte) (id [20]byte) {
	for i := range id {
		id[i] = rest
	}
	id[0] = first
	return
}

func TestNewPackRefuses(t *testing.T) {
	p := newPk()
	p.full(typeBlob, []byte("x"))
	idx, pb := buildIdx(nil), p.bytes()
	tamper := func(b []byte, f func([]byte)) []byte {
		c := append([]byte{}, b...)
		f(c)
		return c
	}
	open := func(idx, pb []byte) error {
		_, err := newPack(bytes.NewReader(idx), int64(len(idx)), bytes.NewReader(pb), int64(len(pb)))
		return err
	}
	if err := open(idx, pb); err != nil {
		t.Fatalf("an empty index of exactly the minimum size: %v", err)
	}
	if err := open(idx, make([]byte, 0)); err == nil {
		t.Error("an empty pack: no error")
	}
	wantErr(t, open(idx[:len(idx)-1], pb), "too short", "an index one byte short")
	wantErr(t, open(tamper(idx, func(b []byte) { b[0] = 0 }), pb), "only version 2", "index magic")
	wantErr(t, open(tamper(idx, func(b []byte) { b[7] = 3 }), pb), "only version 2", "index version 3")
	wantErr(t, open(tamper(idx, func(b []byte) { b[7] = 1 }), pb), "only version 2", "index version 1")
	wantErr(t, open(tamper(idx, func(b []byte) { b[8+4*10+3] = 1 }), pb), "fan-out", "a decreasing fan-out")
	wantErr(t, open(tamper(idx, func(b []byte) { b[8+4*255+3] = 1 }), pb), "smaller than its object count", "a count beyond the index")
	wantErr(t, open(idx, pb[:31]), "pack too short", "a pack of 31 bytes")
	wantErr(t, open(idx, tamper(pb, func(b []byte) { b[0] = 'X' })), "bad header", "pack magic")
	wantErr(t, open(idx, tamper(pb, func(b []byte) { b[7] = 1 })), "bad header", "pack version 1")
	wantErr(t, open(idx, tamper(pb, func(b []byte) { b[7] = 4 })), "bad header", "pack version 4")
	if err := open(idx, tamper(pb, func(b []byte) { b[7] = 3 })); err != nil {
		t.Errorf("pack version 3: %v", err)
	}
	if err := open(idx, make([]byte, 32)); err == nil {
		t.Error("a pack of zeros: no error")
	}
	// a fan-out that is flat except for the last step is not decreasing
	one := buildIdx([]ixe{{id: idOfByte(0xff, 1), off: 12}})
	if err := open(one, pb); err != nil {
		t.Errorf("one object: %v", err)
	}
}

func TestPackFindAndOffsets(t *testing.T) {
	p := newPk()
	p.full(typeBlob, []byte("x"))
	pb := p.bytes()
	maxOff := int64(len(pb)) - 20
	ids := []ixe{
		{id: idOfByte(0x00, 0x00), off: 12},
		{id: idOfByte(0x00, 0x01), off: 12},
		{id: idOfByte(0x00, 0x02), off: 12},
		{id: idOfByte(0x80, 0x00), off: uint64(maxOff - 1)},
		{id: idOfByte(0xff, 0xff), off: 13, force64: true},
	}
	pa, err := openPk(t, p, append([]ixe{}, ids...))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ids {
		off, ok, err := pa.find(e.id)
		if err != nil || !ok || off != int64(e.off) {
			t.Errorf("find %x = %d, %v, %v; want %d", e.id[:2], off, ok, err, e.off)
		}
	}
	for _, id := range [][20]byte{idOfByte(0x00, 0x03), idOfByte(0x01, 0), idOfByte(0x7f, 0xff), idOfByte(0x80, 0x01), idOfByte(0xff, 0xfe)} {
		if _, ok, err := pa.find(id); ok || err != nil {
			t.Errorf("find %x of an absent id = %v, %v", id[:2], ok, err)
		}
	}
	for _, c := range []struct {
		name string
		off  uint64
		want string
	}{
		{"offset 11", 11, "outside the pack"},
		{"offset 0", 0, "outside the pack"},
		{"offset at the trailer", uint64(maxOff), "outside the pack"},
		{"offset beyond the trailer", uint64(maxOff) + 100, "outside the pack"},
		{"64-bit at 1<<62", 1 << 62, "outside the pack"},
		{"64-bit past 1<<62", 1<<62 + 1, "offset too large"},
	} {
		pa, err := openPk(t, p, []ixe{{id: idOfByte(1, 1), off: c.off}})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = pa.find(idOfByte(1, 1))
		wantErr(t, err, c.want, c.name)
	}
	// a 64-bit table entry that lies beyond the index
	idx := buildIdx([]ixe{{id: idOfByte(1, 1), off: 12, force64: true}})
	binary.BigEndian.PutUint32(idx[8+1024+20+4:], 0x80000001)
	pa, err = newPack(bytes.NewReader(idx), int64(len(idx)), bytes.NewReader(pb), int64(len(pb)))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = pa.find(idOfByte(1, 1))
	wantErr(t, err, "64-bit offset out of the table", "a table index past the table")
	// ... and the last entry of a two-entry table is in
	two := buildIdx([]ixe{{id: idOfByte(1, 1), off: 12, force64: true}, {id: idOfByte(2, 2), off: 13, force64: true}})
	pa, err = newPack(bytes.NewReader(two), int64(len(two)), bytes.NewReader(pb), int64(len(pb)))
	if err != nil {
		t.Fatal(err)
	}
	if off, ok, err := pa.find(idOfByte(2, 2)); err != nil || !ok || off != 13 {
		t.Errorf("last 64-bit entry = %d, %v, %v", off, ok, err)
	}
	// a read error of the index file is an error, not an absence
	short := bytes.NewReader(idx[:idxHeader+10])
	broken := &pack{idx: short, pk: bytes.NewReader(pb), idxSz: int64(len(idx)), pkSz: int64(len(pb)), fan: pa.fan, shaAt: idxHeader, offAt: pa.offAt, off64At: pa.off64At, maxOff: maxOff}
	broken.fan[255] = 1
	broken.fan[1] = 1
	_, _, err = broken.find(idOfByte(1, 1))
	wantErr(t, err, "pack index: EOF", "find over a truncated index")
	broken.fan[0] = 0
	_, _, err = broken.offset(0)
	wantErr(t, err, "pack index: EOF", "offset over a truncated index")
}

// TestShortReadsAreErrors: a file that is shorter than its own size says (it was
// truncated after the stat) is an error from the read, not a table of zeros.
func TestShortReadsAreErrors(t *testing.T) {
	p := newPk()
	p.full(typeBlob, []byte("x"))
	pb := p.bytes()
	idx := buildIdx([]ixe{{id: idOfByte(1, 1), off: 12, force64: true}})
	open := func(idx, pb []byte, idxSz, pkSz int) (*pack, error) {
		return newPack(bytes.NewReader(idx), int64(idxSz), bytes.NewReader(pb), int64(pkSz))
	}
	_, err := open(idx[:100], pb, len(idx), len(pb))
	wantErr(t, err, "pack index: EOF", "an index read cut short")
	_, err = open(idx, pb[:8], len(idx), len(pb))
	wantErr(t, err, "pack: EOF", "a pack header read cut short")

	// the 4-byte offset table is missing, then the 64-bit table is
	pa, err := open(idx, pb, len(idx), len(pb))
	if err != nil {
		t.Fatal(err)
	}
	pa.idx = bytes.NewReader(idx[:pa.offAt])
	_, _, err = pa.offset(0)
	wantErr(t, err, "pack index: EOF", "the offset table is cut off")
	pa.idx = bytes.NewReader(idx[:pa.off64At])
	_, _, err = pa.offset(0)
	wantErr(t, err, "pack index: EOF", "the 64-bit table is cut off")
}

func TestStoreReadErrors(t *testing.T) {
	// a pack index that fails while it is searched is an error, not "not in this pack"
	d := newDB(t)
	p := newPk()
	off := p.full(typeBlob, []byte("x"))
	id := idOfByte(0x42, 0x42)
	withPack(d, p, []ixe{{id: id, off: uint64(off)}})
	d.s.packs[0].idx = bytes.NewReader(nil)
	_, _, err := d.s.get(hex.EncodeToString(id[:]))
	wantErr(t, err, "pack index: EOF", "a failing index search")

	// a loose object with a good zlib header and a corrupt stream
	d = newDB(t)
	h := strings.Repeat("ab", 20)
	d.putRaw(h, []byte{0x78, 0x9c, 0xff, 0xff, 0xff, 0xff, 0xff})
	_, _, err = d.s.get(h)
	wantErr(t, err, "flate", "a corrupt loose object stream")
}

type testDB struct {
	t *testing.T
	s *store
}

func newDB(t *testing.T) *testDB {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "objects")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &testDB{t, &store{objDir: dir}}
}

func (d *testDB) putRaw(id string, raw []byte) {
	d.t.Helper()
	p := filepath.Join(d.s.objDir, id[:2], id[2:])
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d *testDB) put(ty objType, data []byte) string {
	d.t.Helper()
	id := objectID(ty, data)
	h := hex.EncodeToString(id[:])
	d.putRaw(h, zl(append([]byte(fmt.Sprintf("%s %d\x00", ty, len(data))), data...)))
	return h
}

func withPack(d *testDB, p *pk, es []ixe) {
	d.t.Helper()
	pa, err := openPk(d.t, p, es)
	if err != nil {
		d.t.Fatal(err)
	}
	d.s.packs = append(d.s.packs, pa)
}

func rawID(t *testing.T, h string) [20]byte {
	t.Helper()
	var id [20]byte
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 20 {
		t.Fatal(h, err)
	}
	copy(id[:], b)
	return id
}

func TestPackedObjectsAreRebuilt(t *testing.T) {
	d := newDB(t)
	base := []byte(strings.Repeat("hello pack ", 4))
	t1 := append(append([]byte{}, base[:20]...), "-one"...)
	t2 := append(append([]byte{}, t1[:10]...), "-two-two"...)
	t3 := append(append([]byte{}, base...), "!"...)
	filler := bytes.Repeat([]byte("0123456789abcdef"), 20)
	sizes := [][]byte{bytes.Repeat([]byte("s"), 15), bytes.Repeat([]byte("s"), 16), bytes.Repeat([]byte("q"), 1000), bytes.Repeat([]byte("r"), 20)}

	p := newPk()
	var es []ixe
	add := func(ty objType, data []byte, off int) {
		id := objectID(ty, data)
		es = append(es, ixe{id: id, off: uint64(off)})
	}
	b0 := p.full(typeBlob, base)
	add(typeBlob, base, b0)
	p.full(typeBlob, filler)
	d1 := p.ofs(b0, mkDelta(base, t1)) // a two-byte offset: the filler lies between
	add(typeBlob, t1, d1)
	d2 := p.ofs(d1, mkDelta(t1, t2)) // a chain of two
	add(typeBlob, t2, d2)
	d3 := p.ref(objectID(typeBlob, base), mkDelta(base, t3))
	add(typeBlob, t3, d3)
	for _, s := range sizes {
		add(typeBlob, s, p.full(typeBlob, s))
	}
	tree := treeRec("100644", "f", 1)
	add(typeTree, tree, p.full(typeTree, tree))
	commit := []byte("tree 0000\n\nmsg\n")
	add(typeCommit, commit, p.full(typeCommit, commit))
	tag := []byte("object 0000\n")
	add(typeTag, tag, p.full(typeTag, tag))
	withPack(d, p, es)

	want := map[string]struct {
		ty   objType
		data []byte
	}{}
	for _, c := range []struct {
		ty   objType
		data []byte
	}{{typeBlob, base}, {typeBlob, t1}, {typeBlob, t2}, {typeBlob, t3}, {typeBlob, sizes[0]}, {typeBlob, sizes[1]}, {typeBlob, sizes[2]}, {typeBlob, sizes[3]}, {typeTree, tree}, {typeCommit, commit}, {typeTag, tag}} {
		id := objectID(c.ty, c.data)
		want[hex.EncodeToString(id[:])] = struct {
			ty   objType
			data []byte
		}{c.ty, c.data}
	}
	for id, w := range want {
		ty, data, err := d.s.get(id)
		if err != nil || ty != w.ty || !bytes.Equal(data, w.data) {
			t.Errorf("get %s = %v, %d bytes, %v; want %v, %d bytes", id[:8], ty, len(data), err, w.ty, len(w.data))
		}
	}
}

func TestPackObjectsRefuse(t *testing.T) {
	defer func(v int) { MaxObject = v }(MaxObject)
	base := []byte("0123456789")

	build := func(f func(p *pk, b0 int)) (*testDB, string) {
		d := newDB(t)
		p := newPk()
		b0 := p.full(typeBlob, base)
		f(p, b0)
		last := p.buf.Len()
		_ = last
		return d, ""
	}
	_ = build

	// every case: one pack holding the base blob and a candidate; get(candidate id)
	run := func(name, want string, mk func(p *pk, b0 int) int) {
		t.Helper()
		d := newDB(t)
		p := newPk()
		b0 := p.full(typeBlob, base)
		off := mk(p, b0)
		id := idOfByte(0x42, 0x42)
		withPack(d, p, []ixe{{id: id, off: uint64(off)}})
		_, _, err := d.s.get(hex.EncodeToString(id[:]))
		wantErr(t, err, want, name)
	}
	delta := mkDelta(base, base)

	run("ofs-delta of 0", "names a base", func(p *pk, b0 int) int {
		return p.add(packHdr(6, len(delta)), []byte{0}, zl(delta))
	})
	run("ofs-delta before the pack", "names a base", func(p *pk, b0 int) int {
		return p.add(packHdr(6, len(delta)), ofsEnc(p.buf.Len()-11), zl(delta))
	})
	run("ofs-delta one past the first object", "names a base", func(p *pk, b0 int) int {
		return p.add(packHdr(6, len(delta)), ofsEnc(p.buf.Len()-12+1), zl(delta))
	})
	run("ofs-delta of 11 bytes", "too long", func(p *pk, b0 int) int {
		return p.add(packHdr(6, len(delta)), append(bytes.Repeat([]byte{0x80}, 10), 0), zl(delta))
	})
	run("ref-delta without its base", "base of ref-delta", func(p *pk, b0 int) int { return p.ref(idOfByte(9, 9), delta) })
	run("ref-delta cut short", "unexpected EOF", func(p *pk, b0 int) int { return p.add(packHdr(7, 3), []byte{1, 2, 3}) })
	run("ofs-delta cut before its offset", "EOF", func(p *pk, b0 int) int { return p.add(packHdr(6, 3)) })
	run("ofs-delta offset cut in the middle", "EOF", func(p *pk, b0 int) int { return p.add(packHdr(6, 3), []byte{0x80}) })
	run("size varint cut in the middle", "EOF", func(p *pk, b0 int) int { return p.add([]byte{0xb1 | 0x80}) })
	run("zlib stream with a bad header", "invalid header", func(p *pk, b0 int) int {
		return p.add(packHdr(3, 4), []byte{0, 0, 0, 0, 0, 0})
	})
	run("type 0", "has type 0", func(p *pk, b0 int) int { return p.add(packHdr(0, 1), zl([]byte("x"))) })
	run("type 5", "has type 5", func(p *pk, b0 int) int { return p.add(packHdr(5, 1), zl([]byte("x"))) })
	run("stream shorter than declared", "unexpected EOF", func(p *pk, b0 int) int { return p.add(packHdr(3, 5), zl([]byte("abc"))) })
	run("stream longer than declared", "longer than it declares", func(p *pk, b0 int) int { return p.add(packHdr(3, 2), zl([]byte("abc"))) })
	run("header cut short", "EOF", func(p *pk, b0 int) int { return p.add([]byte{0xb0}) })
	run("size varint of 10 bytes", "varint too long", func(p *pk, b0 int) int {
		return p.add([]byte{0xb1}, bytes.Repeat([]byte{0x80}, 8), []byte{0x01}, zl([]byte("x")))
	})
	run("delta of the wrong source size", "source is", func(p *pk, b0 int) int {
		bad := mkDelta([]byte("abc"), []byte("abc"))
		return p.ofs(b0, bad)
	})

	// a size varint of 9 bytes that says 1 is long but legal
	d := newDB(t)
	p := newPk()
	off := p.add([]byte{0xb1}, bytes.Repeat([]byte{0x80}, 7), []byte{0x00}, zl([]byte("x")))
	id := objectID(typeBlob, []byte("x"))
	withPack(d, p, []ixe{{id: id, off: uint64(off)}})
	if _, data, err := d.s.get(hex.EncodeToString(id[:])); err != nil || string(data) != "x" {
		t.Errorf("a 9-byte size varint: %q, %v", data, err)
	}

	// MaxObject: a pack object of exactly that size is read, one byte more is not
	MaxObject = 100
	for n, ok := range map[int]bool{100: true, 101: false} {
		d := newDB(t)
		p := newPk()
		data := bytes.Repeat([]byte("z"), n)
		off := p.full(typeBlob, data)
		id := objectID(typeBlob, data)
		withPack(d, p, []ixe{{id: id, off: uint64(off)}})
		_, _, err := d.s.get(hex.EncodeToString(id[:]))
		if ok && err != nil {
			t.Errorf("%d bytes under MaxObject 100: %v", n, err)
		}
		if !ok {
			wantErr(t, err, "larger than", "a pack object over MaxObject")
		}
	}
	MaxObject = 64 << 20
}

func TestDeltaChainBound(t *testing.T) {
	for _, c := range []struct {
		n  int
		ok bool
	}{{MaxDeltaChain, true}, {MaxDeltaChain + 1, false}} {
		d := newDB(t)
		p := newPk()
		data := []byte("chain data")
		prev := p.full(typeBlob, data)
		dl := mkDelta(data, data)
		for i := 0; i < c.n; i++ {
			prev = p.ofs(prev, dl)
		}
		id := objectID(typeBlob, data)
		withPack(d, p, []ixe{{id: id, off: uint64(prev)}})
		_, got, err := d.s.get(hex.EncodeToString(id[:]))
		if c.ok && (err != nil || !bytes.Equal(got, data)) {
			t.Errorf("a chain of %d deltas: %v", c.n, err)
		}
		if !c.ok {
			wantErr(t, err, "delta chain longer than", fmt.Sprintf("a chain of %d deltas", c.n))
		}
	}
}

func TestApplyDelta(t *testing.T) {
	base := []byte("0123456789")
	insert := func(s string) []byte { return append([]byte{byte(len(s))}, s...) }
	hdr := func(src, dst int) []byte { return append(dvarint(src), dvarint(dst)...) }
	cat := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	big := make([]byte, 1<<24+16)
	for i := range big {
		big[i] = byte(i * 7)
	}
	bigDelta := func(op byte, args ...byte) []byte {
		return cat(hdr(len(big), 4), []byte{op}, args)
	}
	wantBig := func(off, n int) []byte { return big[off : off+n] }

	ok := []struct {
		name string
		base []byte
		d    []byte
		want []byte
	}{
		{"insert", base, cat(hdr(10, 3), insert("abc")), []byte("abc")},
		{"insert of 127", base, cat(hdr(10, 127), insert(strings.Repeat("a", 127))), []byte(strings.Repeat("a", 127))},
		{"copy to the end", base, cat(hdr(10, 4), []byte{0x91, 6, 4}), []byte("6789")},
		{"copy then insert", base, cat(hdr(10, 5), []byte{0x91, 0, 2}, insert("xyz")), []byte("01xyz")},
		{"copy of 0 bytes means 65536", big[:70000], cat(hdr(70000, 65536), []byte{0x80}), big[:65536]},
		{"offset byte 1", big, bigDelta(0x91, 5, 4)[:0:0], nil},
	}
	for _, c := range ok[:5] {
		got, err := applyDelta(c.base, c.d)
		if err != nil || !bytes.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	// offset and size bytes, each in its own position
	for _, c := range []struct {
		name string
		op   byte
		args []byte
		off  int
		n    int
	}{
		{"offset byte 0", 0x91, []byte{0x05, 0x04}, 5, 4},
		{"offset byte 1", 0x92, []byte{0x01, 0x04}, 256, 4},
		{"offset byte 2", 0x94, []byte{0x01, 0x04}, 65536, 4},
		{"offset byte 3", 0x98, []byte{0x01, 0x04}, 1 << 24, 4},
		{"size byte 1", 0xb1, []byte{0x00, 0x01, 0x01}, 0, 257},
		{"size byte 2", 0xd1, []byte{0x00, 0x00, 0x02}, 0, 0x20000},
	} {
		dst := c.n
		d := cat(hdr(len(big), dst), []byte{c.op}, c.args)
		got, err := applyDelta(big, d)
		if err != nil || !bytes.Equal(got, wantBig(c.off, c.n)) {
			t.Errorf("%s: %d bytes, %v", c.name, len(got), err)
		}
	}

	bad := []struct {
		name string
		base []byte
		d    []byte
		want string
	}{
		{"no source size", base, nil, "truncated size"},
		{"no target size", base, dvarint(10), "truncated size"},
		{"unfinished size", base, []byte{0x80}, "truncated size"},
		{"size of 10 bytes", base, append(bytes.Repeat([]byte{0x80}, 9), 0), "truncated size"},
		{"source size", base, cat(hdr(9, 1), insert("a")), "source is 9 bytes"},
		{"target over MaxObject", base, hdr(10, MaxObject+1), "larger than"},
		{"copy without its offset", base, cat(hdr(10, 1), []byte{0x81}), "truncated copy"},
		{"copy without its offset byte 4", base, cat(hdr(10, 1), []byte{0x88}), "truncated copy"},
		{"copy without its size", base, cat(hdr(10, 1), []byte{0x90, 1}[:1]), "truncated copy"},
		{"copy without its size byte 3", base, cat(hdr(10, 1), []byte{0xc0}), "truncated copy"},
		{"copy beyond the base", base, cat(hdr(10, 5), []byte{0x91, 6, 5}), "out of bounds"},
		{"copy over the target", base, cat(hdr(10, 3), []byte{0x91, 0, 4}), "out of bounds"},
		{"insert beyond the delta", base, cat(hdr(10, 3), []byte{3, 'a', 'b'}), "insert out of bounds"},
		{"insert over the target", base, cat(hdr(10, 1), insert("ab")), "insert out of bounds"},
		{"instruction 0", base, cat(hdr(10, 1), []byte{0}), "reserved instruction"},
		{"short target", base, cat(hdr(10, 3), insert("a")), "rebuilt 1 bytes, declared 3"},
	}
	for _, c := range bad {
		_, err := applyDelta(c.base, c.d)
		wantErr(t, err, c.want, c.name)
	}
	// the exact-fit boundaries
	if got, err := applyDelta(base, cat(hdr(10, 10), []byte{0x91, 0, 10})); err != nil || string(got) != string(base) {
		t.Errorf("a copy ending at the end of the base: %q, %v", got, err)
	}
	if got, err := applyDelta(base, cat(hdr(10, 2), insert("ab"))); err != nil || string(got) != "ab" {
		t.Errorf("an insert filling the target: %q, %v", got, err)
	}
	if got, err := applyDelta(base, cat(hdr(10, MaxObject)[:0], hdr(10, 0))); err != nil || len(got) != 0 {
		t.Errorf("an empty target: %q, %v", got, err)
	}
	if v, rest, err := deltaVarint(append(bytes.Repeat([]byte{0x80}, 8), 0x01, 'x')); err != nil || v != 1<<56 || string(rest) != "x" {
		t.Errorf("a 9-byte size: %d, %q, %v", v, rest, err)
	}
}

func TestParseLooseRefuses(t *testing.T) {
	defer func(v int) { MaxObject = v }(MaxObject)
	good := []struct{ raw, want string }{
		{"blob 3\x00abc", "abc"},
		{"blob 000000000001\x00x", "x"}, // 12 digits
		{"commit 0\x00", ""},
		{"tree 1\x00x", "x"},
		{"tag 1\x00x", "x"},
	}
	for _, c := range good {
		if _, data, err := parseLoose([]byte(c.raw)); err != nil || string(data) != c.want {
			t.Errorf("%q: %q, %v", c.raw, data, err)
		}
	}
	for _, c := range []struct{ raw, want string }{
		{"blob 3", "without a header"},
		{"blob 3" + strings.Repeat("x", 40), "without a header"},
		{"blob\x00abc", "loose object header"},
		{"blobx 3\x00abc", "loose object header"},
		{"blob \x00", "loose object header"},
		{"blob 0000000000001\x00x", "loose object header"}, // 13 digits
		{"blob 1/\x00xx", "loose object header"},
		{"blob 1:\x00xx", "loose object header"},
		{"blob -1\x00", "loose object header"},
		{"blob 4\x00abc", "declares 4 bytes and holds 3"},
		{"blob 2\x00abc", "declares 2 bytes and holds 3"},
	} {
		_, _, err := parseLoose([]byte(c.raw))
		wantErr(t, err, c.want, c.raw)
	}
	MaxObject = 3
	if _, _, err := parseLoose([]byte("blob 3\x00abc")); err != nil {
		t.Errorf("an object of exactly MaxObject: %v", err)
	}
	_, _, err := parseLoose([]byte("blob 4\x00abcd"))
	wantErr(t, err, "larger than 3", "an object one byte over MaxObject")
	if t1, _, _ := parseLoose([]byte("tag 0\x00")); t1 != typeTag {
		t.Errorf("tag parsed as %v", t1)
	}
}

func TestStoreGetRefuses(t *testing.T) {
	d := newDB(t)
	missing := strings.Repeat("ab", 20)
	for _, c := range []struct{ id, want string }{
		{strings.Repeat("ab", 32), "SHA-256"},
		{"zz" + strings.Repeat("ab", 19), "malformed object id"},
		{strings.Repeat("a", 38), "malformed object id"},
		{strings.Repeat("a", 41), "malformed object id"},
		{strings.Repeat("ab", 21), "malformed object id"},
		{missing, "object missing"},
	} {
		_, _, err := d.s.get(c.id)
		wantErr(t, err, c.want, c.id)
	}
	// a corrupt loose object is its own error: it is not "missing", and no pack is asked
	d.putRaw(missing, []byte("not zlib"))
	_, _, err := d.s.get(missing)
	wantErr(t, err, "object "+missing, "a corrupt loose object")
	if err != nil && strings.Contains(err.Error(), "missing") {
		t.Errorf("a corrupt loose object reads as missing: %v", err)
	}
	// a valid object in a different spelling of the id is found
	id := d.put(typeBlob, []byte("hi"))
	if ty, data, err := d.s.get(id); err != nil || ty != typeBlob || string(data) != "hi" {
		t.Errorf("get: %v, %q, %v", ty, data, err)
	}
	// a loose object that hashes to another id is forged
	other := strings.Repeat("cd", 20)
	d.putRaw(other, zl([]byte("blob 2\x00hi")))
	_, _, err = d.s.get(other)
	wantErr(t, err, "does not hash to its id", "a forged loose object")
	// a pack that cannot be read is an error naming the object
	pa := &pack{idx: bytes.NewReader(nil), pk: bytes.NewReader(nil), fan: [256]uint32{}}
	for i := range pa.fan {
		pa.fan[i] = 1
	}
	d2 := newDB(t)
	d2.s.packs = []*pack{pa}
	_, _, err = d2.s.get(missing)
	wantErr(t, err, "object "+missing, "an unreadable pack index")
	// a pack holding the id but a different object under it is forged
	p := newPk()
	off := p.full(typeBlob, []byte("other"))
	d3 := newDB(t)
	withPack(d3, p, []ixe{{id: rawID(t, missing), off: uint64(off)}})
	_, _, err = d3.s.get(missing)
	wantErr(t, err, "does not hash to its id", "a forged packed object")
	// a pack index naming an object the pack cannot deliver
	p2 := newPk()
	p2.add([]byte{0xb0})
	d4 := newDB(t)
	withPack(d4, p2, []ixe{{id: rawID(t, missing), off: 12}})
	_, _, err = d4.s.get(missing)
	wantErr(t, err, "object "+missing, "an unreadable packed object")
	// a missing id falls through every pack to the end
	d5 := newDB(t)
	withPack(d5, p, []ixe{{id: rawID(t, strings.Repeat("11", 20)), off: uint64(off)}})
	withPack(d5, p, []ixe{{id: rawID(t, strings.Repeat("22", 20)), off: uint64(off)}})
	_, _, err = d5.s.get(strings.Repeat("33", 20))
	wantErr(t, err, "object missing", "an id in no pack")
	_, _, err = d5.s.get(strings.Repeat("22", 20))
	wantErr(t, err, "does not hash to its id", "the second pack is searched")
}

func TestOpenStore(t *testing.T) {
	mk := func() (string, string) {
		c := t.TempDir()
		o := filepath.Join(c, "objects")
		if err := os.MkdirAll(filepath.Join(o, "pack"), 0o755); err != nil {
			t.Fatal(err)
		}
		return c, o
	}
	put := func(p string, b []byte) {
		t.Helper()
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a repository with a pack, and other files in the pack directory
	c, o := mk()
	pp := newPk()
	pp.full(typeBlob, []byte("x"))
	put(filepath.Join(o, "pack", "pack-a.idx"), buildIdx(nil))
	put(filepath.Join(o, "pack", "pack-a.pack"), pp.bytes())
	put(filepath.Join(o, "pack", "pack-b.pack"), []byte("orphan"))
	put(filepath.Join(o, "pack", "pack-b.keep"), nil)
	s, err := openStore(c)
	if err != nil || len(s.packs) != 1 {
		t.Fatalf("openStore: %v, %v", s, err)
	}
	s.Close()

	// no pack directory at all is fine
	c, o = mk()
	if err := os.Remove(filepath.Join(o, "pack")); err != nil {
		t.Fatal(err)
	}
	if s, err := openStore(c); err != nil {
		t.Errorf("no pack directory: %v", err)
	} else {
		s.Close()
	}

	// a pack directory that is a file
	c, o = mk()
	if err := os.Remove(filepath.Join(o, "pack")); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(o, "pack"), nil)
	_, err = openStore(c)
	wantErr(t, err, "pack directory", "pack is a file")

	// objects/info is a file: the alternates probe fails with something other than "absent"
	c, o = mk()
	put(filepath.Join(o, "info"), nil)
	_, err = openStore(c)
	wantErr(t, err, "object database", "info is a file")

	// an index that is not a regular file
	c, o = mk()
	if err := os.Mkdir(filepath.Join(o, "pack", "pack-d.idx"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = openStore(c)
	wantErr(t, err, "not a regular file", "idx is a directory")

	// an index without its pack
	c, o = mk()
	put(filepath.Join(o, "pack", "pack-e.idx"), buildIdx(nil))
	_, err = openStore(c)
	wantErr(t, err, "pack: open", "idx without pack")

	// alternates, in either spelling, are refused before anything is read
	for _, alt := range []string{"alternates", "http-alternates"} {
		c, o = mk()
		if err := os.MkdirAll(filepath.Join(o, "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		put(filepath.Join(o, "info", alt), []byte("/elsewhere/objects\n"))
		_, err = openStore(c)
		wantErr(t, err, "alternate object databases are refused", alt)
	}

	// an index that is a symlink to a regular file is not a regular directory entry
	c, o = mk()
	put(filepath.Join(o, "real.idx"), buildIdx(nil))
	put(filepath.Join(o, "pack", "pack-h.pack"), pp.bytes())
	if err := os.Symlink(filepath.Join(o, "real.idx"), filepath.Join(o, "pack", "pack-h.idx")); err != nil {
		t.Fatal(err)
	}
	_, err = openStore(c)
	wantErr(t, err, "is not a regular file", "idx is a symlink")

	// a pack that is a directory
	c, o = mk()
	put(filepath.Join(o, "pack", "pack-f.idx"), buildIdx(nil))
	if err := os.Mkdir(filepath.Join(o, "pack", "pack-f.pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = openStore(c)
	wantErr(t, err, "not a regular file", "pack is a directory")

	// an index that is not an index
	c, o = mk()
	put(filepath.Join(o, "pack", "pack-g.idx"), []byte("junk"))
	put(filepath.Join(o, "pack", "pack-g.pack"), pp.bytes())
	_, err = openStore(c)
	wantErr(t, err, "too short", "junk idx")
}

func TestReadLooseBound(t *testing.T) {
	defer func(v int) { MaxObject = v }(MaxObject)
	d := newDB(t)
	id := d.put(typeBlob, bytes.Repeat([]byte("a"), 200))
	MaxObject = 100
	_, _, err := d.s.get(id)
	if err == nil {
		t.Fatal("a loose object over MaxObject: no error")
	}
	MaxObject = 200
	if _, data, err := d.s.get(id); err != nil || len(data) != 200 {
		t.Errorf("a loose object of exactly MaxObject: %d bytes, %v", len(data), err)
	}
}
