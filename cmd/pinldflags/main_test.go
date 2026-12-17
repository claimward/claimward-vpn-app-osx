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

// execute drives RootCmd with args, returning the stdout it wrote and its error.
func execute(args ...string) (string, string, error) {
	c := RootCmd()
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), errb.String(), err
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
	h := write(t, "claimward-helper", "helper bytes")
	out, _, err := execute("--helper", h)
	if err != nil {
		t.Fatal(err)
	}
	want := "-X " + pkg + ".pinnedHelper=" + hexOf([]byte("helper bytes")) + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestWritesTheCanonicalConfigAndPinsIt(t *testing.T) {
	h := write(t, "claimward-helper", "h")
	in := write(t, "in.json", `{ "servers": [ "https://vpn.example.org" ] }`)
	dst := filepath.Join(t.TempDir(), "helper.json")
	out, _, err := execute("--helper", h, "--servers", in, "--config-out", dst)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(installer.ConfigFile([]string{"https://vpn.example.org"})) {
		t.Errorf("not canonical: %q", b)
	}
	if !strings.Contains(out, ".pinnedConfig="+hexOf(b)) || !strings.Contains(out, ".pinnedHelper="+hexOf([]byte("h"))) {
		t.Errorf("%q", out)
	}
}

// --config-out as a symlink is refused, and neither the link nor its target
// changes; no pin is printed for a config that was not written.
func TestConfigOutSymlinkIsRefused(t *testing.T) {
	h := write(t, "claimward-helper", "h")
	in := write(t, "in.json", `{ "servers": [ "https://vpn.example.org" ] }`)
	d := t.TempDir()
	target := filepath.Join(d, "target")
	link := filepath.Join(d, "helper.json")
	if err := os.WriteFile(target, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	out, _, err := execute("--helper", h, "--servers", in, "--config-out", link)
	if err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("err = %v; want a symlink refusal", err)
	}
	if out != "" {
		t.Errorf("printed %q for a refused write", out)
	}
	if b, _ := os.ReadFile(target); string(b) != "precious" {
		t.Errorf("the target was written through: %q", b)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("the link was replaced: %q, %v", got, err)
	}
}

func TestRefusals(t *testing.T) {
	h := write(t, "claimward-helper", "h")
	bad := write(t, "bad.json", `{"servers":["http://cleartext"]}`)
	dst := filepath.Join(t.TempDir(), "helper.json")
	for name, args := range map[string][]string{
		"no helper":       {},
		"missing helper":  {"--helper", filepath.Join(t.TempDir(), "none")},
		"servers only":    {"--helper", h, "--servers", bad},
		"out only":        {"--helper", h, "--config-out", dst},
		"invalid servers": {"--helper", h, "--servers", bad, "--config-out", dst},
		"missing servers": {"--helper", h, "--servers", filepath.Join(t.TempDir(), "none"), "--config-out", dst},
		"unknown flag":    {"--helper", h, "--x"},
		"single dash":     {"-helper", h},
		"extra argument":  {"--helper", h, "more"},
		"unwritable out":  {"--helper", h, "--servers", write(t, "ok.json", `{"servers":[]}`), "--config-out", filepath.Join(t.TempDir(), "no", "dir", "x")},
	} {
		if out, _, err := execute(args...); err == nil || out != "" {
			t.Errorf("%s: %v %q", name, err, out)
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
	_, _, err := execute()
	if err == nil || !strings.Contains(err.Error(), "--helper is required") {
		t.Errorf("no helper: %v", err)
	}
	_, _, err = execute("--helper", h, "--servers", write(t, "s.json", "{}"))
	if err == nil || !strings.Contains(err.Error(), "go together") {
		t.Errorf("servers without config-out: %v", err)
	}
	_, _, err = execute("--helper", h, "--servers", filepath.Join(t.TempDir(), "none"), "--config-out", dst)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing servers: %v", err)
	}
	_, _, err = execute("--helper", h, "more")
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("extra argument: %v", err)
	}
}

func TestMainReportsAndExits(t *testing.T) {
	old, oldArgs, oldErr := osExit, os.Args, os.Stderr
	defer func() { osExit, os.Args, os.Stderr = old, oldArgs, oldErr }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	code := -1
	osExit = func(c int) { code = c }
	os.Args = []string{"pinldflags"}
	main()
	w.Close()
	var buf bytes.Buffer
	buf.ReadFrom(r)
	if code != 1 {
		t.Errorf("exit code %d", code)
	}
	if !strings.HasPrefix(buf.String(), "pinldflags: ") || !strings.Contains(buf.String(), "--helper is required") {
		t.Errorf("stderr = %q", buf.String())
	}
}

func TestMainSucceedsQuietly(t *testing.T) {
	h := write(t, "claimward-helper", "h")
	old, oldArgs, oldOut := osExit, os.Args, os.Stdout
	defer func() { osExit, os.Args, os.Stdout = old, oldArgs, oldOut }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	osExit = func(c int) { t.Errorf("osExit(%d) on a good run", c) }
	os.Args = []string{"pinldflags", "--helper", h}
	main()
	w.Close()
	var buf bytes.Buffer
	buf.ReadFrom(r)
	if want := "-X " + pkg + ".pinnedHelper=" + hexOf([]byte("h")) + "\n"; buf.String() != want {
		t.Errorf("stdout = %q, want %q", buf.String(), want)
	}
}
