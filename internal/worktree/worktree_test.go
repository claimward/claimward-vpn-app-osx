// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEnv(t *testing.T) {
	in := []string{"PATH=/bin", "GIT_DIR=/x", "GIT_WORK_TREE=/y", "GIT_INDEX_FILE=/i", "GIT_OBJECT_DIRECTORY=/o",
		"GIT_COMMON_DIR=/c", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_GLOBAL=/g", "GIT_CEILING_DIRECTORIES=/", "GIT_EXEC_PATH=/e", "HOME=/h", "MYGIT_DIR=z"}
	want := []string{"PATH=/bin", "GIT_EXEC_PATH=/e", "HOME=/h", "MYGIT_DIR=z", "GIT_NO_LAZY_FETCH=1"}
	if got := Env(in); !reflect.DeepEqual(got, want) {
		t.Errorf("Env = %q, want %q", got, want)
	}
	// An inherited GIT_NO_LAZY_FETCH=0 must not re-enable the lazy fetch.
	got := Env([]string{"GIT_NO_LAZY_FETCH=0", "PATH=/bin"})
	if want := []string{"PATH=/bin", "GIT_NO_LAZY_FETCH=1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Env with GIT_NO_LAZY_FETCH=0 = %q, want %q", got, want)
	}
}

func TestCommand(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere")
	c := Command("/some/dir", "status")
	want := []string{"git", "--no-replace-objects", "--no-lazy-fetch", "-C", "/some/dir", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.commitGraph=false", "-c", "core.fileMode=true", "status"}
	if !reflect.DeepEqual(c.Args, want) {
		t.Errorf("Args = %q, want %q", c.Args, want)
	}
	for _, kv := range c.Env {
		if strings.HasPrefix(kv, "GIT_DIR=") {
			t.Errorf("GIT_DIR was inherited: %q", kv)
		}
	}
	if len(c.Env) == 0 {
		t.Error("the environment is empty")
	}
}

type answer struct {
	out  string
	code int
	err  error
}

// fake answers by the first argument and, for ls-files, by --others. The
// toplevel it reports is the directory of the test, unless top says otherwise.
// `status` is the answer of `git ls-tree` (the committed tree); the index
// (ls-files -s) is empty.
func fake(dir string, top *answer, status, ls, others answer) Runner {
	return func(args ...string) (string, int, error) {
		if args[0] == "rev-parse" {
			if top != nil {
				return top.out, top.code, top.err
			}
			return dir + "\n", 0, nil
		}
		a := status
		if args[0] == "ls-files" {
			a = ls
			for _, x := range args {
				if x == "--others" {
					a = others
				}
				if x == "-s" {
					return "", 0, nil // no entry to compare with the disk
				}
			}
		}
		return a.out, a.code, a.err
	}
}

var zeroID = strings.Repeat("0", 40)

func TestCheck(t *testing.T) {
	none := answer{}
	d := t.TempDir()
	for name, tc := range map[string]struct {
		run  Runner
		want Report
	}{
		"clean": {fake(d, nil, none, answer{out: "H a\x00H b\x00"}, none), Report{}},
		// HEAD has two files the (empty) index and the disk lack.
		"changed":      {fake(d, nil, answer{out: "100644 blob " + zeroID + "\ta\x00100644 blob " + zeroID + "\tb\x00"}, none, none), Report{Changed: 2, Modified: 2}},
		"hidden":       {fake(d, nil, none, answer{out: "H a\x00S b\x00h c\x00"}, none), Report{Hidden: 2}},
		"untracked":    {fake(d, nil, none, none, answer{out: "x.go\x00y.go\x00"}), Report{Untracked: 2}},
		"empty record": {fake(d, nil, answer{out: "\x00"}, none, none), Report{}},
		// Build outputs are allowed, whatever is in them; a lookalike is not.
		"build outputs": {fake(d, nil, none, none, answer{out: "bin/app\x00dist/x/y.dmg\x00.task/c/z\x00"}), Report{}},
		"lookalikes":    {fake(d, nil, none, none, answer{out: "bin\x00dist.go\x00src/dist/x\x00.tasks/a\x00xbin/a\x00"}), Report{Untracked: 5}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Check(d, tc.run)
			if err != nil || got != tc.want {
				t.Errorf("Check = %+v, %v; want %+v", got, err, tc.want)
			}
			if got.Clean() != (tc.want == Report{}) {
				t.Errorf("Clean() = %v for %+v", got.Clean(), got)
			}
		})
	}
}

func TestReportCleanNeedsAllThree(t *testing.T) {
	for _, r := range []Report{{Changed: 1}, {Hidden: 1}, {Untracked: 1}, {Modified: 1}} {
		if r.Clean() {
			t.Errorf("%+v is clean", r)
		}
	}
	if !(Report{}).Clean() {
		t.Error("the zero Report is not clean")
	}
}

func TestCheckFailuresAreErrors(t *testing.T) {
	ok := answer{}
	bad := answer{code: 128}
	boom := answer{err: errors.New("cannot run")}
	d := t.TempDir()
	for name, tc := range map[string]struct {
		run  Runner
		want string
	}{
		"tree exit":   {fake(d, nil, bad, ok, ok), "git ls-tree exited 128"},
		"tree run":    {fake(d, nil, boom, ok, ok), "git ls-tree: cannot run"},
		"tree syntax": {fake(d, nil, answer{out: "garbage\x00"}, ok, ok), "unreadable ls-tree record"},
		"ls exit":     {fake(d, nil, ok, bad, ok), "git ls-files -v exited 128"},
		"ls run":      {fake(d, nil, ok, boom, ok), "git ls-files -v: cannot run"},
		"others exit": {fake(d, nil, ok, ok, bad), "git ls-files --others exited 128"},
		"others run":  {fake(d, nil, ok, ok, boom), "git ls-files --others: cannot run"},
		"top exit":    {fake(d, &bad, ok, ok, ok), "git rev-parse --show-toplevel exited 128"},
		"top run":     {fake(d, &boom, ok, ok, ok), "git rev-parse --show-toplevel: cannot run"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Check(d, tc.run); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v; want one containing %q", err, tc.want)
			}
		})
	}
}

// A git whose toplevel is not the directory asked about (core.worktree, or a
// subdirectory) answers about something else: an error, never a report.
func TestCheckRefusesAnotherToplevel(t *testing.T) {
	d := t.TempDir()
	other := t.TempDir()
	sub := filepath.Join(d, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ dir, top, want string }{
		"another tree":   {d, other, "is not the top of its git worktree"},
		"a subdirectory": {sub, d, "is not the top of its git worktree"},
		"the parent":     {d, filepath.Dir(d), "is not the top of its git worktree"},
		"toplevel gone":  {d, filepath.Join(d, "missing"), "git toplevel"},
		"dir gone":       {filepath.Join(d, "missing"), d, "git toplevel"},
		"empty toplevel": {d, "", "is not the top of its git worktree"},
	} {
		t.Run(name, func(t *testing.T) {
			top := answer{out: tc.top + "\n"}
			_, err := Check(tc.dir, fake(tc.dir, &top, answer{}, answer{}, answer{}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v; want one containing %q", err, tc.want)
			}
		})
	}
}

func TestSameDir(t *testing.T) {
	d := t.TempDir()
	gone := filepath.Join(d, "missing")
	if same, err := SameDir(d, d); !same || err != nil {
		t.Errorf("SameDir(d, d) = %v, %v", same, err)
	}
	if same, err := SameDir(d, t.TempDir()); same || err != nil {
		t.Errorf("SameDir(d, other) = %v, %v", same, err)
	}
	for name, p := range map[string][2]string{
		"first gone":  {gone, d},
		"second gone": {d, gone},
		"both gone":   {gone, gone},
	} {
		if same, err := SameDir(p[0], p[1]); same || err == nil {
			t.Errorf("%s: SameDir = %v, %v; want an error", name, same, err)
		}
	}
}

// A git that runs past Timeout is killed and reported, never read as an answer.
func TestRunKillsASlowGit(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := Timeout
	defer func() { Timeout = old }()
	Timeout = 200 * time.Millisecond
	start := time.Now()
	out, code, err := Run(t.TempDir(), "status")
	if !errors.Is(err, context.DeadlineExceeded) || out != "" || code != 0 {
		t.Errorf("Run = %q, %d, %v; want a deadline error", out, code, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("Run took %v; the slow git was not killed", time.Since(start))
	}
}

// The same directory through a symlink is the same worktree.
func TestCheckResolvesSymlinks(t *testing.T) {
	d := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(d, link); err != nil {
		t.Fatal(err)
	}
	top := answer{out: d + "\n"}
	if _, err := Check(link, fake(link, &top, answer{}, answer{}, answer{})); err != nil {
		t.Errorf("Check through a symlink: %v", err)
	}
	top = answer{out: link + "\n"}
	if _, err := Check(d, fake(d, &top, answer{}, answer{}, answer{})); err != nil {
		t.Errorf("Check with a symlinked toplevel: %v", err)
	}
}

func TestRunTimesOut(t *testing.T) {
	old := Timeout
	defer func() { Timeout = old }()
	Timeout = time.Nanosecond
	out, code, err := Run(t.TempDir(), "--version")
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || out != "" || code != 0 {
		t.Errorf("Run = %q, %d, %v; want a deadline error", out, code, err)
	}
}

func TestRunReturnsExitCodeAndOutput(t *testing.T) {
	out, code, err := Run(t.TempDir(), "--version")
	if err != nil || code != 0 || !strings.HasPrefix(out, "git version") {
		t.Errorf("Run --version = %q, %d, %v", out, code, err)
	}
	if _, code, err := Run(t.TempDir(), "no-such-subcommand"); err != nil || code == 0 {
		t.Errorf("Run of a bad subcommand: code %d, err %v; want a non-zero code and no error", code, err)
	}
}

func TestHidden(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want []string
	}{
		"empty":                     {"", nil},
		"all cached":                {"H a.go\x00H dir/b c\x00", nil},
		"skip-worktree":             {"H a.go\x00S b.go\x00", []string{"S b.go"}},
		"assume-unchanged":          {"H a.go\x00h b.go\x00", []string{"h b.go"}},
		"both":                      {"s c.go\x00", []string{"s c.go"}},
		"unmerged":                  {"M c.go\x00", []string{"M c.go"}},
		"other tags":                {"R a\x00C b\x00K c\x00? d\x00", []string{"R a", "C b", "K c", "? d"}},
		"name with newline":         {"H a\nS b\x00", nil},
		"tagless record":            {"x\x00", []string{"x"}},
		"tag without a path":        {"H \x00H\x00", []string{"H ", "H"}},
		"H not followed by a space": {"Hx y\x00", []string{"Hx y"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Hidden(tc.out); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Hidden(%q) = %q, want %q", tc.out, got, tc.want)
			}
		})
	}
}

// A record that is not `<mode> <type> <oid>\t<path>` (tree) or `<mode> <oid>
// <stage>\t<path>` (index) is an error, never skipped.
func TestUnreadableRecordsAreErrors(t *testing.T) {
	for name, rec := range map[string]string{
		"no tab":               "100644 blob " + zeroID + " a\x00",
		"two fields":           "100644 " + zeroID + "\ta\x00",
		"four fields":          "100644 blob " + zeroID + " x\ta\x00",
		"empty path":           "100644 blob " + zeroID + "\t\x00",
		"status format":        " M a\x00",
		"missing fields":       "\ta\x00",
		"no tab, three fields": "100644 blob " + zeroID + "\x00",
		"tab, empty meta":      "\tx\x00",
	} {
		if _, err := ParseTree(rec); err == nil || !strings.Contains(err.Error(), "unreadable") {
			t.Errorf("ParseTree %s: error = %v", name, err)
		}
	}
	for name, rec := range map[string]string{
		"no stage":    "100644 " + zeroID + "\ta\x00",
		"four fields": "100644 " + zeroID + " 0 x\ta\x00",
		"no tab":      "100644 " + zeroID + " 0\x00",
		"empty path":  "100644 " + zeroID + " 0\t\x00",
	} {
		if _, err := ParseStage(rec); err == nil || !strings.Contains(err.Error(), "unreadable") {
			t.Errorf("ParseStage %s: error = %v", name, err)
		}
	}
}

// The index listing and the content comparison are read too: a failure of
// either is an error, and so is a hash-object that answers the wrong number of
// ids (a short answer must not leave a path unchecked).
func TestCheckIndexAndHashFailuresAreErrors(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(d, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree := "100644 blob " + zeroID + "\ta\x00100644 blob " + zeroID + "\tb\x00"
	good := "100644 " + zeroID + " 0\ta\x00100644 " + zeroID + " 0\tb\x00"
	run := func(stage, hash answer) Runner {
		return func(args ...string) (string, int, error) {
			switch args[0] {
			case "rev-parse":
				return d + "\n", 0, nil
			case "ls-tree":
				return tree, 0, nil
			case "hash-object":
				return hash.out, hash.code, hash.err
			}
			for _, x := range args {
				if x == "-s" {
					return stage.out, stage.code, stage.err
				}
			}
			return "", 0, nil
		}
	}
	for name, tc := range map[string]struct {
		run  Runner
		want string
	}{
		"stage exit":   {run(answer{code: 128}, answer{out: zeroID + "\n"}), "git ls-files -s exited 128"},
		"stage run":    {run(answer{err: errors.New("cannot run")}, answer{out: zeroID + "\n"}), "git ls-files -s: cannot run"},
		"stage syntax": {run(answer{out: "garbage\x00"}, answer{out: zeroID + "\n"}), "unreadable"},
		"hash exit":    {run(answer{out: good}, answer{code: 128}), "git hash-object exited 128"},
		"hash short":   {run(answer{out: good}, answer{out: zeroID + "\n"}), "answered 1 ids for 2 paths"},
		"hash long":    {run(answer{out: good}, answer{out: zeroID + "\n" + zeroID + "\n" + zeroID + "\n"}), "answered 3 ids for 2 paths"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Check(d, tc.run); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v; want one containing %q", err, tc.want)
			}
		})
	}
}
