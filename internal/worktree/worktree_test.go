// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestEnv(t *testing.T) {
	in := []string{"PATH=/bin", "GIT_DIR=/x", "GIT_WORK_TREE=/y", "GIT_INDEX_FILE=/i", "GIT_OBJECT_DIRECTORY=/o",
		"GIT_COMMON_DIR=/c", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_GLOBAL=/g", "GIT_CEILING_DIRECTORIES=/", "GIT_EXEC_PATH=/e", "HOME=/h", "MYGIT_DIR=z"}
	want := []string{"PATH=/bin", "GIT_EXEC_PATH=/e", "HOME=/h", "MYGIT_DIR=z"}
	if got := Env(in); !reflect.DeepEqual(got, want) {
		t.Errorf("Env = %q, want %q", got, want)
	}
}

func TestCommand(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere")
	c := Command("/some/dir", "status")
	want := []string{"git", "-C", "/some/dir", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "status"}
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

// fake answers by the first argument and, for ls-files, by --others.
func fake(status, ls, others answer) Runner {
	return func(args ...string) (string, int, error) {
		a := status
		if args[0] == "ls-files" {
			a = ls
			for _, x := range args {
				if x == "--others" {
					a = others
				}
			}
		}
		return a.out, a.code, a.err
	}
}

func TestCheck(t *testing.T) {
	none := answer{}
	for name, tc := range map[string]struct {
		run  Runner
		want Report
	}{
		"clean":                    {fake(none, answer{out: "H a\x00H b\x00"}, none), Report{}},
		"changed":                  {fake(answer{out: " M a\n D b\n"}, none, none), Report{Changed: 2}},
		"untracked in status only": {fake(answer{out: "?? c\n"}, none, none), Report{}},
		"hidden":                   {fake(none, answer{out: "H a\x00S b\x00h c\x00"}, none), Report{Hidden: 2}},
		"untracked":                {fake(none, none, answer{out: "x.go\x00y.go\x00"}), Report{Untracked: 2}},
		"blank line":               {fake(answer{out: " M a\n\n"}, none, none), Report{Changed: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Check(tc.run)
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
	for _, r := range []Report{{Changed: 1}, {Hidden: 1}, {Untracked: 1}} {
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
	for name, run := range map[string]Runner{
		"status exit": fake(bad, ok, ok),
		"status run":  fake(boom, ok, ok),
		"ls exit":     fake(ok, bad, ok),
		"ls run":      fake(ok, boom, ok),
		"others exit": fake(ok, ok, bad),
		"others run":  fake(ok, ok, boom),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Check(run); err == nil {
				t.Error("no error")
			}
		})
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
