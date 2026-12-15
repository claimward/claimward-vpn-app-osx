// SPDX-License-Identifier: BSD-3-Clause
//
// The installer's window: a title, a message, a progress bar and the Install,
// Uninstall and Quit buttons, as an application.Handler. Work runs on a
// goroutine and reports through a queue drained on the UI thread, the only
// one that touches the widgets.

package main

import (
	"sync/atomic"

	"github.com/claimward/claimward-vpn-app-osx/internal/ui"
	"github.com/go-widgets/application"
	"github.com/go-widgets/painter"
	"github.com/go-widgets/toolkit"
)

// Actions is what the window starts; *installer.Controller satisfies it.
type Actions interface {
	Install() error
	Uninstall() error
}

type window struct {
	act   Actions
	quit  func()
	queue *ui.Queue

	title, message *toolkit.Label
	bar            *toolkit.ProgressBar
	root           toolkit.Widget
	theme          *toolkit.Theme

	busy          bool
	buf           []byte
	width, height int
	dirty         atomic.Bool
}

func newWindow(act Actions, quit func(), queue *ui.Queue) *window {
	w := &window{act: act, quit: quit, queue: queue, theme: theme()}
	w.title = toolkit.NewLabel("Claimward VPN").SetFontSize(22)
	w.message = toolkit.NewLabel("Install Claimward and its network helper. You will be asked for an administrator's password or Touch ID.")
	w.message.Wrap = true
	w.bar = toolkit.NewProgressBar()
	w.bar.SetFraction(0)
	install := toolkit.NewButton("Install", func() {
		w.start("Waiting for authorization...", "Claimward is installed and its helper is running.", act.Install)
	})
	uninstall := toolkit.NewButton("Uninstall", func() {
		w.start("Waiting for authorization...", "Claimward and its helper are removed.", act.Uninstall)
	})
	quitBtn := toolkit.NewButton("Quit", func() {
		if !w.busy && w.quit != nil {
			w.quit()
		}
	})
	row := toolkit.NewHBox()
	row.AddFlex(install, 1)
	row.AddFlex(uninstall, 1)
	row.AddFlex(quitBtn, 1)
	root := toolkit.NewVBox()
	root.AddFixed(w.title, 36)
	root.AddFixed(w.message, 80)
	root.AddFixed(w.bar, 18)
	root.AddFlex(toolkit.NewLabel(""), 1)
	root.AddFixed(row, 34)
	w.root = toolkit.NewPadding(root, 16)
	w.dirty.Store(true)
	return w
}

// start runs one action off the UI thread. A second click while one runs is
// ignored: two authorizations at once would race on the same files.
func (w *window) start(wait, done string, f func() error) {
	if w.busy {
		return
	}
	w.busy = true
	w.bar.Indeterminate = true
	w.set(wait)
	go func() {
		err := f()
		w.queue.Post(func() {
			w.busy = false
			w.bar.Indeterminate = false
			if err != nil {
				w.bar.SetFraction(0)
				w.set(failure(err))
				return
			}
			w.bar.SetFraction(1)
			w.set(done)
		})
	}()
}

// failure words an error for the message line.
func failure(err error) string {
	return "Failed: " + err.Error()
}

// Step reports a progress line from the privileged tool; safe from any
// goroutine.
func (w *window) Step(s string) { w.queue.Post(func() { w.set(s) }) }

func (w *window) set(s string) {
	w.message.Text().Set(s)
	w.dirty.Store(true)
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

func (w *window) MouseDown(x, y int) { w.event(toolkit.Event{Kind: toolkit.EventClick, X: x, Y: y}) }
func (w *window) MouseMove(x, y int) {
	w.event(toolkit.Event{Kind: toolkit.EventMouseMove, X: x, Y: y})
}
func (w *window) MouseUp(x, y int) { w.event(toolkit.Event{Kind: toolkit.EventMouseUp, X: x, Y: y}) }
func (w *window) Scroll(int)       {}
func (w *window) Key(string, rune) {}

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
