package main

import (
	"github.com/bankai-tensei/gowaku/core"
	"github.com/bankai-tensei/gowaku/geom"
	"github.com/bankai-tensei/gowaku/layout"
	"github.com/bankai-tensei/gowaku/paint"
)

// GaugeSegment is one colored horizontal range on a BandGauge.
type GaugeSegment struct {
	Lo, Hi float64
	Color  geom.Color
}

// BandGauge is a lightweight custom gowaku widget that renders a horizontal
// banded range meter (e.g. red / amber / green target zones) with a crisp
// marker for the current score and an optional live preview marker when
// hovering a rewrite or typing in the rewrite box.
type BandGauge struct {
	Width        float32 // 0 = expand to available constraint width
	Height       float32 // default 12
	Min, Max     float64
	Value        float64
	HasPreview   bool
	PreviewValue float64
	Segments     []GaugeSegment
	MarkerColor  geom.Color
	PreviewColor geom.Color
	BorderColor  geom.Color
}

func (BandGauge) Key() core.Key { return nil }

func (g BandGauge) CreateRenderObject() core.RenderObject {
	return &renderBandGauge{cfg: g}
}

func (g BandGauge) UpdateRenderObject(ro core.RenderObject) {
	r := ro.(*renderBandGauge)
	sizeChanged := r.cfg.Width != g.Width || r.cfg.Height != g.Height
	r.cfg = g
	if sizeChanged {
		r.MarkNeedsLayout()
	}
	r.MarkNeedsPaint()
}

type renderBandGauge struct {
	core.RenderBase
	cfg BandGauge
	sz  geom.Size
}

func (r *renderBandGauge) Layout(c layout.Constraints) geom.Size {
	h := r.cfg.Height
	if h <= 0 {
		h = 12
	}
	w := r.cfg.Width
	if w <= 0 {
		if c.MaxW > 0 && c.MaxW < 1e6 {
			w = c.MaxW
		} else {
			w = 140
		}
	}
	r.sz = c.Constrain(geom.Size{W: w, H: h})
	return r.sz
}

func (r *renderBandGauge) Paint(cv *paint.Canvas, off geom.Offset) {
	w, h := r.sz.W, r.sz.H
	if w <= 4 || h <= 2 {
		return
	}
	lo, hi := r.cfg.Min, r.cfg.Max
	if hi <= lo {
		lo, hi = 0, 100
	}
	toX := func(v float64) float32 {
		if v < lo {
			v = lo
		}
		if v > hi {
			v = hi
		}
		return float32((v-lo)/(hi-lo)) * w
	}

	trackTop := float32(2)
	trackH := h - 4
	if trackH < 4 {
		trackTop = 0
		trackH = h
	}
	radius := trackH / 2

	cv.Save()
	cv.Translate(off.X, off.Y)

	// Clip to rounded track so colored bands sit cleanly inside rounded ends.
	trackRect := geom.Rect{X: 0, Y: trackTop, W: w, H: trackH}
	trackRR := geom.RRectAll(trackRect, radius)

	cv.Save()
	cv.ClipRRect(trackRR)
	for _, seg := range r.cfg.Segments {
		x0 := toX(seg.Lo)
		x1 := toX(seg.Hi)
		if x1 <= x0 {
			continue
		}
		cv.DrawRect(
			geom.Rect{X: x0, Y: trackTop, W: x1 - x0, H: trackH},
			paint.Paint{Color: seg.Color},
		)
	}
	// Subtle vertical dividers between bands.
	for i := 1; i < len(r.cfg.Segments); i++ {
		x := toX(r.cfg.Segments[i].Lo)
		cv.DrawRect(
			geom.Rect{X: x - 0.5, Y: trackTop, W: 1, H: trackH},
			paint.Paint{Color: r.cfg.BorderColor},
		)
	}
	cv.Restore()

	// Subtle outer border around the banded track.
	cv.DrawRRect(trackRR, paint.Paint{
		Stroke: &paint.Stroke{Width: 1, Color: r.cfg.BorderColor},
	})

	// Optional connecting delta stripe + preview marker when hovering or drafting.
	curX := toX(r.cfg.Value)
	if r.cfg.HasPreview {
		prevX := toX(r.cfg.PreviewValue)
		dLo, dHi := curX, prevX
		if dHi < dLo {
			dLo, dHi = dHi, dLo
		}
		if dHi-dLo >= 1 {
			cv.DrawRect(
				geom.Rect{X: dLo, Y: trackTop + trackH/2 - 1.5, W: dHi - dLo, H: 3},
				paint.Paint{Color: r.cfg.PreviewColor.WithAlpha(0.75)},
			)
		}
		px := clampF32(prevX-2.5, 0, w-5)
		cv.DrawRRect(
			geom.RRectAll(geom.Rect{X: px, Y: 0.5, W: 5, H: h - 1}, 2.5),
			paint.Paint{Color: r.cfg.PreviewColor},
		)
	}

	// Primary current-score marker needle.
	mx := clampF32(curX-2, 0, w-4)
	cv.DrawRRect(
		geom.RRectAll(geom.Rect{X: mx, Y: 0, W: 4, H: h}, 2),
		paint.Paint{Color: r.cfg.MarkerColor},
	)

	cv.Restore()
}

func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// CheckState controls the visual state of an integrated Lattice phrase checkbox.
type CheckState int

const (
	CheckOff     CheckState = iota // unchecked empty box
	CheckPartial                   // single-word anchor: half-gray fill + muted checkmark
	CheckFull                      // multi-word range: full accent fill + white checkmark
)

// PhraseCheckbox draws a crisp 3-state checkbox integrated inside each Word
// Lattice slot header: empty (off), half-gray check (1-word anchor — click a
// second box to select the range to it, or click again to clear), or full
// accent check (word inside an active multi-word phrase range).
type PhraseCheckbox struct {
	Size        float32 // default 14
	State       CheckState
	FieldColor  geom.Color
	BorderColor geom.Color
	GrayColor   geom.Color
	AccentColor geom.Color
	OnAccent    geom.Color
}

func (PhraseCheckbox) Key() core.Key { return nil }

func (p PhraseCheckbox) CreateRenderObject() core.RenderObject {
	return &renderPhraseCheckbox{cfg: p}
}

func (p PhraseCheckbox) UpdateRenderObject(ro core.RenderObject) {
	r := ro.(*renderPhraseCheckbox)
	if r.cfg.Size != p.Size {
		r.MarkNeedsLayout()
	}
	r.cfg = p
	r.MarkNeedsPaint()
}

type renderPhraseCheckbox struct {
	core.RenderBase
	cfg PhraseCheckbox
	sz  geom.Size
}

func (r *renderPhraseCheckbox) Layout(c layout.Constraints) geom.Size {
	s := r.cfg.Size
	if s <= 0 {
		s = 14
	}
	r.sz = c.Constrain(geom.Size{W: s, H: s})
	return r.sz
}

func (r *renderPhraseCheckbox) Paint(cv *paint.Canvas, off geom.Offset) {
	w, h := r.sz.W, r.sz.H
	if w < 6 || h < 6 {
		return
	}
	cv.Save()
	cv.Translate(off.X, off.Y)

	box := geom.Rect{X: 0, Y: 0, W: w, H: h}
	rr := geom.RRectAll(box, 3)

	switch r.cfg.State {
	case CheckOff:
		cv.DrawRRect(rr, paint.Paint{Color: r.cfg.FieldColor})
		cv.DrawRRect(rr, paint.Paint{Stroke: &paint.Stroke{Width: 1.2, Color: r.cfg.BorderColor}})

	case CheckPartial:
		// Half-gray box: field ground + lower-left diagonal gray half + muted checkmark.
		cv.Save()
		cv.ClipRRect(rr)
		cv.DrawRect(box, paint.Paint{Color: r.cfg.FieldColor})
		var half paint.Path
		half.MoveTo(0, 0)
		half.LineTo(0, h)
		half.LineTo(w, h)
		half.Close()
		cv.DrawPath(&half, paint.Paint{Color: r.cfg.GrayColor.WithAlpha(0.32)})
		cv.Restore()
		cv.DrawRRect(rr, paint.Paint{Stroke: &paint.Stroke{Width: 1.2, Color: r.cfg.GrayColor}})
		drawCheckmark(cv, w, h, r.cfg.GrayColor)

	case CheckFull:
		cv.DrawRRect(rr, paint.Paint{Color: r.cfg.AccentColor})
		drawCheckmark(cv, w, h, r.cfg.OnAccent)
	}

	cv.Restore()
}

func drawCheckmark(cv *paint.Canvas, w, h float32, col geom.Color) {
	var p paint.Path
	p.MoveTo(w*0.22, h*0.52)
	p.LineTo(w*0.43, h*0.74)
	p.LineTo(w*0.80, h*0.28)
	cv.DrawPath(&p, paint.Paint{
		Stroke: &paint.Stroke{Width: 1.8, Color: col},
	})
}

// StableHeightBox pads its child's height by ExtraPad (e.g. one extra line of
// breathing room for hover previews) and locks that height while Locked is
// true, so hovering longer/shorter options never shifts widgets below it.
// Height only updates when !Locked (after a click/navigation) or when width changes.
type StableHeightBox struct {
	Locked   bool
	ExtraPad float32
	Child    core.Widget
}

func (StableHeightBox) Key() core.Key              { return nil }
func (s StableHeightBox) ChildWidget() core.Widget { return s.Child }

func (s StableHeightBox) CreateRenderObject() core.RenderObject {
	return &renderStableHeightBox{locked: s.Locked, extraPad: s.ExtraPad}
}

func (s StableHeightBox) UpdateRenderObject(ro core.RenderObject) {
	r := ro.(*renderStableHeightBox)
	if r.locked != s.Locked || r.extraPad != s.ExtraPad {
		r.locked = s.Locked
		r.extraPad = s.ExtraPad
		r.MarkNeedsLayout()
	}
}

type renderStableHeightBox struct {
	layout.RenderProxy
	locked   bool
	extraPad float32
	lockedH  float32
	lastMaxW float32
}

func (r *renderStableHeightBox) Layout(c layout.Constraints) geom.Size {
	ch := r.ChildAt(0)
	if ch == nil {
		return c.Constrain(geom.Size{})
	}
	childSz := core.LayoutChild(ch, c)
	diffW := c.MaxW - r.lastMaxW
	if diffW < 0 {
		diffW = -diffW
	}
	if !r.locked || r.lockedH <= 0 || r.lastMaxW == 0 || diffW > 1 {
		r.lockedH = childSz.H + r.extraPad
		r.lastMaxW = c.MaxW
	}
	return c.Constrain(geom.Size{W: childSz.W, H: r.lockedH})
}

func (r *renderStableHeightBox) Paint(cv *paint.Canvas, off geom.Offset) {
	if r.ChildAt(0) == nil {
		return
	}
	sz := r.Size()
	cv.Save()
	cv.ClipRect(geom.Rect{X: off.X, Y: off.Y, W: sz.W, H: sz.H})
	r.RenderProxy.Paint(cv, off)
	cv.Restore()
}
