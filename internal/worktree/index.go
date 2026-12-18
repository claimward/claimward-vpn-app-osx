// SPDX-License-Identifier: BSD-3-Clause

package worktree

// Parsers of the two structures Check compares: the index (.git/index) and tree
// objects. Both are ours, bounded, and fuzzed. Sources:
// https://git-scm.com/docs/index-format and
// https://git-scm.com/book/en/v2/Git-Internals-Git-Objects (tree format).

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the index's own trailer checksum, not a security use
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// MaxIndexBytes bounds the index file read.
var MaxIndexBytes int64 = 1 << 30

// MaxTreeDepth bounds how deep trees are followed.
const MaxTreeDepth = 256

// MaxPathBytes bounds the length of one path.
const MaxPathBytes = 4096

// Index flag bits (index-format.txt).
const (
	flagAssumeValid = 0x8000
	flagExtended    = 0x4000
	flagStageMask   = 0x3000
	flagNameMask    = 0x0fff
	extSkipWorktree = 0x4000
	extIntentToAdd  = 0x2000
)

// IndexEntry is one index record: Stage is "0", "1".."3" (unmerged) or "i" for
// an intent-to-add entry, which is never a committed one.
type IndexEntry struct {
	Entry
	Hidden bool // assume-valid or skip-worktree: a status ignores the file's content
}

func (e *Entry) setMode(m uint32) { e.Mode = fmt.Sprintf("%o", m) }

// ReadIndex reads and parses the index file at path.
func ReadIndex(path string) ([]IndexEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := readBounded(f, "index "+path, MaxIndexBytes)
	if err != nil {
		return nil, err
	}
	return ParseIndex(b)
}

// statReader is what readBounded needs of an open file: a test hands it one
// whose Stat or Read fails, which no real regular file does on demand.
type statReader interface {
	io.Reader
	Stat() (os.FileInfo, error)
}

// readBounded reads the whole of a regular file of at most max bytes. A file
// that grows while it is read is refused as well: what was checked is not what
// would be parsed.
func readBounded(f statReader, name string, max int64) ([]byte, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if !st.Mode().IsRegular() || st.Size() > max {
		return nil, fmt.Errorf("%s: not a regular file of at most %d bytes", name, max)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s: grew past %d bytes while it was read", name, max)
	}
	return b, nil
}

// ParseIndex parses index versions 2, 3 and 4, verifies the trailing SHA-1 and
// requires the entries to be strictly ordered by (path, stage). The cache-tree
// and every other extension are skipped, never consulted; a split index
// ("link") is refused because its entries live in another file.
func ParseIndex(b []byte) ([]IndexEntry, error) {
	if len(b) < 12+20 {
		return nil, errors.New("index: too short")
	}
	if string(b[:4]) != "DIRC" {
		return nil, errors.New("index: bad signature")
	}
	ver := binary.BigEndian.Uint32(b[4:8])
	if ver < 2 || ver > 4 {
		return nil, fmt.Errorf("index: version %d is not read", ver)
	}
	sum := sha1.Sum(b[:len(b)-20]) //nolint:gosec // see above
	if !bytes.Equal(sum[:], b[len(b)-20:]) {
		return nil, errors.New("index: trailing checksum does not match")
	}
	body := b[12 : len(b)-20]
	count := binary.BigEndian.Uint32(b[8:12])
	if int64(count) > int64(MaxTracked) || int64(count)*62 > int64(len(body)) {
		return nil, fmt.Errorf("index: %d entries (more than the file holds or %d)", count, MaxTracked)
	}
	es := make([]IndexEntry, 0, count)
	var prev []byte
	var lastPath string
	var lastStage uint32
	for i := uint32(0); i < count; i++ {
		if len(body) < 62 {
			return nil, errors.New("index: truncated entry")
		}
		var e IndexEntry
		e.setMode(binary.BigEndian.Uint32(body[24:28]))
		e.OID = hex.EncodeToString(body[40:60])
		flags := uint32(binary.BigEndian.Uint16(body[60:62]))
		fixed := 62
		stage := flags & flagStageMask >> 12
		e.Stage = string(rune('0' + stage))
		e.Hidden = flags&flagAssumeValid != 0
		if flags&flagExtended != 0 {
			if ver < 3 {
				return nil, errors.New("index: extended flags in a version 2 index")
			}
			if len(body) < 64 {
				return nil, errors.New("index: truncated entry")
			}
			ext := uint32(binary.BigEndian.Uint16(body[62:64]))
			fixed = 64
			if ext&extSkipWorktree != 0 {
				e.Hidden = true
			}
			if ext&extIntentToAdd != 0 {
				e.Stage = "i"
			}
		}
		rest := body[fixed:]
		var path []byte
		if ver == 4 {
			strip, n, err := indexVarint(rest)
			if err != nil || strip > uint64(len(prev)) {
				return nil, errors.New("index: bad path prefix length")
			}
			rest = rest[n:]
			nul := bytes.IndexByte(rest, 0)
			if nul < 0 {
				return nil, errors.New("index: unterminated path")
			}
			path = append(append([]byte{}, prev[:uint64(len(prev))-strip]...), rest[:nul]...)
			body = rest[nul+1:]
			prev = path
		} else {
			n := int(flags & flagNameMask)
			var padded int
			if n < flagNameMask {
				if len(rest) < n+1 || rest[n] != 0 {
					return nil, errors.New("index: unterminated path")
				}
			} else {
				nul := bytes.IndexByte(rest, 0)
				if nul < 0 {
					return nil, errors.New("index: unterminated path")
				}
				n = nul
			}
			path = rest[:n]
			padded = (fixed + n + 8) &^ 7 // entry length: 1-8 NULs close it
			if padded > len(body) {
				return nil, errors.New("index: truncated entry")
			}
			for _, c := range body[fixed+n : padded] {
				if c != 0 {
					return nil, errors.New("index: entry padding is not NUL")
				}
			}
			body = body[padded:]
		}
		if len(path) == 0 || len(path) > MaxPathBytes || bytes.IndexByte(path, 0) >= 0 {
			return nil, errors.New("index: bad path")
		}
		e.Path = string(path)
		if i > 0 && (e.Path < lastPath || (e.Path == lastPath && stage <= lastStage)) {
			return nil, fmt.Errorf("index: entries out of order or repeated at %q", e.Path)
		}
		lastPath, lastStage = e.Path, stage
		es = append(es, e)
	}
	// Extensions: 4-byte signature, 4-byte size, data. Optional ones (an
	// upper-case first letter) are skipped; a required one we do not know is an error.
	for len(body) > 0 {
		if len(body) < 8 {
			return nil, errors.New("index: truncated extension")
		}
		sig, size := string(body[:4]), uint64(binary.BigEndian.Uint32(body[4:8]))
		if size > uint64(len(body)-8) {
			return nil, fmt.Errorf("index: extension %q overruns the file", sig)
		}
		switch {
		case sig == "link":
			return nil, errors.New("index: a split index (link extension) is refused")
		case sig[0] < 'A' || sig[0] > 'Z':
			if sig != "sdir" {
				return nil, fmt.Errorf("index: unknown required extension %q", sig)
			}
		}
		body = body[8+size:]
	}
	return es, nil
}

func indexVarint(b []byte) (uint64, int, error) {
	// the offset encoding of git's decode_varint (v4 path prefix lengths)
	if len(b) == 0 {
		return 0, 0, errors.New("short")
	}
	c := b[0]
	v := uint64(c & 0x7f)
	n := 1
	for c&0x80 != 0 {
		if n >= len(b) || n > 8 {
			return 0, 0, errors.New("short")
		}
		c = b[n]
		n++
		v = (v+1)<<7 | uint64(c&0x7f)
	}
	return v, n, nil
}

// treeEntry is one record of a tree object.
type treeEntry struct {
	mode string
	name string
	id   string
}

// parseTree parses a tree object: `<mode> SP <name> NUL <20 bytes>` repeated.
// Only the modes git writes are accepted; a name must be a plain component
// (no "/", ".", "..", or any spelling of ".git").
func parseTree(b []byte) ([]treeEntry, error) {
	var es []treeEntry
	for len(b) > 0 {
		sp := bytes.IndexByte(b, ' ')
		if sp < 0 || sp > 6 {
			return nil, errors.New("tree: bad mode")
		}
		mode := string(b[:sp])
		switch mode {
		case "100644", "100755", "120000", "160000", "40000":
		default:
			return nil, fmt.Errorf("tree: unsupported mode %q", mode)
		}
		b = b[sp+1:]
		nul := bytes.IndexByte(b, 0)
		if nul < 0 || len(b) < nul+1+20 {
			return nil, errors.New("tree: truncated entry")
		}
		name := string(b[:nul])
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') || isDotGit(name) {
			return nil, fmt.Errorf("tree: entry name %q", name)
		}
		es = append(es, treeEntry{mode: mode, name: name, id: hex.EncodeToString(b[nul+1 : nul+21])})
		b = b[nul+21:]
		if len(es) > MaxTracked {
			return nil, fmt.Errorf("tree: more than %d entries", MaxTracked)
		}
	}
	return es, nil
}

// flatten lists every blob, symlink and gitlink under the tree id, recursively,
// as `git ls-tree -r` does. Every tree object is hashed against its id.
func flatten(s *store, rootID string) ([]Entry, error) {
	var out []Entry
	total := 0
	seen := map[string]bool{}
	var walk func(id, prefix string, depth int) error
	walk = func(id, prefix string, depth int) error {
		if depth > MaxTreeDepth {
			return fmt.Errorf("tree deeper than %d levels", MaxTreeDepth)
		}
		t, data, err := s.get(id)
		if err != nil {
			return err
		}
		if t != typeTree {
			return fmt.Errorf("object %s is a %s, not a tree", id, t)
		}
		es, err := parseTree(data)
		if err != nil {
			return fmt.Errorf("tree %s: %w", id, err)
		}
		for _, e := range es {
			if total++; total > MaxTracked {
				return fmt.Errorf("more than %d tracked paths: not compared", MaxTracked)
			}
			p := prefix + e.name
			if len(p) > MaxPathBytes {
				return fmt.Errorf("path of more than %d bytes in the tree", MaxPathBytes)
			}
			if e.mode == "40000" {
				if err := walk(e.id, p+"/", depth+1); err != nil {
					return err
				}
				continue
			}
			if seen[p] {
				return fmt.Errorf("tree lists %q twice", p)
			}
			seen[p] = true
			out = append(out, Entry{Mode: e.mode, OID: e.id, Stage: "0", Path: p})
		}
		return nil
	}
	if err := walk(rootID, "", 0); err != nil {
		return nil, err
	}
	return out, nil
}
