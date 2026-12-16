// SPDX-License-Identifier: BSD-3-Clause

//go:build unix

package installer

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"path/filepath"
)

// newStaging makes the private directory only root can enter, empty, and
// returns it. Everything root installs is copied into it first, then hashed
// there, then installed from there: the digest is of the bytes root will use.
func (e *Env) newStaging() (string, error) {
	if err := e.mkdir(filepath.Dir(e.Paths.Staging())); err != nil {
		return "", err
	}
	dir := e.Paths.Staging()
	if err := removeAll("stage.remove", dir); err != nil {
		return "", err
	}
	if err := mkdir("stage.mkdir", dir, 0o700); err != nil {
		return "", err
	}
	if err := chmod("stage.chmod", dir, 0o700); err != nil {
		return "", err
	}
	if err := e.Chown(dir, 0, 0); err != nil {
		return "", err
	}
	return dir, nil
}

// stageFile copies the one regular file src to a new dst, in the private
// directory. The directory of src is opened as a root no path can leave and the
// file without following a link, and what is read is bounded by limit.
func (e *Env) stageFile(src, dst string, mode fs.FileMode, limit int64) error {
	root, err := openRoot("stage.root", filepath.Dir(src))
	if err != nil {
		return err
	}
	defer root.Close()
	in, err := rootOpen("stage.open", root, filepath.Base(src), openFileFlags)
	if err != nil {
		return err
	}
	defer in.Close()
	return e.copyOpened(in, dst, mode, &budget{1, 1, limit})
}

// hashFile is the SHA-256 of a staged file.
func hashFile(path string) ([]byte, error) {
	f, err := openFile("pin.open", path, openFileFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := copyBytes("pin.read", h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// verifyStaged is the trust decision. It compares the staged helper, and the
// staged helper.json copied from cfg ("" when there is none), with the digests
// this installer was built with, and returns the servers of the verified
// configuration. Nothing is read from the original paths after they were
// copied, so a swap of them after the copy has no effect.
func (e *Env) verifyStaged(dir, helper, cfg string) ([]string, error) {
	sum, err := hashFile(helper)
	if err != nil {
		return nil, err
	}
	if err := e.Pin.checkHelper(sum); err != nil {
		return nil, err
	}
	staged := filepath.Join(dir, configName)
	present := cfg != ""
	if present {
		err := e.stageFile(cfg, staged, 0o600, maxConfig)
		if errors.Is(err, fs.ErrNotExist) {
			present = false
		} else if err != nil {
			return nil, err
		}
	}
	// The bytes that are hashed are the bytes that are parsed.
	var b []byte
	if present {
		if b, err = readSmall(staged); err != nil {
			return nil, err
		}
	}
	csum := sha256.Sum256(b)
	if err := e.Pin.checkConfig(present, csum[:]); err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	return ParseServers(b)
}

// PrecheckSource is the unprivileged early refusal: the helper of the app that
// is about to be copied into the person's folder must be the one p was built
// with, so a changed or unpinned bundle is refused before anything is placed.
// It decides nothing for root, which stages and hashes again.
func PrecheckSource(src string, p Pin) error {
	sum, err := hashFile(filepath.Join(src, "Contents", "MacOS", helperName))
	if err != nil {
		return err
	}
	return p.checkHelper(sum)
}
