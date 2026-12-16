// SPDX-License-Identifier: BSD-3-Clause

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// report records every check with its evidence. A check that did not run is a
// FAIL or a SKIP with its reason, never a silent pass; the summary at the end
// lists them all.
type report struct {
	t *testing.T
	ledger
}

// fatalf records why the run is aborted, then stops the test.
func (r *report) fatalf(format string, a ...any) {
	r.t.Helper()
	r.aborted = fmt.Sprintf(format, a...)
	r.t.Fatalf(format, a...)
}

// finish marks that the test ran to its end; without it the summary says
// ABORTED.
func (r *report) finish() { r.done = true }

func (r *report) logf(format string, a ...any) {
	r.t.Helper()
	r.t.Logf(format, a...)
}

func (r *report) check(name string, ok bool, evidence string) {
	r.t.Helper()
	verdict := "PASS"
	if !ok {
		verdict = "FAIL"
		r.fails++
		r.t.Errorf("FAIL %s", name)
	}
	r.results = append(r.results, fmt.Sprintf("%s  %s", verdict, name))
	r.t.Logf("%s  %s\n      evidence: %s", verdict, name, clip(evidence, 900))
}

func (r *report) skip(name, reason string) {
	r.t.Helper()
	r.skips++
	r.results = append(r.results, fmt.Sprintf("SKIP  %s (%s)", name, reason))
	r.t.Logf("SKIP  %s: %s", name, reason)
}

func (r *report) summary() {
	for _, l := range r.render() {
		r.t.Log(l)
	}
}

// res is what a command in the guest (or on the host) answered.
type res struct {
	out  string
	code int
}

func (x res) ok() bool { return x.code == 0 }

func (x res) lastLine() string {
	lines := strings.Split(strings.TrimRight(x.out, "\n"), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (x res) String() string { return fmt.Sprintf("exit=%d output=%q", x.code, clip(x.out, 700)) }

// host runs a program on the host, in dir.
func host(t *testing.T, dir string, timeout time.Duration, env []string, name string, args ...string) res {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = nil
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return res{out: buf.String(), code: exitCode(err)}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// vm is the throwaway guest, driven through `tart exec` (the Tart guest agent
// of the cirruslabs images: exit statuses and stdin travel, no password, no SSH).
type vm struct {
	t    *testing.T
	r    *report
	name string
}

// sh runs a /bin/sh script in the guest as the logged-in user (admin).
func (v *vm) sh(script string) res { v.t.Helper(); return v.shIn(nil, 3*time.Minute, script) }

func (v *vm) shIn(stdin io.Reader, timeout time.Duration, script string) res {
	v.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args := []string{"exec"}
	if stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, v.name, "/bin/sh", "-c", script)
	cmd := exec.CommandContext(ctx, "tart", args...)
	cmd.Stdin = stdin
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	x := res{out: buf.String(), code: exitCode(err)}
	if ctx.Err() != nil {
		x.code = -2
		x.out += "\n[timed out after " + timeout.String() + "]"
	}
	v.t.Logf("guest$ %s\n      -> %s", script, x)
	return x
}

// put copies a host file into the guest.
func (v *vm) put(src, dst string, mode string) res {
	v.t.Helper()
	f, err := os.Open(src)
	if err != nil {
		v.t.Fatalf("open %s: %v", src, err)
	}
	defer f.Close()
	return v.shIn(f, 10*time.Minute, "cat > "+q(dst)+" && chmod "+mode+" "+q(dst))
}

// q single-quotes s for /bin/sh.
func q(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
