// SPDX-License-Identifier: BSD-3-Clause

package worktree

import (
	"reflect"
	"testing"
)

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
