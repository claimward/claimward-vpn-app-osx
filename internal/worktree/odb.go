// SPDX-License-Identifier: BSD-3-Clause

package worktree

// A minimal, read-only reader of git's object database: loose objects and
// version-2 pack indexes. It trusts nothing it reads. Every object is hashed and
// must equal the id it was asked for (so a forged or corrupt object is an
// error, never an answer); replace refs, the commit-graph, grafts, shallow
// files, alternates and promisor remotes are never consulted, so a missing
// object is an error and nothing is ever fetched. Sources:
//
//   - https://git-scm.com/book/en/v2/Git-Internals-Git-Objects (loose objects:
//     zlib of "<type> <size>\0<data>", id = SHA-1 of the uncompressed bytes);
//   - https://git-scm.com/docs/gitformat-pack (pack .idx v2: fan-out, sorted ids,
//     CRCs, 4-byte offsets with a 8-byte overflow table; pack objects: type and
//     size varint, OFS_DELTA / REF_DELTA, copy/insert delta instructions).

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/sha1" //nolint:gosec // git's own object id, not a security use
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MaxObject bounds one commit, tree or delta read from the object database, and
// the size a delta may rebuild; a larger one is an error.
var MaxObject = 64 << 20

// MaxDeltaChain bounds the number of deltas applied to one base.
const MaxDeltaChain = 4096

type objType int

const (
	typeCommit objType = 1
	typeTree   objType = 2
	typeBlob   objType = 3
	typeTag    objType = 4
)

func (t objType) String() string {
	switch t {
	case typeCommit:
		return "commit"
	case typeTree:
		return "tree"
	case typeBlob:
		return "blob"
	case typeTag:
		return "tag"
	}
	return fmt.Sprintf("type%d", int(t))
}

func parseType(s string) (objType, bool) {
	switch s {
	case "commit":
		return typeCommit, true
	case "tree":
		return typeTree, true
	case "blob":
		return typeBlob, true
	case "tag":
		return typeTag, true
	}
	return 0, false
}

// objectID is the SHA-1 git gives an object of type t holding data.
func objectID(t objType, data []byte) [20]byte {
	h := sha1.New() //nolint:gosec // see above
	fmt.Fprintf(h, "%s %d\x00", t, len(data))
	h.Write(data)
	var id [20]byte
	h.Sum(id[:0])
	return id
}

// blobID is the object id git gives a blob holding data (SHA-1, 40 hex digits).
func blobID(data []byte) string {
	id := objectID(typeBlob, data)
	return hex.EncodeToString(id[:])
}

// errMissing is returned for an object that is not in the database.
var errMissing = errors.New("object missing (promisor remotes and alternates are never consulted)")

type store struct {
	objDir string
	packs  []*pack
	files  []*os.File
}

func (s *store) Close() {
	for _, f := range s.files {
		f.Close()
	}
}

// openStore opens commonDir/objects. An alternates file is refused: the objects
// it names live outside the repository and are not ours to vouch for.
func openStore(commonDir string) (*store, error) {
	objDir := filepath.Join(commonDir, "objects")
	for _, alt := range []string{"alternates", "http-alternates"} {
		_, err := os.Lstat(filepath.Join(objDir, "info", alt))
		if err == nil {
			return nil, fmt.Errorf("%s/info/%s exists: alternate object databases are refused", objDir, alt)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("object database %s: %w", objDir, err)
		}
	}
	s := &store{objDir: objDir}
	ents, err := os.ReadDir(filepath.Join(objDir, "pack"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("pack directory: %w", err)
	}
	for _, de := range ents {
		name := de.Name()
		if !strings.HasSuffix(name, ".idx") {
			continue
		}
		if !de.Type().IsRegular() {
			s.Close()
			return nil, fmt.Errorf("pack index %q is not a regular file", name)
		}
		base := filepath.Join(objDir, "pack", strings.TrimSuffix(name, ".idx"))
		p, err := s.openPackFiles(base+".idx", base+".pack")
		if err != nil {
			s.Close()
			return nil, err
		}
		s.packs = append(s.packs, p)
	}
	return s, nil
}

func (s *store) openPackFiles(idxPath, packPath string) (*pack, error) {
	var rs [2]io.ReaderAt
	var sz [2]int64
	for i, p := range []string{idxPath, packPath} {
		f, err := os.Open(p)
		if err != nil {
			return nil, fmt.Errorf("pack: %w", err)
		}
		s.files = append(s.files, f)
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("pack %s: not a regular file", p)
		}
		rs[i], sz[i] = f, st.Size()
	}
	return newPack(rs[0], sz[0], rs[1], sz[1])
}

// get returns the type and content of the object id, hashed and compared with
// id. A loose object is looked for first, then every pack.
func (s *store) get(hexID string) (objType, []byte, error) {
	var id [20]byte
	if len(hexID) == 64 {
		return 0, nil, errors.New("SHA-256 repositories (object ids of 64 digits) are not supported")
	}
	if b, err := hex.DecodeString(hexID); err != nil || len(b) != 20 {
		return 0, nil, fmt.Errorf("malformed object id %q", hexID)
	} else {
		copy(id[:], b)
	}
	t, data, err := s.readLoose(hexID)
	if err == nil {
		return t, data, verify(id, t, data)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return 0, nil, fmt.Errorf("object %s: %w", hexID, err)
	}
	for _, p := range s.packs {
		off, found, err := p.find(id)
		if err != nil {
			return 0, nil, fmt.Errorf("object %s: %w", hexID, err)
		}
		if !found {
			continue
		}
		t, data, err := p.readAt(s, off)
		if err != nil {
			return 0, nil, fmt.Errorf("object %s: %w", hexID, err)
		}
		return t, data, verify(id, t, data)
	}
	return 0, nil, fmt.Errorf("object %s: %w", hexID, errMissing)
}

func verify(id [20]byte, t objType, data []byte) error {
	if objectID(t, data) != id {
		return fmt.Errorf("object %s does not hash to its id (forged or corrupt object database)", hex.EncodeToString(id[:]))
	}
	return nil
}

func (s *store) readLoose(hexID string) (objType, []byte, error) {
	f, err := os.Open(filepath.Join(s.objDir, hexID[:2], hexID[2:]))
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	zr, err := zlib.NewReader(bufio.NewReader(f))
	if err != nil {
		return 0, nil, err
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, int64(MaxObject)+64))
	if err != nil {
		return 0, nil, err
	}
	return parseLoose(raw)
}

// parseLoose splits "<type> <size>\0<data>" and checks the size and the bound.
func parseLoose(raw []byte) (objType, []byte, error) {
	nul := bytes.IndexByte(raw, 0)
	if nul < 0 || nul > 32 {
		return 0, nil, errors.New("loose object without a header")
	}
	ts, ss, ok := strings.Cut(string(raw[:nul]), " ")
	t, tok := parseType(ts)
	if !ok || !tok || ss == "" || len(ss) > 12 {
		return 0, nil, fmt.Errorf("loose object header %q", raw[:nul])
	}
	var size int
	for _, c := range ss {
		if c < '0' || c > '9' {
			return 0, nil, fmt.Errorf("loose object header %q", raw[:nul])
		}
		size = size*10 + int(c-'0')
	}
	data := raw[nul+1:]
	if size != len(data) {
		return 0, nil, fmt.Errorf("loose object declares %d bytes and holds %d", size, len(data))
	}
	if len(data) > MaxObject {
		return 0, nil, fmt.Errorf("object of %d bytes: larger than %d", len(data), MaxObject)
	}
	return t, data, nil
}

// pack is one pack and its version-2 index.
type pack struct {
	idx, pk      io.ReaderAt
	idxSz, pkSz  int64
	n            uint32
	fan          [256]uint32
	shaAt, offAt int64
	off64At      int64
	maxOff       int64
	sha          [20]byte
	buf          [28]byte
}

const idxHeader = 8 + 256*4

func newPack(idx io.ReaderAt, idxSz int64, pk io.ReaderAt, pkSz int64) (*pack, error) {
	p := &pack{idx: idx, pk: pk, idxSz: idxSz, pkSz: pkSz}
	var hdr [idxHeader]byte
	if idxSz < idxHeader+40 {
		return nil, errors.New("pack index too short")
	}
	if _, err := idx.ReadAt(hdr[:], 0); err != nil {
		return nil, fmt.Errorf("pack index: %w", err)
	}
	if string(hdr[:4]) != "\xfftOc" || binary.BigEndian.Uint32(hdr[4:8]) != 2 {
		return nil, errors.New("pack index: only version 2 is read")
	}
	prev := uint32(0)
	for i := range p.fan {
		p.fan[i] = binary.BigEndian.Uint32(hdr[8+4*i:])
		if p.fan[i] < prev {
			return nil, errors.New("pack index: fan-out table decreases")
		}
		prev = p.fan[i]
	}
	p.n = p.fan[255]
	n := int64(p.n)
	p.shaAt = idxHeader
	p.offAt = p.shaAt + n*20 + n*4
	p.off64At = p.offAt + n*4
	if p.off64At+40 > idxSz {
		return nil, errors.New("pack index: smaller than its object count says")
	}
	if pkSz < 12+20 {
		return nil, errors.New("pack too short")
	}
	var ph [12]byte
	if _, err := pk.ReadAt(ph[:], 0); err != nil {
		return nil, fmt.Errorf("pack: %w", err)
	}
	if string(ph[:4]) != "PACK" || (binary.BigEndian.Uint32(ph[4:8]) != 2 && binary.BigEndian.Uint32(ph[4:8]) != 3) {
		return nil, errors.New("pack: bad header")
	}
	p.maxOff = pkSz - 20
	return p, nil
}

// find binary-searches the sorted ids of the index.
func (p *pack) find(id [20]byte) (int64, bool, error) {
	lo, hi := uint32(0), p.fan[id[0]]
	if id[0] > 0 {
		lo = p.fan[id[0]-1]
	}
	for lo < hi {
		mid := lo + (hi-lo)/2
		if _, err := p.idx.ReadAt(p.sha[:], p.shaAt+int64(mid)*20); err != nil {
			return 0, false, fmt.Errorf("pack index: %w", err)
		}
		switch c := bytes.Compare(p.sha[:], id[:]); {
		case c < 0:
			lo = mid + 1
		case c > 0:
			hi = mid
		default:
			return p.offset(mid)
		}
	}
	return 0, false, nil
}

func (p *pack) offset(i uint32) (int64, bool, error) {
	b := p.buf[:4]
	if _, err := p.idx.ReadAt(b, p.offAt+int64(i)*4); err != nil {
		return 0, false, fmt.Errorf("pack index: %w", err)
	}
	v := binary.BigEndian.Uint32(b)
	off := int64(v)
	if v&0x80000000 != 0 {
		j := int64(v & 0x7fffffff)
		at := p.off64At + j*8
		if at+8+40 > p.idxSz {
			return 0, false, errors.New("pack index: 64-bit offset out of the table")
		}
		b8 := p.buf[:8]
		if _, err := p.idx.ReadAt(b8, at); err != nil {
			return 0, false, fmt.Errorf("pack index: %w", err)
		}
		u := binary.BigEndian.Uint64(b8)
		if u > 1<<62 {
			return 0, false, errors.New("pack index: offset too large")
		}
		off = int64(u)
	}
	if off < 12 || off >= p.maxOff {
		return 0, false, fmt.Errorf("pack index: offset %d outside the pack", off)
	}
	return off, true, nil
}

// header reads the type/size varint at off, and for a delta its base reference.
func (p *pack) header(off int64) (t int, size int64, ofsBase int64, refBase [20]byte, br *bufio.Reader, err error) {
	br = bufio.NewReaderSize(io.NewSectionReader(p.pk, off, p.maxOff-off), 4096)
	// A read that fails returns 0 and records the first error: a zero byte ends
	// every varint below, so the first error is what the caller gets, once.
	next := func() byte {
		c, e := br.ReadByte()
		if e != nil && err == nil {
			err = e
		}
		return c
	}
	c := next()
	t = int(c >> 4 & 7)
	size = int64(c & 15)
	shift := uint(4)
	for c&0x80 != 0 {
		c = next()
		if shift > 56 {
			err = errors.New("pack object size varint too long")
			return
		}
		size |= int64(c&0x7f) << shift
		shift += 7
	}
	if size < 0 || size > int64(MaxObject) {
		err = fmt.Errorf("pack object of %d bytes: larger than %d", size, MaxObject)
		return
	}
	switch t {
	case 6:
		c = next()
		ofsBase = int64(c & 0x7f)
		for n := 0; c&0x80 != 0; n++ {
			if n > 8 {
				err = errors.New("pack ofs-delta offset too long")
				return
			}
			c = next()
			ofsBase = (ofsBase+1)<<7 | int64(c&0x7f)
		}
	case 7:
		if _, e := io.ReadFull(br, refBase[:]); e != nil && err == nil {
			err = e
		}
	}
	return
}

// inflate reads exactly size bytes of zlib data and refuses a longer stream.
func inflate(br *bufio.Reader, size int64) ([]byte, error) {
	zr, err := zlib.NewReader(br)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out := make([]byte, size)
	if _, err := io.ReadFull(zr, out); err != nil {
		return nil, err
	}
	var one [1]byte
	if n, err := zr.Read(one[:]); n != 0 || err != io.EOF {
		return nil, errors.New("pack object longer than it declares")
	}
	return out, nil
}

// readAt rebuilds the object at off, resolving its delta chain iteratively.
// The caller verifies the result against the id it asked for, which covers
// every base of the chain.
func (p *pack) readAt(s *store, off int64) (objType, []byte, error) {
	var deltas [][]byte
	var base []byte
	var bt objType
	for cur := off; ; {
		if len(deltas) > MaxDeltaChain {
			return 0, nil, fmt.Errorf("delta chain longer than %d", MaxDeltaChain)
		}
		t, size, ofs, ref, br, err := p.header(cur)
		if err != nil {
			return 0, nil, fmt.Errorf("pack object at %d: %w", cur, err)
		}
		data, err := inflate(br, size)
		if err != nil {
			return 0, nil, fmt.Errorf("pack object at %d: %w", cur, err)
		}
		switch t {
		case 1, 2, 3, 4:
			bt, base = objType(t), data
		case 6:
			if ofs <= 0 || ofs > cur-12 {
				return 0, nil, fmt.Errorf("pack ofs-delta at %d names a base at -%d", cur, ofs)
			}
			deltas = append(deltas, data)
			cur -= ofs
			continue
		case 7:
			deltas = append(deltas, data)
			var err error
			if bt, base, err = s.get(hex.EncodeToString(ref[:])); err != nil {
				return 0, nil, fmt.Errorf("base of ref-delta at %d: %w", cur, err)
			}
		default:
			return 0, nil, fmt.Errorf("pack object at %d has type %d", cur, t)
		}
		break
	}
	for i := len(deltas) - 1; i >= 0; i-- {
		var err error
		if base, err = applyDelta(base, deltas[i]); err != nil {
			return 0, nil, err
		}
	}
	return bt, base, nil
}

func deltaVarint(d []byte) (int64, []byte, error) {
	var v int64
	for shift, i := uint(0), 0; i < len(d); i++ {
		if shift > 56 {
			break
		}
		v |= int64(d[i]&0x7f) << shift
		shift += 7
		if d[i]&0x80 == 0 {
			return v, d[i+1:], nil
		}
	}
	return 0, nil, errors.New("delta: truncated size")
}

// applyDelta rebuilds the target of a git delta (gitformat-pack, "Deltified
// representation"): source size, target size, then copy and insert instructions.
func applyDelta(base, d []byte) ([]byte, error) {
	// a truncated first size leaves nothing for the second: one check covers both
	src, d, err1 := deltaVarint(d)
	dst, d, err2 := deltaVarint(d)
	if err1 != nil || err2 != nil {
		return nil, errors.New("delta: truncated size")
	}
	if src != int64(len(base)) {
		return nil, fmt.Errorf("delta: source is %d bytes, the base holds %d", src, len(base))
	}
	if dst < 0 || dst > int64(MaxObject) {
		return nil, fmt.Errorf("delta: target of %d bytes: larger than %d", dst, MaxObject)
	}
	out := make([]byte, 0, dst)
	for len(d) > 0 {
		op := d[0]
		d = d[1:]
		switch {
		case op&0x80 != 0:
			var off, n int64
			for i := 0; i < 4; i++ {
				if op&(1<<i) != 0 {
					if len(d) == 0 {
						return nil, errors.New("delta: truncated copy")
					}
					off |= int64(d[0]) << (8 * i)
					d = d[1:]
				}
			}
			for i := 0; i < 3; i++ {
				if op&(0x10<<i) != 0 {
					if len(d) == 0 {
						return nil, errors.New("delta: truncated copy")
					}
					n |= int64(d[0]) << (8 * i)
					d = d[1:]
				}
			}
			if n == 0 {
				n = 0x10000
			}
			if off+n > int64(len(base)) || int64(len(out))+n > dst {
				return nil, errors.New("delta: copy out of bounds")
			}
			out = append(out, base[off:off+n]...)
		case op != 0:
			n := int(op)
			if n > len(d) || int64(len(out))+int64(n) > dst {
				return nil, errors.New("delta: insert out of bounds")
			}
			out = append(out, d[:n]...)
			d = d[n:]
		default:
			return nil, errors.New("delta: reserved instruction 0")
		}
	}
	if int64(len(out)) != dst {
		return nil, fmt.Errorf("delta: rebuilt %d bytes, declared %d", len(out), dst)
	}
	return out, nil
}
