// SPDX-License-Identifier: BSD-3-Clause
//
// The installer's window, laid out as the system's own Installer: an image and
// the list of steps (the current one marked) on the left, the step's pane on
// the right, Back and Continue at the bottom right. The steps are Introduction,
// Destination, Install and Summary. It is an application.Handler. Work runs on
// a goroutine and reports through a queue drained on the UI thread, the only
// one that touches the widgets.

package main

import (
	"fmt"
	"sync/atomic"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
	"github.com/claimward/claimward-vpn-app-osx/internal/ui"
	"github.com/go-widgets/application"
	"github.com/go-widgets/mvvm"
	"github.com/go-widgets/mvvmtk"
	"github.com/go-widgets/painter"
	"github.com/go-widgets/toolkit"
)

// Actions is what the window starts; *installer.Controller satisfies it. dest
// is the folder the person chose for Claimward.app.
type Actions interface {
	Install(dest string) error
	Uninstall(dest string) error
}

// Options are the window's environment; a zero value uses the real one.
type Options struct {
	// Home is the person's home folder.
	Home string
	// Validate checks a destination before anything is asked of the system.
	Validate func(dir string) error
	// Free is the bytes available on the volume that holds dir.
	Free func(dir string) (uint64, error)
}

type step int

const (
	stepIntro step = iota
	stepDestination
	stepInstall
	stepSummary
)

var stepNames = [...]string{"Introduction", "Destination", "Install", "Summary"}

// Window and pane geometry, in logical pixels.
const (
	winWidth, winHeight = 680, 440
	sideWidth           = 190
)

type window struct {
	act   Actions
	opts  Options
	quit  func()
	queue *ui.Queue
	vm    *viewModel

	title, message, summary *toolkit.Label
	steps                   [len(stepNames)]*toolkit.Label
	bar                     *toolkit.ProgressBar
	pages                   *toolkit.Stack
	back, next              *toolkit.Button

	choices    []installer.Destination
	choice     int // index in choices; len(choices) is "another folder"
	radios     []*toolkit.Button
	radioNames []string
	other      *toolkit.Entry
	destNote   *toolkit.Label
	freeLabel  *toolkit.Label

	root  toolkit.Widget
	theme *toolkit.Theme

	cur           step
	ok            bool // the last run succeeded
	busy          bool
	buf           []byte
	width, height int
	dirty         atomic.Bool
}

func newWindow(act Actions, quit func(), queue *ui.Queue, opts Options) *window {
	if opts.Validate == nil {
		opts.Validate = installer.ValidateDestination
	}
	if opts.Free == nil {
		opts.Free = installer.FreeSpace
	}
	w := &window{act: act, opts: opts, quit: quit, queue: queue, theme: theme(), vm: newViewModel()}
	w.choices = installer.Destinations(opts.Home)

	w.title = toolkit.NewLabel("").SetFontSize(20)
	w.message = wrapped("")
	w.summary = wrapped("")
	w.bar = toolkit.NewProgressBar()
	w.bar.SetFraction(0)

	w.pages = toolkit.NewStack()
	w.pages.AddPage(stepNames[stepIntro], w.introPane())
	w.pages.AddPage(stepNames[stepDestination], w.destinationPane())
	w.pages.AddPage(stepNames[stepInstall], w.installPane())
	w.pages.AddPage(stepNames[stepSummary], w.summaryPane())

	w.back = toolkit.NewButton("Go Back", w.goBack)
	w.next = toolkit.NewButton("Continue", w.goNext)
	buttons := toolkit.NewHBox()
	buttons.AddFlex(toolkit.NewLabel(""), 1)
	buttons.AddFixed(w.back, 110)
	buttons.AddFixed(toolkit.NewLabel(""), 8)
	buttons.AddFixed(w.next, 130)

	right := toolkit.NewVBox()
	right.AddFixed(w.title, 40)
	right.AddFlex(w.pages, 1)
	right.AddFixed(buttons, 34)

	side := toolkit.NewVBox()
	side.AddFixed(toolkit.NewImageFit(banner(sideWidth-24, 110), sideWidth-24, 110), 120)
	for i, n := range stepNames {
		w.steps[i] = toolkit.NewLabel(n)
		side.AddFixed(w.steps[i], 26)
	}
	side.AddFlex(toolkit.NewLabel(""), 1)

	row := toolkit.NewHBox()
	row.AddFixed(toolkit.NewPadding(side, 12), sideWidth)
	row.AddFlex(toolkit.NewPadding(right, 16), 1)
	w.root = row
	w.bind()

	w.selectChoice(0)
	w.show(stepIntro)
	return w
}

// bind wires every observable of the view-model to its widget. The binders are
// the only writers of widget state; the window sets the view-model.
func (w *window) bind() {
	inv := func() { w.dirty.Store(true) }
	vm := w.vm
	mvvmtk.BindLabel(w.title, vm.Title, inv)
	mvvmtk.BindLabel(w.message, vm.Message, inv)
	mvvmtk.BindLabel(w.summary, vm.Summary, inv)
	mvvmtk.BindLabel(w.freeLabel, vm.FreeText, inv)
	mvvmtk.BindLabel(w.destNote, vm.DestNote, inv)
	mvvm.BindTwoWay(vm.Next, w.next.Label(), inv)
	for i, l := range w.steps {
		mvvmtk.BindLabel(l, vm.Steps[i], inv)
	}
	for i, b := range w.radios {
		mvvm.BindTwoWay(vm.Radios[i], b.Label(), inv)
	}
}

func wrapped(s string) *toolkit.Label {
	l := toolkit.NewLabel(s)
	l.Wrap = true
	return l
}

func (w *window) introPane() toolkit.Widget {
	v := toolkit.NewVBox()
	v.AddFixed(wrapped("Welcome to the Claimward VPN installer.\n\n"+
		"It installs Claimward.app and the network helper that connects the VPN. "+
		"The helper is installed in /Library/PrivilegedHelperTools, owned by root, "+
		"whichever folder you choose for the app.\n\n"+
		"You will be asked for an administrator's password or Touch ID."), 170)
	v.AddFlex(toolkit.NewLabel(""), 1)
	return v
}

func (w *window) destinationPane() toolkit.Widget {
	v := toolkit.NewVBox()
	v.AddFixed(wrapped("Choose where to install Claimward.app:"), 28)
	for i, d := range w.choices {
		i, d := i, d
		b := toolkit.NewButton(d.Name, func() { w.selectChoice(i) })
		w.vm.addRadio(d.Name)
		w.radios = append(w.radios, b)
		w.radioNames = append(w.radioNames, d.Name)
		v.AddFixed(b, 32)
	}
	n := len(w.choices)
	w.radioNames = append(w.radioNames, "Another folder (type its full path):")
	w.vm.addRadio(w.radioNames[n])
	w.radios = append(w.radios, toolkit.NewButton(w.radioNames[n], func() { w.selectChoice(n) }))
	v.AddFixed(w.radios[n], 32)
	w.other = toolkit.NewEntry("")
	v.AddFixed(w.other, 30)
	w.freeLabel = wrapped("")
	v.AddFixed(w.freeLabel, 44)
	w.destNote = wrapped("")
	v.AddFixed(w.destNote, 44)
	uninstall := toolkit.NewButton("Uninstall from this destination", w.uninstall)
	row := toolkit.NewHBox()
	row.AddFixed(uninstall, 250)
	row.AddFlex(toolkit.NewLabel(""), 1)
	v.AddFixed(row, 32)
	v.AddFlex(toolkit.NewLabel(""), 1)
	return v
}

func (w *window) installPane() toolkit.Widget {
	v := toolkit.NewVBox()
	v.AddFixed(w.message, 80)
	v.AddFixed(w.bar, 18)
	v.AddFlex(toolkit.NewLabel(""), 1)
	return v
}

func (w *window) summaryPane() toolkit.Widget {
	v := toolkit.NewVBox()
	v.AddFixed(w.summary, 200)
	v.AddFlex(toolkit.NewLabel(""), 1)
	return v
}

// selectChoice marks one destination and shows its volume and free space.
func (w *window) selectChoice(i int) {
	w.choice = i
	for j, o := range w.vm.Radios {
		mark := "( ) "
		if j == i {
			mark = "(x) "
		}
		o.Set(mark + w.radioNames[j])
	}
	w.refreshFree()
	w.dirty.Store(true)
}

// destination is the folder chosen, as typed for "another folder".
func (w *window) destination() string {
	if w.choice < len(w.choices) {
		return w.choices[w.choice].Dir
	}
	return w.other.Value()
}

func (w *window) refreshFree() {
	dir := w.destination()
	free, err := w.opts.Free(dir)
	switch {
	case dir == "":
		w.vm.FreeText.Set("")
	case err != nil:
		w.vm.FreeText.Set("Free space on this volume is unknown.")
	default:
		w.vm.FreeText.Set(fmt.Sprintf("Volume of %s: %s available.", dir, size(free)))
	}
}

// size words a byte count for a person.
func size(n uint64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d bytes", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

// show moves to a step and sets the left list, the title and the buttons.
func (w *window) show(s step) {
	w.cur = s
	for i, o := range w.vm.Steps {
		mark := "    "
		if step(i) == s {
			mark = ">  "
		}
		o.Set(mark + stepNames[i])
	}
	w.pages.SetVisible(stepNames[s])
	w.vm.Title.Set(stepNames[s])
	w.vm.Next.Set("Continue")
	switch s {
	case stepDestination:
		w.vm.Next.Set("Install")
	case stepSummary:
		w.vm.Next.Set("Close")
	}
	w.dirty.Store(true)
}

func (w *window) goBack() {
	if w.busy {
		return
	}
	switch w.cur {
	case stepDestination:
		w.show(stepIntro)
	case stepSummary:
		w.show(stepDestination)
	}
}

func (w *window) goNext() {
	if w.busy {
		return
	}
	switch w.cur {
	case stepIntro:
		w.show(stepDestination)
	case stepDestination:
		dir := w.destination()
		if err := w.opts.Validate(dir); err != nil {
			w.vm.DestNote.Set(failure(err))
			w.dirty.Store(true)
			return
		}
		w.vm.DestNote.Set("")
		w.start("Waiting for authorization...", "Claimward is installed in "+dir+" and its helper is running.", func() error { return w.act.Install(dir) })
	case stepSummary:
		if w.quit != nil {
			w.quit()
		}
	}
}

func (w *window) uninstall() {
	if w.busy || w.cur != stepDestination {
		return
	}
	dir := w.destination()
	if dir == "" {
		return
	}
	if dir != installer.SystemApplications {
		if err := w.opts.Validate(dir); err != nil {
			w.vm.DestNote.Set(failure(err))
			w.dirty.Store(true)
			return
		}
	}
	w.start("Waiting for authorization...", "Claimward and its helper are removed.", func() error { return w.act.Uninstall(dir) })
}

// start runs one action off the UI thread, on the Install step, and ends on the
// Summary. A second click while one runs is ignored: two authorizations at once
// would race on the same files.
func (w *window) start(wait, done string, f func() error) {
	if w.busy {
		return
	}
	w.busy = true
	w.show(stepInstall)
	w.bar.Indeterminate = true
	w.set(wait)
	go func() {
		err := f()
		w.queue.Post(func() {
			w.busy = false
			w.bar.Indeterminate = false
			w.ok = false
			if err != nil {
				w.bar.SetFraction(0)
				w.set(failure(err))
				w.summarise()
				return
			}
			w.ok = true
			w.bar.SetFraction(1)
			w.set(done)
			w.summarise()
		})
	}()
}

// summarise shows the last message on the Summary step.
func (w *window) summarise() {
	w.vm.Summary.Set(w.vm.Message.Get())
	w.show(stepSummary)
}

// failure words an error for the message line.
func failure(err error) string {
	return "Failed: " + err.Error()
}

// Step reports a progress line from the privileged tool; safe from any
// goroutine.
func (w *window) Step(s string) { w.queue.Post(func() { w.set(s) }) }

func (w *window) set(s string) {
	w.vm.Message.Set(s)
	w.dirty.Store(true)
}

// banner is the left column's picture: a vertical gradient in the accent
// colour, as RGBA.
func banner(width, height int) []byte {
	px := make([]byte, 4*width*height)
	for y := 0; y < height; y++ {
		t := float64(y) / float64(height)
		r, g, b := byte(0x1D+t*0x30), byte(0x63+t*0x40), byte(0x5E+t*0x40)
		for x := 0; x < width; x++ {
			i := 4 * (y*width + x)
			px[i], px[i+1], px[i+2], px[i+3] = r, g, b, 0xFF
		}
	}
	return px
}

// Resize is told the framebuffer's size in device pixels.
func (w *window) Resize(width, height int, _ float64) {
	if width <= 0 || height <= 0 {
		return
	}
	w.width, w.height = width, height
	w.buf = make([]byte, 4*width*height)
	w.root.SetBounds(toolkit.Rect{W: width, H: height})
	w.dirty.Store(true)
}

// Frame runs what was posted, then paints when something changed or the bar
// animates.
func (w *window) Frame() ([]byte, int, int, bool) {
	w.queue.Drain()
	if w.buf == nil {
		return nil, 0, 0, false
	}
	if w.busy {
		w.bar.Tick(1.0 / 30)
		w.dirty.Store(true)
	}
	if !w.dirty.Swap(false) {
		return w.buf, w.width, w.height, false
	}
	bg := w.theme.Background
	for i := 0; i+3 < len(w.buf); i += 4 {
		w.buf[i], w.buf[i+1], w.buf[i+2], w.buf[i+3] = bg.R, bg.G, bg.B, bg.A
	}
	w.root.Draw(painter.NewPixelPainter(w.buf, w.width, w.height), w.theme)
	return w.buf, w.width, w.height, true
}

func (w *window) NeedsPresent() bool     { return w.dirty.Load() || w.busy || w.queue.Pending() }
func (w *window) PresentImmediate() bool { return w.NeedsPresent() }
func (w *window) PresentThrottle() bool  { return false }

func (w *window) event(ev toolkit.Event) {
	w.root.OnEvent(ev)
	w.dirty.Store(true)
}

func (w *window) MouseDown(x, y int) {
	w.event(toolkit.Event{Kind: toolkit.EventClick, X: x, Y: y})
	if !w.busy && w.clickedOther(x, y) && w.choice != len(w.choices) {
		w.selectChoice(len(w.choices))
	}
}
func (w *window) MouseMove(x, y int) {
	w.event(toolkit.Event{Kind: toolkit.EventMouseMove, X: x, Y: y})
}
func (w *window) MouseUp(x, y int) { w.event(toolkit.Event{Kind: toolkit.EventMouseUp, X: x, Y: y}) }
func (w *window) Scroll(int)       {}

// Key forwards typing to the focused widget: a printable rune is a character,
// anything else a named key. Typing in "another folder" selects it.
func (w *window) Key(name string, r rune) {
	if w.busy || w.cur != stepDestination {
		// Off the Destination step the folder entry is hidden: typing must not
		// reach it, or the destination would change unseen.
		return
	}
	before := w.other.Value()
	if r >= 0x20 && r != 0x7f {
		w.event(toolkit.Event{Kind: toolkit.EventChar, Code: string(r)})
	} else {
		w.event(toolkit.Event{Kind: toolkit.EventKeyDown, Code: name})
	}
	switch {
	case w.other.Value() != before && w.choice != len(w.choices):
		// The text changed: the person is typing a folder, so it is the choice.
		w.selectChoice(len(w.choices))
	case w.choice == len(w.choices):
		w.refreshFree()
	}
}

// clickedOther reports whether a click at (x, y) is on the "another folder"
// entry of the visible destination step.
func (w *window) clickedOther(x, y int) bool {
	if w.cur != stepDestination {
		return false
	}
	return w.other.HitTest(x, y)
}

// theme is a plain light theme: an installer needs no brand skin.
func theme() *toolkit.Theme {
	return &toolkit.Theme{
		Background:   toolkit.RGBA{R: 0xF2, G: 0xF2, B: 0xF2, A: 0xFF},
		Surface:      toolkit.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
		SurfaceAlt:   toolkit.RGBA{R: 0xE4, G: 0xE4, B: 0xE4, A: 0xFF},
		OnBackground: toolkit.RGBA{R: 0x1A, G: 0x1A, B: 0x1A, A: 0xFF},
		OnSurface:    toolkit.RGBA{R: 0x1A, G: 0x1A, B: 0x1A, A: 0xFF},
		Accent:       toolkit.RGBA{R: 0x1D, G: 0x63, B: 0x5E, A: 0xFF},
		Border:       toolkit.RGBA{R: 0xB0, G: 0xB0, B: 0xB0, A: 0xFF},
	}
}

var _ application.Handler = (*window)(nil)
