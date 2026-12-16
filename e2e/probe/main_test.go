// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte{1, 2, 3}, 0o640); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"flip", p, "1"}, &out); code != 0 {
		t.Fatalf("code %d: %s", code, out.String())
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, []byte{1, 0xFD, 3}) {
		t.Fatalf("got %v", got)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestFlipRefusals(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte{1, 2, 3}, 0o640); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"not a number", []string{"flip", p, "x"}, 2},
		{"negative", []string{"flip", p, "-1"}, 2},
		{"past the end", []string{"flip", p, "3"}, 1},
		{"missing file", []string{"flip", p + ".none", "0"}, 1},
		{"usage", []string{"bogus"}, 2},
	} {
		var out bytes.Buffer
		if code := run(tc.args, &out); code != tc.code {
			t.Errorf("%s: code %d want %d (%s)", tc.name, code, tc.code, out.String())
		}
		if tc.name == "missing file" && !strings.Contains(out.String(), "no such file") {
			t.Errorf("missing file: %q", out.String())
		}
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, []byte{1, 2, 3}) {
		t.Fatalf("a refused flip changed the file: %v", got)
	}
}

func TestAvailable(t *testing.T) {
	old := available
	defer func() { available = old }()
	for _, tc := range []struct {
		answers bool
		code    int
		text    string
	}{{true, 0, "helper answers\n"}, {false, 1, "helper does not answer\n"}} {
		available = func() bool { return tc.answers }
		var out bytes.Buffer
		if code := run([]string{"available"}, &out); code != tc.code || out.String() != tc.text {
			t.Errorf("answers=%v: code %d out %q", tc.answers, code, out.String())
		}
	}
}
