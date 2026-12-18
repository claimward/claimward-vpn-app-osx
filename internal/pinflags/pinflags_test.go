// SPDX-License-Identifier: BSD-3-Clause

package pinflags

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	h := strings.Repeat("a1", 32)
	x := "-X " + Pkg + ".pinnedHelper=" + h
	c := " -X " + Pkg + ".pinnedConfig=" + h
	for name, ok := range map[string]string{"helper": x, "helper and config": x + c} {
		if got, err := Validate(ok); err != nil || got != ok {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for name, bad := range map[string]string{
		"empty":           "",
		"output path":     x + " -o /tmp/x",
		"extld":           x + " -linkmode=external -extld=/tmp/s",
		"extra token":     x + " -s",
		"leading flag":    "-o /tmp/x " + x,
		"wrong var":       "-X " + Pkg + ".other=" + h,
		"wrong package":   "-X evil.pinnedHelper=" + h,
		"short hex":       "-X " + Pkg + ".pinnedHelper=" + h[:63],
		"long hex":        x + "0",
		"uppercase hex":   "-X " + Pkg + ".pinnedHelper=" + strings.ToUpper(h),
		"config only":     "-X " + Pkg + ".pinnedConfig=" + h,
		"config first":    "-X " + Pkg + ".pinnedConfig=" + h + " -X " + Pkg + ".pinnedHelper=" + h,
		"twice":           x + " " + x,
		"trailing newl":   x + "\n",
		"newline inject":  x + "\n-o /tmp/x",
		"double space":    x + "  " + c[1:],
		"too big":         x + strings.Repeat(" ", MaxBytes),
		"quoted":          "'" + x + "'",
		"value with flag": "-X " + Pkg + ".pinnedHelper=" + h + "=-o",
	} {
		if got, err := Validate(bad); err == nil || got != "" {
			t.Errorf("%s: accepted %q", name, bad)
		}
	}
}
