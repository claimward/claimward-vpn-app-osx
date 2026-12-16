// SPDX-License-Identifier: BSD-3-Clause

package e2e

// Untagged on purpose: the ledger and the log-dir resolution are pure, so a
// plain `go test ./...` checks them without a VM.

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// groups are the check families the e2e test must run; one that left no
// result is reported NOT RUN, never silently absent.
var groups = []string{"P1", "P2", "P3", "P4", "P5", "P6"}

const defaultAbort = "test ended before completion (t.Fatal or panic; see the log above)"

// ledger is the record of one run: results, counts, and whether the test
// reached its end or was aborted.
type ledger struct {
	results []string
	fails   int
	skips   int
	aborted string
	done    bool
}

// render returns the summary lines. A run that did not finish says ABORTED
// with its reason and lists every group that never produced a result.
func (l *ledger) render() []string {
	var out []string
	if l.done {
		out = append(out, fmt.Sprintf("==== SUMMARY: %d check(s) failed, %d skipped ====", l.fails, l.skips))
	} else {
		why := l.aborted
		if why == "" {
			why = defaultAbort
		}
		out = append(out, fmt.Sprintf("==== SUMMARY: ABORTED: %s (%d failed so far) ====", why, l.fails))
	}
	for _, g := range groups {
		ran := false
		for _, r := range l.results {
			if strings.Contains(r, "  "+g+" ") || strings.Contains(r, "  "+g+":") {
				ran = true
				break
			}
		}
		if !ran {
			out = append(out, "NOT RUN  "+g)
		}
	}
	return append(out, l.results...)
}

// Presence is what a probe command answered: only a clean answer counts.
type presence int

const (
	present presence = iota
	absent
	unread // the command did not answer the question (tart failure, timeout, odd status)
)

// testPresence reads the exit status of `test -e P -o -L P`: 0 present, 1
// absent; anything else (tart exec failure, -1, the -2 timeout, 126/127, a dead
// guest agent) is UNREAD, never "absent".
func testPresence(code int) presence {
	switch code {
	case 0:
		return present
	case 1:
		return absent
	}
	return unread
}

// What `tart exec` returns when the guest agent itself fails (as opposed to a
// missing or stopped VM, 2, or the timeout, -2) has NOT been measured, so every
// code other than 0 and 1 is UNREAD; a guest-agent failure that exits 1 would
// read as "absent", which is why the checks that matter also assert presence
// first (the install steps) and the log keeps each command's output.

// worktreeState reads `git status --porcelain`: clean only when git answered
// (exit 0) with no output; a dirty tree names how many paths; a git failure is
// UNREAD. It says whether the commit in the log is the code that was tested.
func worktreeState(code int, out string) string {
	if code != 0 {
		return fmt.Sprintf("UNREAD (git status exit %d)", code)
	}
	if strings.TrimSpace(out) == "" {
		return "clean"
	}
	paths := strings.Count(strings.TrimRight(out, "\n"), "\n") + 1
	return fmt.Sprintf("DIRTY (%d paths differ from HEAD)", paths)
}

// dmgSource says where the DMG under test came from.
func dmgSource(env, def string) string {
	if env == "" {
		return "default " + def
	}
	return "E2E_DMG override " + env + " (the default would be " + def + ")"
}

// launchctlPresence reads `launchctl print`: exit 0 is loaded; "Could not find
// service" is a clean not-loaded; everything else is UNREAD.
func launchctlPresence(code int, out string) presence {
	if code == 0 {
		return present
	}
	if code > 0 && strings.Contains(out, "Could not find service") {
		return absent
	}
	return unread
}

// resolveLogDir makes the log directory absolute, once: an empty value is the
// sibling of the repository root, a relative one is taken from the root (as
// the Taskfile does), never from the test's own working directory e2e/.
func resolveLogDir(root, v string) string {
	if v == "" {
		v = filepath.Join("..", "claimward-vpn-app-osx-e2e-logs")
	}
	if !filepath.IsAbs(v) {
		v = filepath.Join(root, v)
	}
	return filepath.Clean(v)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + " ...[clipped]"
}

func TestLedgerAbortedNamesReasonAndUnrunGroups(t *testing.T) {
	l := &ledger{aborted: "build gui.test: boom"}
	l.results = []string{"PASS  setup: x", "PASS  P1 daemon", "FAIL  P2 socket"}
	l.fails = 1
	got := strings.Join(l.render(), "\n")
	for _, want := range []string{"ABORTED: build gui.test: boom", "(1 failed so far)", "NOT RUN  P3", "NOT RUN  P6"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"NOT RUN  P1", "NOT RUN  P2", "0 check(s) failed"} {
		if strings.Contains(got, bad) {
			t.Errorf("unexpected %q in:\n%s", bad, got)
		}
	}
}

func TestLedgerAbortedDefaultReason(t *testing.T) {
	got := strings.Join((&ledger{}).render(), "\n")
	if !strings.Contains(got, "ABORTED: "+defaultAbort) {
		t.Errorf("no default reason:\n%s", got)
	}
	if strings.Count(got, "NOT RUN") != len(groups) {
		t.Errorf("want every group NOT RUN:\n%s", got)
	}
}

func TestLedgerCompleted(t *testing.T) {
	l := &ledger{done: true, fails: 2, skips: 1}
	for _, g := range groups {
		l.results = append(l.results, "PASS  "+g+" something")
	}
	got := strings.Join(l.render(), "\n")
	if !strings.Contains(got, "==== SUMMARY: 2 check(s) failed, 1 skipped ====") {
		t.Errorf("bad header:\n%s", got)
	}
	if strings.Contains(got, "NOT RUN") || strings.Contains(got, "ABORTED") {
		t.Errorf("completed run flagged:\n%s", got)
	}
}

func TestLedgerCompletedStillFlagsMissingGroup(t *testing.T) {
	l := &ledger{done: true, results: []string{"PASS  P1 a"}}
	got := strings.Join(l.render(), "\n")
	if !strings.Contains(got, "NOT RUN  P2") || strings.Contains(got, "NOT RUN  P1") {
		t.Errorf("group accounting wrong:\n%s", got)
	}
}

func TestResolveLogDir(t *testing.T) {
	root := filepath.FromSlash("/w/repo")
	cases := map[string]string{
		"":          "/w/claimward-vpn-app-osx-e2e-logs",
		"../x/logs": "/w/x/logs",
		"/abs/logs": "/abs/logs",
		"rel":       "/w/repo/rel",
	}
	for in, want := range cases {
		if got := resolveLogDir(root, in); got != filepath.FromSlash(want) {
			t.Errorf("resolveLogDir(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClip(t *testing.T) {
	if clip("  abc  ", 10) != "abc" || clip("abcdef", 3) != "abc ...[clipped]" {
		t.Error("clip")
	}
}

// Only a clean answer is "absent"; a tart failure, a timeout (-2) or any odd
// status is UNREAD, which a check must fail on.
func TestWorktreeState(t *testing.T) {
	for _, c := range []struct {
		code int
		out  string
		want string
	}{
		{0, "", "clean"},
		{0, "\n", "clean"},
		{0, " M a.go\n", "DIRTY (1 paths differ from HEAD)"},
		{0, " M a.go\n?? b\n", "DIRTY (2 paths differ from HEAD)"},
		{128, "", "UNREAD (git status exit 128)"},
		{-2, " M a.go\n", "UNREAD (git status exit -2)"},
	} {
		if got := worktreeState(c.code, c.out); got != c.want {
			t.Errorf("worktreeState(%d, %q) = %q, want %q", c.code, c.out, got, c.want)
		}
	}
}

func TestDMGSource(t *testing.T) {
	if got := dmgSource("", "/r/dist/x.dmg"); got != "default /r/dist/x.dmg" {
		t.Errorf("default: %q", got)
	}
	got := dmgSource("/o/y.dmg", "/r/dist/x.dmg")
	if !strings.Contains(got, "E2E_DMG override /o/y.dmg") || !strings.Contains(got, "/r/dist/x.dmg") {
		t.Errorf("override: %q", got)
	}
}

func TestTestPresence(t *testing.T) {
	for code, want := range map[int]presence{0: present, 1: absent, 2: unread, 126: unread, 127: unread, 255: unread, -1: unread, -2: unread} {
		if got := testPresence(code); got != want {
			t.Errorf("testPresence(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestLaunchctlPresence(t *testing.T) {
	const nf = "Could not find service \"com.claimward.helper\" in domain for system"
	for name, c := range map[string]struct {
		code int
		out  string
		want presence
	}{
		"loaded":                 {0, "state = running", present},
		"not found":              {113, nf, absent},
		"failure, no message":    {1, "", unread},
		"tart failure":           {255, "tart: guest agent not running", unread},
		"timeout":                {-2, "\n[timed out after 3m0s]", unread},
		"timeout quoting the id": {-2, nf, unread},
		"unrelated failure":      {1, "Operation not permitted", unread},
	} {
		if got := launchctlPresence(c.code, c.out); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}
