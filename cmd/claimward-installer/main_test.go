// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
	"github.com/claimward/claimward-vpn-app-osx/internal/ui"
	"github.com/go-widgets/toolkit"
)

type fakeActions struct {
	mu      sync.Mutex
	err     error
	release chan struct{}
	calls   []string
}

func (f *fakeActions) do(what string) error {
	f.mu.Lock()
	f.calls = append(f.calls, what)
	f.mu.Unlock()
	if f.release != nil {
		<-f.release
	}
	return f.err
}
func (f *fakeActions) Install(dest string) error   { return f.do("install " + dest) }
func (f *fakeActions) Uninstall(dest string) error { return f.do("uninstall " + dest) }

func (f *fakeActions) got() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "|")
}

func testOptions() Options {
	return Options{
		Home:     "/Users/me",
		Validate: func(string) error { return nil },
		Free:     func(string) (uint64, error) { return 42_000_000_000, nil },
	}
}

// wait runs the result posted by an action; a result that never comes is a
// failure, not a hang.
func wait(q *ui.Queue, w *window) {
	deadline := time.Now().Add(10 * time.Second)
	for !q.Pending() {
		if time.Now().After(deadline) {
			panic("no result was posted within 10 s")
		}
		time.Sleep(time.Millisecond)
	}
	w.Frame()
}

func TestWizardBusyIgnoresEveryInput(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{}
	o := testOptions()
	o.Validate = func(d string) error { return errors.New("no good: " + d) }
	w := newWindow(act, nil, q, o)
	w.Resize(680, 440, 1)
	w.goNext()
	w.selectChoice(len(w.choices))
	w.other.SetText("/x")
	w.Frame()
	b := w.other.Bounds()
	w.MouseDown(b.X+5, b.Y+5) // focus the entry
	w.busy = true
	w.Key("", 'Z')
	w.goBack()
	w.goNext()
	w.uninstall()
	if w.other.Value() != "/x" || w.cur != stepDestination || w.destNote.Text().Get() != "" || act.got() != "" {
		t.Fatalf("busy window reacted: %q step %d note %q calls %q", w.other.Value(), w.cur, w.destNote.Text().Get(), act.got())
	}
	w.busy = false
	w.cur = stepIntro
	w.busy = true
	w.goNext()
	if w.cur != stepIntro {
		t.Fatalf("Continue moved a busy window to step %d", w.cur)
	}
	w.cur = stepSummary
	w.goBack()
	if w.cur != stepSummary {
		t.Fatalf("Back moved a busy window to step %d", w.cur)
	}
}

func TestWizardUninstallRefusals(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{}
	o := testOptions()
	w := newWindow(act, nil, q, o)
	// Outside the destination step nothing starts.
	w.uninstall()
	if w.busy || w.cur != stepIntro {
		t.Fatalf("uninstall started on the Introduction: busy %v step %d", w.busy, w.cur)
	}
	// An empty "another folder" starts nothing.
	w.goNext()
	w.selectChoice(len(w.choices))
	w.uninstall()
	if w.busy || w.cur != stepDestination {
		t.Fatalf("uninstall of no folder started: busy %v step %d", w.busy, w.cur)
	}
	// A folder that fails validation starts nothing and says why.
	w.opts.Validate = func(d string) error { return errors.New("no good: " + d) }
	w.other.SetText("/y")
	w.uninstall()
	if w.busy || !strings.Contains(w.destNote.Text().Get(), "no good: /y") {
		t.Fatalf("uninstall of a refused folder: busy %v note %q", w.busy, w.destNote.Text().Get())
	}
}

func TestWindowPaintsOnlyWhenSomethingChanged(t *testing.T) {
	w := newWindow(&fakeActions{}, nil, &ui.Queue{}, testOptions())
	w.Resize(680, 440, 1)
	if _, _, _, painted := w.Frame(); !painted {
		t.Fatal("the first frame did not paint")
	}
	if _, _, _, painted := w.Frame(); painted {
		t.Fatal("a frame with nothing changed painted again")
	}
}

func TestRunOpensTheWindowOnlyWithoutArguments(t *testing.T) {
	old := guiFunc
	defer func() { guiFunc = old }()
	opened := 0
	var fail error
	guiFunc = func() error { opened++; return fail }
	var out, errb bytes.Buffer
	if got := run(nil, 501, &out, &errb); got != 0 || opened != 1 {
		t.Fatalf("no args: exit %d, opened %d", got, opened)
	}
	fail = errors.New("no display")
	if got := run(nil, 501, &out, &errb); got != 1 || !strings.Contains(errb.String(), "no display") {
		t.Fatalf("gui failure: exit %d, stderr %q", got, errb.String())
	}
	opened = 0
	if got := run([]string{"x"}, 501, &out, &errb); got != 2 || opened != 0 {
		t.Fatalf("with args: exit %d, opened %d", got, opened)
	}
}

func TestRunRejectsArguments(t *testing.T) {
	old := guiFunc
	defer func() { guiFunc = old }()
	guiFunc = func() error { return nil }
	var out, errb bytes.Buffer
	if got := run([]string{"--bogus"}, 501, &out, &errb); got != 2 {
		t.Fatalf("exit = %d, want 2", got)
	}
	if !strings.Contains(errb.String(), "usage") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

func TestRunPrivilegedRefusesNonRoot(t *testing.T) {
	for _, a := range []string{"--privileged-install", "--privileged-install-helper"} {
		var out, errb bytes.Buffer
		got := run([]string{a}, 501, &out, &errb)
		if got == 0 {
			t.Fatalf("%s: a non-root privileged run must fail", a)
		}
		if !strings.Contains(out.String(), "ERROR") {
			t.Fatalf("%s: stdout = %q, want an ERROR line", a, out.String())
		}
	}
}

func TestFailureWording(t *testing.T) {
	if got := failure(errors.New("boom")); got != "Failed: boom" {
		t.Fatalf("got %q", got)
	}
}

func TestSize(t *testing.T) {
	for n, want := range map[uint64]string{0: "0 bytes", 999: "999 bytes", 1000: "1.0 kB", 42_000_000_000: "42.0 GB", 1_500_000: "1.5 MB"} {
		if got := size(n); got != want {
			t.Errorf("size(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestWizardSteps(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{}
	// ~/Applications is offered only when it exists.
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "Applications"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := testOptions()
	opts.Home = home
	userApps := filepath.Join(home, "Applications")
	w := newWindow(act, func() {}, q, opts)
	w.Resize(680, 440, 1)

	// Introduction: the current step is marked, Back does nothing.
	if w.cur != stepIntro || !strings.HasPrefix(w.steps[0].Text().Get(), ">") || strings.HasPrefix(w.steps[1].Text().Get(), ">") {
		t.Fatalf("intro: step %d, %q %q", w.cur, w.steps[0].Text().Get(), w.steps[1].Text().Get())
	}
	w.goBack()
	if w.cur != stepIntro {
		t.Fatal("Back on the first step moved")
	}
	w.goNext()
	if w.cur != stepDestination || w.next.Label().Get() != "Install" || w.pages.Visible().Get() != "Destination" {
		t.Fatalf("destination: step %d %q", w.cur, w.next.Label().Get())
	}
	// The default is the system folder, with the volume's free space.
	if got := w.destination(); got != installer.SystemApplications {
		t.Fatalf("default destination %q", got)
	}
	if got := w.freeLabel.Text().Get(); !strings.Contains(got, "42.0 GB") || !strings.Contains(got, installer.SystemApplications) {
		t.Fatalf("free space label = %q", got)
	}
	w.selectChoice(1)
	if got := w.destination(); got != userApps || !strings.HasPrefix(w.radios[1].Label().Get(), "(x)") || !strings.HasPrefix(w.radios[0].Label().Get(), "( )") {
		t.Fatalf("home choice: %q, %q %q", got, w.radios[0].Label().Get(), w.radios[1].Label().Get())
	}
	w.goBack()
	if w.cur != stepIntro {
		t.Fatal("Back did not return to the introduction")
	}
	w.goNext()

	// Install: runs, then the summary.
	w.goNext()
	if w.cur != stepInstall || !w.busy {
		t.Fatalf("install: step %d busy %v", w.cur, w.busy)
	}
	wait(q, w)
	if w.cur != stepSummary || w.busy || !w.ok || w.next.Label().Get() != "Close" {
		t.Fatalf("summary: step %d busy %v ok %v", w.cur, w.busy, w.ok)
	}
	if got := act.got(); got != "install "+userApps {
		t.Fatalf("calls = %q", got)
	}
	if got := w.summary.Text().Get(); !strings.Contains(got, userApps) {
		t.Fatalf("summary = %q", got)
	}
	quit := false
	w.quit = func() { quit = true }
	w.goNext()
	if !quit {
		t.Fatal("Close did not quit")
	}
}

func TestWizardRefusesBadDestinationBeforeAskingTheSystem(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{}
	o := testOptions()
	o.Validate = func(d string) error { return errors.New("no good: " + d) }
	w := newWindow(act, nil, q, o)
	w.goNext()
	w.selectChoice(len(w.choices))
	w.other.SetText("relative/path")
	if got := w.destination(); got != "relative/path" {
		t.Fatalf("destination = %q", got)
	}
	w.goNext()
	if w.cur != stepDestination || w.busy || act.got() != "" || !strings.Contains(w.destNote.Text().Get(), "no good: relative/path") {
		t.Fatalf("a refused destination went on: step %d, calls %q, note %q", w.cur, act.got(), w.destNote.Text().Get())
	}
	w.uninstall()
	if act.got() != "" {
		t.Fatalf("uninstall of a refused destination ran: %q", act.got())
	}
}

func TestWizardTypingSelectsAndFillsOther(t *testing.T) {
	q := &ui.Queue{}
	w := newWindow(&fakeActions{}, nil, q, testOptions())
	w.Resize(680, 440, 1)
	w.goNext()
	w.selectChoice(len(w.choices))
	// Focus the entry with a click on it (laid out by a frame), then type.
	w.Frame()
	b := w.other.Bounds()
	w.MouseDown(b.X+5, b.Y+5)
	for _, r := range "/Volumes/X" {
		w.Key("", r)
	}
	if got := w.other.Value(); got != "/Volumes/X" {
		t.Fatalf("typed %q", got)
	}
	w.Key("Backspace", 0)
	if got := w.other.Value(); got != "/Volumes/" {
		t.Fatalf("after Backspace %q", got)
	}
	if got := w.freeLabel.Text().Get(); !strings.Contains(got, "/Volumes/") {
		t.Fatalf("free label = %q", got)
	}
}

// Typing selects "another folder" without any other gesture: the install must
// go where the person typed, not to the radio that was selected before.
func TestWizardTypingAloneSelectsOther(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{}
	w := newWindow(act, nil, q, testOptions())
	w.Resize(680, 440, 1)
	w.goNext()
	w.Frame()
	if w.choice != 0 {
		t.Fatalf("initial choice %d", w.choice)
	}
	b := w.other.Bounds()
	// A click elsewhere than the entry changes nothing.
	w.MouseDown(b.X+b.W+500, b.Y+b.H+500)
	if w.choice != 0 {
		t.Fatalf("a click outside the entry selected %d", w.choice)
	}
	w.MouseDown(b.X+5, b.Y+5) // focus only, no selectChoice call
	if w.choice != len(w.choices) {
		t.Fatalf("a click on the entry left choice %d", w.choice)
	}
	w.selectChoice(0)
	for _, r := range "/Users/me/Tools" {
		w.Key("", r)
	}
	if w.choice != len(w.choices) || w.destination() != "/Users/me/Tools" {
		t.Fatalf("typing left choice %d, destination %q", w.choice, w.destination())
	}
	w.goNext()
	wait(q, w)
	if got := act.got(); got != "install /Users/me/Tools" {
		t.Fatalf("calls = %q", got)
	}
}

// The entry of "another folder" belongs to the destination step: what happens
// to it on another step is not a choice.
func TestWizardOtherEntryIsIgnoredOffTheDestinationStep(t *testing.T) {
	q := &ui.Queue{}
	w := newWindow(&fakeActions{}, nil, q, testOptions())
	w.Resize(680, 440, 1)
	w.goNext()
	w.Frame()
	b := w.other.Bounds()
	if b.W <= 0 || b.H <= 0 {
		t.Fatalf("the entry has no bounds: %+v", b)
	}
	w.MouseDown(b.X+5, b.Y+5) // focus the entry
	w.goBack()
	w.Frame()
	if w.cur == stepDestination {
		t.Fatal("Back stayed on the destination step")
	}
	w.choice = 0
	if w.clickedOther(b.X+5, b.Y+5) {
		t.Error("a click was taken for the entry off the destination step")
	}
	w.MouseDown(b.X+5, b.Y+5)
	if w.choice != 0 {
		t.Errorf("a click off the destination step selected %d", w.choice)
	}
	for _, r := range "abc" {
		w.Key("", r)
	}
	if w.choice != 0 {
		t.Errorf("typing off the destination step selected %d", w.choice)
	}
	if got := w.other.Value(); got != "" {
		t.Errorf("typing off the destination step reached the hidden entry: %q", got)
	}
	w.Key("Backspace", 0)
	// Nor is the free space of a hidden entry asked for.
	w.choice = len(w.choices)
	asked := 0
	w.opts.Free = func(string) (uint64, error) { asked++; return 1, nil }
	w.Key("", 'x')
	if asked != 0 {
		t.Errorf("typing off the destination step asked for the free space %d times", asked)
	}
	w.goNext()
	w.Frame()
	w.choice = len(w.choices)
	w.Key("", 'x')
	if asked == 0 {
		t.Error("typing in the entry of the destination step did not refresh the free space")
	}
	if got := w.other.Value(); got != "x" {
		t.Errorf("typing on the destination step did not reach the entry: %q", got)
	}
}

func TestWizardFailureAndBack(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{err: errors.New("denied")}
	w := newWindow(act, nil, q, testOptions())
	w.goNext()
	w.goNext()
	wait(q, w)
	if w.cur != stepSummary || w.ok || w.summary.Text().Get() != "Failed: denied" {
		t.Fatalf("failure: step %d ok %v %q", w.cur, w.ok, w.summary.Text().Get())
	}
	w.goBack()
	if w.cur != stepDestination {
		t.Fatalf("Back from a failed summary went to %d", w.cur)
	}
}

func TestWizardUninstall(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{}
	w := newWindow(act, nil, q, testOptions())
	w.uninstall() // not on the destination step: ignored
	if act.got() != "" {
		t.Fatal("uninstall ran outside the destination step")
	}
	w.goNext()
	w.uninstall()
	wait(q, w)
	if act.got() != "uninstall "+installer.SystemApplications || w.cur != stepSummary || !w.ok {
		t.Fatalf("uninstall: %q step %d ok %v", act.got(), w.cur, w.ok)
	}
}

func TestWindowStartIgnoresSecondClickAndPostsResult(t *testing.T) {
	q := &ui.Queue{}
	act := &fakeActions{release: make(chan struct{})}
	w := newWindow(act, nil, q, testOptions())
	w.Resize(680, 440, 1)

	run := func() error { return act.Install("/x") }
	w.start("wait", "done", run)
	w.start("wait", "done", run) // ignored: busy
	if !w.busy {
		t.Fatal("not busy after start")
	}
	// Back and Continue are ignored while it runs.
	w.goBack()
	w.goNext()
	if w.cur != stepInstall {
		t.Fatalf("moved to step %d while busy", w.cur)
	}
	close(act.release)
	wait(q, w)
	if w.busy {
		t.Fatal("still busy after the result was posted")
	}
	if got := w.message.Text().Get(); got != "done" {
		t.Fatalf("message = %q", got)
	}
	act.mu.Lock()
	defer act.mu.Unlock()
	if len(act.calls) != 1 {
		t.Fatalf("calls = %d, want 1 (second click must be ignored)", len(act.calls))
	}
}

func TestWindowStepAndResize(t *testing.T) {
	q := &ui.Queue{}
	w := newWindow(&fakeActions{}, nil, q, testOptions())
	w.Resize(0, 10, 1) // ignored
	if w.buf != nil {
		t.Fatal("a zero-width resize must be ignored")
	}
	if _, _, _, painted := w.Frame(); painted {
		t.Fatal("nothing to paint before the first resize")
	}
	w.Resize(680, 440, 1)
	w.Step("copying")
	buf, wd, ht, painted := w.Frame()
	if !painted || wd != 680 || ht != 440 || len(buf) != 4*680*440 {
		t.Fatalf("frame = %d %d %d %v", len(buf), wd, ht, painted)
	}
	if got := w.message.Text().Get(); got != "copying" {
		t.Fatalf("message = %q", got)
	}
	// Every step paints without a panic, and the mouse is accepted.
	for s := stepIntro; s <= stepSummary; s++ {
		w.show(s)
		w.MouseMove(10, 10)
		w.MouseUp(10, 10)
		w.Scroll(1)
		if _, _, _, painted := w.Frame(); !painted {
			t.Fatalf("step %d did not paint", s)
		}
	}
	if !w.NeedsPresent() && !w.PresentImmediate() && w.PresentThrottle() {
		t.Fatal("present flags")
	}
}

func TestBanner(t *testing.T) {
	px := banner(4, 3)
	if len(px) != 4*4*3 || px[3] != 0xFF {
		t.Fatalf("banner = %d bytes", len(px))
	}
}

var _ toolkit.Widget = (*toolkit.Entry)(nil)
