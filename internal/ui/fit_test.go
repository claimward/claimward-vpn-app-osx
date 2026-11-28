// SPDX-License-Identifier: BSD-3-Clause
//
// The server window fits its content: no empty band under the last control, a
// banner of the same logical size at 1x and 2x, and a title that follows the
// card. These drive the real tree at both scales, like the live-scale tests.

package ui

import (
	"math"
	"testing"

	"github.com/go-widgets/toolkit"
)

const fitWidth = 480.0 // the window's width in logical points (cmd/claimward-app)

// atScale runs f with the toolkit's metric scale set to s.
func atScale(t *testing.T, s float64, f func()) {
	t.Helper()
	old := toolkit.MetricScale()
	toolkit.SetMetricScale(s)
	defer toolkit.SetMetricScale(old)
	f()
}

// settingsAt is the server window over a fake core, sized to the height it
// asks for at scale s, and drawn.
func settingsAt(t *testing.T, s float64, card int, formMsg string) (*View, *ViewModel, int, int) {
	t.Helper()
	q := &Queue{}
	vm := NewViewModel(twoServers(), WithPost(q.Post), WithSettingsWindow(func() (func(), bool) { return func() {}, true }))
	sv := NewSettingsView(vm, q)
	t.Cleanup(func() { vm.Stop(); vm.Wait(); sv.Close() })
	vm.Refresh()
	vm.Wait()
	sv.Resize(int(fitWidth*s), int(300*s), s)
	sv.Frame()
	vm.setCard(card)
	vm.FormMsg.Set(formMsg)
	sv.Frame()
	h := sv.PreferredHeight(fitWidth)
	if h <= 0 {
		t.Fatalf("no preferred height at %vx on card %d", s, card)
	}
	w, hpx := int(fitWidth*s), int(h*s)
	sv.Resize(w, hpx, s)
	sv.Frame()
	return sv, vm, w, hpx
}

// lastBottom is the lowest edge of what the card shows: its buttons, and the
// message when there is one.
func lastBottom(v *View, card int, formMsg string) int {
	var ws []toolkit.Widget
	switch card {
	case FormURL:
		ws = []toolkit.Widget{v.w.next, v.w.cancel}
	case FormPreview:
		ws = []toolkit.Widget{v.w.add, v.w.back, v.w.cancelPreview}
	default:
		ws = []toolkit.Widget{v.w.done}
	}
	if formMsg != "" {
		ws = append(ws, v.w.formMsg)
	}
	bottom := 0
	for _, w := range ws {
		if r := w.Bounds(); r.Y+r.H > bottom {
			bottom = r.Y + r.H
		}
	}
	return bottom
}

// No card leaves an empty band under its last control beyond the standard
// margin, at either scale, with or without a message.
func TestTheServerWindowHasNoEmptyBandUnderItsLastControl(t *testing.T) {
	for _, s := range []float64{1, 2} {
		for _, card := range []int{FormURL, FormPreview, FormEdit} {
			for _, msg := range []string{"", "Reading the server's description…", "https://vpn.example.org did not answer as a Claimward server: a long refusal that wraps to a second line at this width, and then to a third"} {
				atScale(t, s, func() {
					v, _, _, h := settingsAt(t, s, card, msg)
					bottom := lastBottom(v, card, msg)
					band := h - bottom
					margin := toolkit.Scaled(margin)
					if band < margin || band > margin+int(math.Ceil(s)) {
						t.Errorf("scale %v card %d msg %q: %d px under the last control (bottom %d of %d), want the %d px margin", s, card, msg, band, bottom, h, margin)
					}
				})
			}
		}
	}
}

// The line under the form, when it has something to say, is part of the height
// and the last thing in the window; when empty it takes no room.
func TestTheLineUnderTheFormTakesRoomOnlyWhenItSays(t *testing.T) {
	atScale(t, 1, func() {
		v, vm, w, h := settingsAt(t, 1, FormURL, "")
		quiet := v.PreferredHeight(fitWidth)
		vm.Message.Set("The server was added.")
		v.Frame()
		loud := v.PreferredHeight(fitWidth)
		if loud <= quiet {
			t.Fatalf("height %v with a message, %v without", loud, quiet)
		}
		v.Resize(w, int(loud), 1)
		v.Frame()
		if r := v.w.message.Bounds(); r.Y+r.H != int(loud)-toolkit.Scaled(margin) {
			t.Errorf("message %+v in a window %d tall (was %d): not the last row above the margin", r, int(loud), h)
		}
	})
}

// The window is as tall as the card showing: the shortest card does not keep
// the tallest one's room.
func TestTheServerWindowFollowsTheCard(t *testing.T) {
	atScale(t, 1, func() {
		var hs [3]float64
		for card := range hs {
			v, _, _, _ := settingsAt(t, 1, card, "")
			hs[card] = v.PreferredHeight(fitWidth)
		}
		if !(hs[FormURL] < hs[FormEdit]) || hs[FormPreview] <= hs[FormURL] {
			t.Errorf("heights by card %v: want the edit card the tallest and the address card the shortest", hs)
		}
	})
}

// The same logical height at 1x and 2x, to the rounding of the text.
func TestTheServerWindowAsksTheSameLogicalHeightAtEveryScale(t *testing.T) {
	for _, card := range []int{FormURL, FormPreview, FormEdit} {
		var hs []float64
		for _, s := range []float64{1, 2} {
			atScale(t, s, func() {
				v, _, _, _ := settingsAt(t, s, card, "")
				hs = append(hs, v.PreferredHeight(fitWidth))
			})
		}
		if math.Abs(hs[0]-hs[1]) > 4 {
			t.Errorf("card %d: %v pt at 1x, %v pt at 2x", card, hs[0], hs[1])
		}
	}
}

// The banner is the same size in points at 1x and 2x, edge to edge, and
// titled for the card.
func TestTheBannerIsTheSameSizeAtEveryScaleAndTitledForTheCard(t *testing.T) {
	for _, s := range []float64{1, 2} {
		atScale(t, s, func() {
			for card, title := range map[int]string{FormURL: "Add a server", FormPreview: "Add a server", FormEdit: "Edit server"} {
				v, _, w, _ := settingsAt(t, s, card, "")
				b := v.w.banner.Bounds()
				if b.X != 0 || b.Y != 0 || b.W != w || b.H != int(bannerH*s) {
					t.Errorf("scale %v: banner %+v in a %d px wide window, want 0,0 %dx%d", s, b, w, w, int(bannerH*s))
				}
				if l := v.w.banner.logo.Bounds(); l.W != int(bannerMark*s) || l.H < l.W {
					t.Errorf("scale %v: mark %dx%d, want %d wide and room to draw it square", s, l.W, l.H, int(bannerMark*s))
				}
				if got := v.w.banner.title.Text().Get(); got != title {
					t.Errorf("card %d: bound title %q, want %q", card, got, title)
				}
				v.Frame()
				if got := v.w.banner.Title; got != title {
					t.Errorf("card %d: title %q, want %q", card, got, title)
				}
			}
		})
	}
}

// Editing a server through the real command shows "Edit server", and the main
// window's own form is untouched by the banner.
func TestEditingAServerTitlesTheBanner(t *testing.T) {
	q := &Queue{}
	vm := NewViewModel(twoServers(), WithPost(q.Post), WithSettingsWindow(func() (func(), bool) { return func() {}, true }))
	sv := NewSettingsView(vm, q)
	t.Cleanup(func() { vm.Stop(); vm.Wait(); sv.Close() })
	vm.Refresh()
	vm.Wait()
	settle(vm, q)
	vm.ServerIndex.Set(1)
	settle(vm, q)
	run(vm, q, vm.EditServer.Execute)
	if got := vm.FormTitle.Get(); got != "Edit server" || vm.FormCard.Get() != FormEdit {
		t.Fatalf("editing: %q card %d", got, vm.FormCard.Get())
	}
	run(vm, q, vm.CloseSettings.Execute)
	run(vm, q, vm.AddServer.Execute)
	if got := vm.FormTitle.Get(); got != "Add a server" || vm.FormCard.Get() != FormURL {
		t.Errorf("adding: %q card %d", got, vm.FormCard.Get())
	}
}

// A window that is not the server window has no opinion about its height.
func TestOnlyTheServerWindowFitsItsHeight(t *testing.T) {
	v, _ := newTestView(t, twoServers())
	if h := v.PreferredHeight(480); h != 0 {
		t.Errorf("the main window asked for %v", h)
	}
	sv := NewSettingsView(NewViewModel(twoServers()), &Queue{})
	defer sv.Close()
	if h := sv.PreferredHeight(0); h != 0 {
		t.Errorf("zero width asked for %v", h)
	}
}
