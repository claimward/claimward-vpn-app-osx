// SPDX-License-Identifier: BSD-3-Clause
//
// The server window's banner: the Claimward mark and the window's title on the
// toolkit's header bar, across the top of the window, edge to edge. Its size is
// in logical points (toolkit.Scaled), so it is the same size at 1x and 2x; the
// mark is the brand's own vector (internal/brand), rasterised at the size it is
// drawn. The bar, the mark's seat and the title's centring are the toolkit's.

package ui

import (
	"github.com/go-widgets/painter"
	"github.com/go-widgets/toolkit"

	"github.com/claimward/claimward-vpn-app-osx/internal/brand"
)

// The banner, in logical points: its height and the mark's side.
const (
	bannerH    = 56
	bannerMark = 32
)

// banner is the header bar showing the mark and the title. title holds the text
// the view model binds; sync copies it to the bar.
type banner struct {
	*toolkit.HeaderBar
	logo  *toolkit.Logo
	title *toolkit.Label
}

func newBanner() *banner {
	b := &banner{
		HeaderBar: toolkit.NewHeaderBar(""),
		logo:      toolkit.NewLogo("Claimward", func() string { return brand.MarkWhiteSVG }),
		title:     toolkit.NewLabel(""),
	}
	b.logo.SetBounds(toolkit.Rect{W: toolkit.Scaled(bannerMark)})
	b.Start = []toolkit.Widget{b.logo}
	return b
}

// bannerHeight is the band's height in device pixels.
func bannerHeight() int { return toolkit.Scaled(bannerH) }

// sync shows the bound title on the bar.
func (b *banner) sync() { b.Title = b.title.Text().Get() }

// Draw shows the bound title, then the bar.
func (b *banner) Draw(p painter.Painter, theme *toolkit.Theme) {
	b.sync()
	b.HeaderBar.Draw(p, theme)
}

// Children lets the accessibility walk reach the mark.
func (b *banner) Children() []toolkit.Widget { return []toolkit.Widget{b.logo} }
