// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
)

func write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func hexOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestThePackageIsThisModulesInstaller(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "module "+strings.TrimSuffix(pkg, "/internal/installer")+"\n") {
		t.Errorf("pkg %q is not in the module: %.60q", pkg, b)
	}
}

func TestPrintsTheHelperPin(t *testing.T) {
	var out, errb bytes.Buffer
	h := write(t, "claimward-helper", "helper bytes")
	if err := run([]string{"-helper", h}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	want := "-X " + pkg + ".pinnedHelper=" + hexOf([]byte("helper bytes")) + "\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestWritesTheCanonicalConfigAndPinsIt(t *testing.T) {
	var out, errb bytes.Buffer
	h := write(t, "claimward-helper", "h")
	in := write(t, "in.json", `{ "servers": [ "https://vpn.example.org" ] }`)
	dst := filepath.Join(t.TempDir(), "helper.json")
	if err := run([]string{"-helper", h, "-servers", in, "-config-out", dst}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(installer.ConfigFile([]string{"https://vpn.example.org"})) {
		t.Errorf("not canonical: %q", b)
	}
	if !strings.Contains(out.String(), ".pinnedConfig="+hexOf(b)) || !strings.Contains(out.String(), ".pinnedHelper="+hexOf([]byte("h"))) {
		t.Errorf("%q", out.String())
	}
}

func TestRefusals(t *testing.T) {
	h := write(t, "claimward-helper", "h")
	bad := write(t, "bad.json", `{"servers":["http://cleartext"]}`)
	dst := filepath.Join(t.TempDir(), "helper.json")
	for name, args := range map[string][]string{
		"no helper":       {},
		"missing helper":  {"-helper", filepath.Join(t.TempDir(), "none")},
		"servers only":    {"-helper", h, "-servers", bad},
		"out only":        {"-helper", h, "-config-out", dst},
		"invalid servers": {"-helper", h, "-servers", bad, "-config-out", dst},
		"missing servers": {"-helper", h, "-servers", filepath.Join(t.TempDir(), "none"), "-config-out", dst},
		"unknown flag":    {"-helper", h, "-x"},
		"extra argument":  {"-helper", h, "more"},
		"unwritable out":  {"-helper", h, "-servers", write(t, "ok.json", `{"servers":[]}`), "-config-out", filepath.Join(t.TempDir(), "no", "dir", "x")},
	} {
		var out, errb bytes.Buffer
		if err := run(args, &out, &errb); err == nil || out.Len() != 0 {
			t.Errorf("%s: %v %q", name, err, out.String())
		}
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("a refused run wrote a helper.json")
	}
}

// Each refusal says why, so a missing flag is not taken for a missing file.
func TestRefusalsSayWhy(t *testing.T) {
	h := write(t, "claimward-helper", "h")
	dst := filepath.Join(t.TempDir(), "helper.json")
	var out bytes.Buffer
	err := run(nil, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "-helper is required") {
		t.Errorf("no helper: %v", err)
	}
	err = run([]string{"-helper", h, "-servers", filepath.Join(t.TempDir(), "none"), "-config-out", dst}, &out, &out)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing servers: %v", err)
	}
}

func TestMainReportsAndExits(t *testing.T) {
	old, oldArgs := osExit, os.Args
	defer func() { osExit, os.Args = old, oldArgs }()
	code := -1
	osExit = func(c int) { code = c }
	os.Args = []string{"pinldflags"}
	main()
	if code != 1 {
		t.Errorf("exit code %d", code)
	}
}
