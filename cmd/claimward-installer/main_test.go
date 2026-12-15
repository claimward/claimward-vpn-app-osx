// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/claimward/claimward-vpn-app-osx/internal/ui"
)

type fakeActions struct {
	mu      sync.Mutex
	err     error
	release chan struct{}
	calls   int
}

func (f *fakeActions) Install() error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.release != nil {
		<-f.release
	}
	return f.err
}
func (f *fakeActions) Uninstall() error { return f.Install() }

func TestRunRejectsArguments(t *testing.T) {
	var out, errb bytes.Buffer
	if got := run([]string{"--bogus"}, 501, &out, &errb); got != 2 {
		t.Fatalf("exit = %d, want 2", got)
	}
	if !strings.Contains(errb.String(), "usage") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

func TestRunPrivilegedRefusesNonRoot(t *testing.T) {
	var out, errb bytes.Buffer
	got := run([]string{"--privileged-install"}, 501, &out, &errb)
	if got == 0 {
		t.Fatalf("a non-root privileged run must fail")
	}
	if !strings.Contains(out.String(), "ERROR") {
		t.Fatalf("stdout = %q, want an ERROR line", out.String())
	}
}

func TestFailureWording(t *testing.T) {
	if got := failure(errors.New("boom")); got != "Failed: boom" {
		t.Fatalf("got %q", got)
	}
}

func TestWindowStartIgnoresSecondClickAndPostsResult(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{release: make(chan struct{})}
	w := newWindow(act, nil, q)
	w.Resize(460, 260, 1)

	w.start("wait", "done", act.Install)
	w.start("wait", "done", act.Install) // ignored: busy
	if !w.busy {
		t.Fatal("not busy after start")
	}
	close(act.release)
	for !q.Pending() {
	}
	w.Frame()
	if w.busy {
		t.Fatal("still busy after the result was posted")
	}
	if got := w.message.Text().Get(); got != "done" {
		t.Fatalf("message = %q", got)
	}
	act.mu.Lock()
	defer act.mu.Unlock()
	if act.calls != 1 {
		t.Fatalf("calls = %d, want 1 (second click must be ignored)", act.calls)
	}
}

func TestWindowStartReportsFailure(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{err: errors.New("denied")}
	w := newWindow(act, nil, q)
	w.start("wait", "done", act.Install)
	for !q.Pending() {
	}
	w.Frame()
	if got := w.message.Text().Get(); got != "Failed: denied" {
		t.Fatalf("message = %q", got)
	}
}

func TestWindowStepAndResize(t *testing.T) {
	q := &ui.Queue{}
	w := newWindow(&fakeActions{}, nil, q)
	w.Resize(0, 10, 1) // ignored
	if w.buf != nil {
		t.Fatal("a zero-width resize must be ignored")
	}
	if _, _, _, painted := w.Frame(); painted {
		t.Fatal("nothing to paint before the first resize")
	}
	w.Resize(460, 260, 1)
	w.Step("copying")
	buf, wd, ht, painted := w.Frame()
	if !painted || wd != 460 || ht != 260 || len(buf) != 4*460*260 {
		t.Fatalf("frame = %d %d %d %v", len(buf), wd, ht, painted)
	}
	if got := w.message.Text().Get(); got != "copying" {
		t.Fatalf("message = %q", got)
	}
}
