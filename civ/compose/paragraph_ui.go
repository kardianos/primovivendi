package main

import (
	"fmt"
	"strings"

	"github.com/bankai-tensei/gowaku"
	"github.com/bankai-tensei/gowaku/geom"
	"github.com/bankai-tensei/gowaku/layout"
	"github.com/bankai-tensei/gowaku/paint"
	"github.com/bankai-tensei/gowaku/text"
	"github.com/bankai-tensei/gowaku/theme"
	"github.com/bankai-tensei/gowaku/widgets/basic"
	"github.com/bankai-tensei/gowaku/widgets/control"
	"github.com/bankai-tensei/gowaku/widgets/field"
	"github.com/bankai-tensei/gowaku/widgets/interact"
)

// paragraphWorkspacePane renders ViewParagraph (4. Paragraph):
//   - Top card: 5-dimension Paragraph Banded Scoreboard + StableHeightBox live preview
//   - Middle: Interactive sentence cards with integrated 3-state range checkboxes & seam strips
//   - Bottom: Clickable deterministic structural suggestions (direct editor lives in the right pane)
func (c *composeState) paragraphWorkspacePane(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	if c.s.ParaEval == nil {
		return basic.Center{Child: basic.Text{Content: "No paragraph selected.", Style: muted}}
	}
	return basic.Padding{
		Insets: geom.Insets{Left: 10, Right: 10, Top: 8, Bottom: 8},
		Child: basic.Column{Cross: layout.CrossStretch, Spacing: 8, Children: []gowaku.Widget{
			c.paragraphSummaryCard(th, body, muted),
			basic.Expanded{Child: basic.Scroll{
				Child: basic.Column{
					Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 8,
					Children: []gowaku.Widget{
						c.paragraphSentenceCards(th, body, muted),
						c.paragraphSuggestionsSection(th, muted),
					},
				},
			}},
		}},
	}
}

func (c *composeState) paragraphSummaryCard(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	cur := c.s.ParaEval
	prev, prevTag := c.s.ActiveParaFeedback()
	var prevPtr *ParagraphFeedback
	if prevTag != "" && prev != nil {
		prevPtr = prev
	}

	blk := c.s.ActiveBlock()
	heading := ""
	if blk != nil && blk.Heading != "" {
		heading = " · " + truncUI(blk.Heading, 28)
	}
	overallStr := fmt.Sprintf("Overall %.0f", cur.OverallScore)
	if prevPtr != nil {
		if d := prevPtr.OverallScore - cur.OverallScore; d >= 0.5 || d <= -0.5 {
			overallStr = fmt.Sprintf("Overall %.0f→%.0f (%+.0f)", cur.OverallScore, prevPtr.OverallScore, d)
		}
	}

	// Live preview text (hover > draft > current paragraph), height-locked on hover.
	showTexts := cur.Texts
	if prevPtr != nil && len(prevPtr.Texts) > 0 {
		showTexts = prevPtr.Texts
	}
	var spans []text.Span
	lo, hi := c.s.paraSpanBounds(len(cur.Texts))
	for i, t := range showTexts {
		if i > 0 {
			spans = append(spans, text.Span{Text: " ", Style: body})
		}
		st := text.Style{Size: szBody, Color: th.Color.Ink2}
		if prevPtr != nil {
			st = text.Style{Size: szBody, Weight: 600, Color: th.Color.Accent}
		} else if i >= lo && i <= hi {
			st = text.Style{Size: szBody, Weight: 600, Color: th.Color.Ink}
		}
		spans = append(spans, text.Span{Text: t, Style: st})
	}

	hdrChildren := []gowaku.Widget{
		basic.Text{
			Content: fmt.Sprintf("P%d%s · %d sents · %dw · Scope: %s",
				c.s.ParaPos+1, heading, len(cur.Texts), cur.TotalWords, c.s.ParaSelectionLabel()),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent, MaxLines: 1},
		},
		c.btn("Select All", control.ButtonQuiet, c.ui(c.s.SelectAllParaSentences)),
		basic.Expanded{Child: basic.SizedBox{}},
		basic.Text{
			Content: overallStr,
			Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1},
		},
	}

	return basic.Container{
		Color:   th.Color.Card,
		Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
		Radius:  6,
		Padding: geom.Insets{Left: 10, Right: 10, Top: 7, Bottom: 7},
		Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: []gowaku.Widget{
			basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: hdrChildren},
			StableHeightBox{
				Locked:   c.s.ParaHoverOptID != "",
				ExtraPad: 44,
				Child:    basic.RichText{Style: body, Spans: spans},
			},
			c.paragraphScoreboard(th, cur, prevPtr, prevTag),
		}},
	}
}

func (c *composeState) paragraphScoreboard(th *theme.Theme, cur *ParagraphFeedback, prev *ParagraphFeedback, prevTag string) gowaku.Widget {
	makeSegments := func(bands []BandRange) []GaugeSegment {
		segs := make([]GaugeSegment, 0, len(bands))
		for _, b := range bands {
			col := th.Color.Warning.WithAlpha(0.38)
			switch b.Tier {
			case BandLow:
				col = th.Color.Danger.WithAlpha(0.32)
			case BandTarget:
				col = th.Color.Success.WithAlpha(0.45)
			}
			segs = append(segs, GaugeSegment{Lo: b.Lo, Hi: b.Hi, Color: col})
		}
		return segs
	}
	badgeBg := func(tier BandTier) geom.Color {
		switch tier {
		case BandLow:
			return th.Color.Danger.WithAlpha(0.16)
		case BandTarget:
			return th.Color.Success.WithAlpha(0.18)
		default:
			return th.Color.Warning.WithAlpha(0.24)
		}
	}
	badgeInk := func(tier BandTier) geom.Color {
		switch tier {
		case BandLow:
			return th.Color.Danger
		case BandTarget:
			return th.Color.Success
		default:
			return th.Color.Ink
		}
	}

	meter := func(kind string, bs BandedScore, pbs *BandedScore) gowaku.Widget {
		scoreText := fmt.Sprintf("%.0f", bs.Value)
		hasPrev := false
		prevVal := bs.Value
		deltaText := ""
		if pbs != nil {
			hasPrev = true
			prevVal = pbs.Value
			if diff := pbs.Value - bs.Value; diff >= 0.5 || diff <= -0.5 {
				deltaText = fmt.Sprintf("→%.0f (%+.0f)", pbs.Value, diff)
			}
		}
		showBand := bs
		if pbs != nil {
			showBand = *pbs
		}
		topItems := []gowaku.Widget{
			basic.Text{Content: bs.Name, Style: text.Style{Size: szTiny, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
			basic.Text{Content: scoreText, Style: text.Style{Size: szTiny, Weight: 700, Color: badgeInk(bs.Tier), MaxLines: 1}},
		}
		if deltaText != "" {
			topItems = append(topItems, basic.Text{Content: deltaText, Style: text.Style{Size: szTiny, Weight: 700, Color: th.Color.Accent, MaxLines: 1}})
		}
		topItems = append(topItems,
			basic.Expanded{Child: basic.SizedBox{}},
			basic.Container{
				Color:   badgeBg(showBand.Tier),
				Radius:  3,
				Padding: geom.Insets{Left: 4, Right: 4, Top: 1, Bottom: 1},
				Child:   basic.Text{Content: showBand.BandLabel, Style: text.Style{Size: szTiny, Weight: 600, Color: badgeInk(showBand.Tier), MaxLines: 1}},
			},
		)

		borderCol := th.Color.Hair
		borderW := float32(1)
		bgCol := th.Color.Sidebar.WithAlpha(0.6)
		if c.s.DetailActive == kind {
			borderCol = th.Color.Accent
			borderW = 1.5
			bgCol = th.Color.AccentTint.WithAlpha(0.55)
		}

		detail := fmt.Sprintf("[%s] %s", bs.TargetLabel, showBand.Summary)
		return basic.Expanded{Child: interact.Semantics{
			Label: bs.Name + " paragraph score card",
			Child: interact.GestureDetector{
				OnTap: c.ui(func() { c.s.ToggleDetail(kind) }),
				Child: basic.Container{
					Color:   bgCol,
					Border:  paint.Stroke{Width: borderW, Color: borderCol},
					Radius:  4,
					Padding: geom.Insets{Left: 5, Right: 5, Top: 3, Bottom: 3},
					Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
						basic.Row{Spacing: 3, Cross: layout.CrossCenter, Children: topItems},
						BandGauge{
							Height:       10,
							Min:          0,
							Max:          100,
							Value:        bs.Value,
							HasPreview:   hasPrev,
							PreviewValue: prevVal,
							Segments:     makeSegments(bs.Bands),
							MarkerColor:  th.Color.Ink,
							PreviewColor: th.Color.Accent,
							BorderColor:  th.Color.Hair,
						},
						basic.Text{Content: detail, Style: text.Style{Size: szTiny, Color: th.Color.Ink2, MaxLines: 1}},
					}},
				},
			},
		}}
	}

	var pFlow, pRhy, pEco, pGrd, pMech *BandedScore
	if prev != nil {
		pFlow = &prev.Flow
		pRhy = &prev.Rhythm
		pEco = &prev.Economy
		pGrd = &prev.Grounding
		pMech = &prev.Mechanics
	}
	row := basic.Row{Spacing: 5, Cross: layout.CrossStart, Children: []gowaku.Widget{
		meter("para_flow", cur.Flow, pFlow),
		meter("para_rhythm", cur.Rhythm, pRhy),
		meter("para_economy", cur.Economy, pEco),
		meter("para_grounding", cur.Grounding, pGrd),
		meter("para_mechanics", cur.Mechanics, pMech),
	}}
	// Always render this 1-line subtitle so toggling hover preview NEVER adds or
	// removes a row (strictly 0px height jump on hover).
	subText := "Click any card for breakdown · hover a suggestion or edit on right for live deltas"
	subCol := th.Color.Ink2
	if prevTag != "" {
		subText = "Live " + prevTag + " deltas shown on gauges (click any card for breakdown):"
		subCol = th.Color.Accent
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
		basic.Text{Content: subText, Style: text.Style{Size: szTiny, Weight: 600, Color: subCol, MaxLines: 1}},
		row,
	}}
}

func (c *composeState) paragraphSentenceCards(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	cur := c.s.ParaEval
	if cur == nil || len(cur.Sentences) == 0 {
		return basic.SizedBox{}
	}
	n := len(cur.Sentences)
	lo, hi := c.s.paraSpanBounds(n)

	var items []gowaku.Widget
	items = append(items, basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Text{
			Content: "Paragraph Sentences (click card to focus 1 · click checkbox to select range)",
			Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1},
		},
		basic.Expanded{Child: basic.SizedBox{}},
		basic.Text{Content: fmt.Sprintf("Scope: %s", c.s.ParaSelectionLabel()), Style: text.Style{Size: szTiny, Weight: 600, Color: th.Color.Accent, MaxLines: 1}},
	}})

	for i, ss := range cur.Sentences {
		idx := i
		inSpan := i >= lo && i <= hi
		isMulti := hi > lo

		// 3-state integrated checkbox matching Word Lattice semantics.
		var cbState CheckState
		if inSpan {
			if isMulti {
				cbState = CheckFull
			} else {
				cbState = CheckPartial
			}
		}

		bg := th.Color.Card
		borderCol := th.Color.Hair
		borderW := float32(1)
		if inSpan {
			if isMulti {
				bg = th.Color.AccentTint.WithAlpha(0.55)
				borderCol = th.Color.Accent
				borderW = 1.5
			} else {
				bg = th.Color.Sidebar
				borderCol = th.Color.Ink2.WithAlpha(0.7)
				borderW = 1.5
			}
		}

		// Compact metric pills for this sentence.
		concStr := ""
		if ss.Concreteness > 0 {
			concStr = fmt.Sprintf(" · Conc %.1f", ss.Concreteness)
		}
		endStr := " · stressed end"
		endCol := th.Color.Success
		if !ss.EndStress && ss.Words >= 4 {
			endStr = " · soft end"
			endCol = th.Color.Warning
		}
		var flags []string
		if ss.SpellIssues > 0 {
			flags = append(flags, fmt.Sprintf("%d spell", ss.SpellIssues))
		}
		if ss.GramIssues > 0 {
			flags = append(flags, fmt.Sprintf("%d gram", ss.GramIssues))
		}
		if ss.RareWords > 0 {
			flags = append(flags, fmt.Sprintf("%d rare", ss.RareWords))
		}
		flagText := ""
		if len(flags) > 0 {
			flagText = " · " + strings.Join(flags, ", ")
		}
		sLabel := fmt.Sprintf("S%d", i+1)
		if i == n-1 {
			sLabel += "★"
		}

		cbWidget := interact.Semantics{
			Label: fmt.Sprintf("Select sentence S%d range checkbox", i+1),
			Child: interact.GestureDetector{
				OnTap: c.ui(func() { c.s.ToggleParaSentenceCheckbox(idx) }),
				Child: basic.Padding{
					Insets: geom.Insets{Right: 4, Top: 2, Bottom: 2},
					Child: PhraseCheckbox{
						Size:        14,
						State:       cbState,
						FieldColor:  th.Color.Card,
						BorderColor: th.Color.Ink2.WithAlpha(0.65),
						GrayColor:   th.Color.Ink2,
						AccentColor: th.Color.Accent,
						OnAccent:    th.Color.Card,
					},
				},
			},
		}

		bodyArea := basic.Expanded{Child: interact.GestureDetector{
			OnTap: c.ui(func() { c.s.SelectParaSentence(idx) }),
			Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
				basic.Row{Spacing: 5, Cross: layout.CrossCenter, Children: []gowaku.Widget{
					basic.Text{Content: sLabel, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent, MaxLines: 1}},
					basic.Text{
						Content: fmt.Sprintf("%dw · Lin %.0f%s", ss.Words, ss.LinearScore, concStr),
						Style:   text.Style{Size: szTiny, Color: th.Color.Ink2, MaxLines: 1},
					},
					basic.Text{Content: endStr, Style: text.Style{Size: szTiny, Weight: 600, Color: endCol, MaxLines: 1}},
					basic.Text{Content: flagText, Style: text.Style{Size: szTiny, Weight: 600, Color: th.Color.Danger, MaxLines: 1}},
					basic.Expanded{Child: basic.SizedBox{}},
					basic.Text{Content: ss.Status, Style: text.Style{Size: szTiny, Color: th.Color.Ink2, MaxLines: 1}},
				}},
				basic.Text{Content: ss.Text, Style: text.Style{Size: szBody, Color: th.Color.Ink}},
			}},
		}}

		card := basic.Container{
			Color:   bg,
			Border:  paint.Stroke{Width: borderW, Color: borderCol},
			Radius:  5,
			Padding: geom.Insets{Left: 8, Right: 8, Top: 5, Bottom: 5},
			Child: basic.Row{Spacing: 6, Cross: layout.CrossStart, Children: []gowaku.Widget{
				cbWidget,
				bodyArea,
				c.btn("Lattice →", control.ButtonQuiet, c.ui(func() { c.s.ZoomToSentenceLattice(idx) })),
			}},
		}
		items = append(items, card)

		// Render inter-sentence seam strip between Si and Si+1.
		if i < len(cur.Links) {
			lnk := cur.Links[i]
			lCol := th.Color.Success
			prefix := "↓"
			if lnk.TreadWater || lnk.Weak {
				lCol = th.Color.Danger
				prefix = "⚠"
			} else if len(lnk.SharedLemmas) == 0 {
				lCol = th.Color.Ink2
			}
			simStr := ""
			if lnk.SemanticSim >= 0 {
				simStr = fmt.Sprintf(" · sem %.2f", lnk.SemanticSim)
			}
			items = append(items, basic.Padding{
				Insets: geom.Insets{Left: 26},
				Child: basic.Text{
					Content: fmt.Sprintf("%s S%d→S%d: %s%s", prefix, lnk.FromIdx+1, lnk.ToIdx+1, lnk.Note, simStr),
					Style:   text.Style{Size: szTiny, Weight: 600, Color: lCol, MaxLines: 1},
				},
			})
		}
	}

	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}

func (c *composeState) paragraphSuggestionsSection(th *theme.Theme, muted text.Style) gowaku.Widget {
	opts := c.s.ParaOptions
	hdr := basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Text{
			Content: fmt.Sprintf("Structural & Logical Alternatives for %s (%d) — hover to preview, click to apply", c.s.ParaSelectionLabel(), len(opts)),
			Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1},
		},
	}}

	if len(opts) == 0 {
		return basic.Container{
			Color:   th.Color.Card,
			Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
			Radius:  6,
			Padding: geom.Insets{Left: 9, Right: 9, Top: 7, Bottom: 7},
			Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: []gowaku.Widget{
				hdr,
				basic.Text{Content: "No mechanical merges/splits/echo swaps triggered for this span. Select multiple sentences, edit directly on the right, or use Regenerate.", Style: muted},
			}},
		}
	}

	kindColor := func(kind string) geom.Color {
		switch kind {
		case "merge":
			return th.Color.Accent
		case "split":
			return th.Color.Success
		case "de_echo":
			return th.Color.Warning
		case "prune":
			return th.Color.Danger
		default:
			return th.Color.Ink2
		}
	}

	var rows []gowaku.Widget
	rows = append(rows, hdr)
	for _, opt := range opts {
		opt := opt
		hovered := c.s.ParaHoverOptID == opt.ID
		bg := th.Color.Sidebar.WithAlpha(0.7)
		bCol := th.Color.Hair
		if hovered {
			bg = th.Color.AccentTint
			bCol = th.Color.Accent
		}
		deltaCol := th.Color.Ink2
		if opt.ScoreDelta >= 0.5 {
			deltaCol = th.Color.Success
		} else if opt.ScoreDelta <= -0.5 {
			deltaCol = th.Color.Danger
		}
		deltaLbl := fmt.Sprintf("%+.1f", opt.ScoreDelta)
		tag := strings.ToUpper(strings.ReplaceAll(opt.Kind, "_", "-"))

		rows = append(rows, interact.MouseRegion{
			OnEnter: c.ui(func() { c.s.HoverParaOption(opt.ID) }),
			OnExit:  c.ui(c.s.ClearParaHover),
			Child: interact.GestureDetector{
				OnTap: c.ui(func() { c.s.ApplyParaOption(opt.ID) }),
				Child: basic.Container{
					Color:   bg,
					Border:  paint.Stroke{Width: 1, Color: bCol},
					Radius:  5,
					Padding: geom.Insets{Left: 8, Right: 8, Top: 5, Bottom: 5},
					Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
						basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: []gowaku.Widget{
							basic.Container{
								Color:   kindColor(opt.Kind).WithAlpha(0.18),
								Radius:  3,
								Padding: geom.Insets{Left: 4, Right: 4, Top: 1, Bottom: 1},
								Child:   basic.Text{Content: tag, Style: text.Style{Size: szTiny, Weight: 700, Color: kindColor(opt.Kind), MaxLines: 1}},
							},
							basic.Text{Content: opt.Label, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
							basic.Expanded{Child: basic.SizedBox{}},
							basic.Text{Content: deltaLbl, Style: text.Style{Size: szSmall, Weight: 700, Color: deltaCol, MaxLines: 1}},
						}},
						basic.Text{Content: opt.Rationale, Style: text.Style{Size: szTiny, Color: th.Color.Ink2}},
						basic.Text{Content: truncUI(opt.PreviewText, 160), Style: text.Style{Size: szSmall, Color: th.Color.Ink}},
					}},
				},
			},
		})
	}

	return basic.Container{
		Color:   th.Color.Card,
		Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
		Radius:  6,
		Padding: geom.Insets{Left: 9, Right: 9, Top: 7, Bottom: 7},
		Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: rows},
	}
}

func (c *composeState) paragraphDirectEditorSection(th *theme.Theme, muted text.Style, compact bool) gowaku.Widget {
	cur := c.s.ParaEval
	statusInfo := fmt.Sprintf("Scope %s · live gauges", c.s.ParaSelectionLabel())
	statusCol := th.Color.Ink2
	if c.s.ParaDraftDirty && c.s.ParaDraftEval != nil && cur != nil {
		d := c.s.ParaDraftEval.OverallScore - cur.OverallScore
		statusInfo = fmt.Sprintf("%d→%d sents · %d→%dw · %.0f→%.0f (%+.1f)",
			len(cur.Texts), len(c.s.ParaDraftEval.Texts),
			cur.TotalWords, c.s.ParaDraftEval.TotalWords,
			cur.OverallScore, c.s.ParaDraftEval.OverallScore, d)
		if d >= 0.5 {
			statusCol = th.Color.Success
		} else if d <= -0.5 {
			statusCol = th.Color.Danger
		} else {
			statusCol = th.Color.Accent
		}
	}

	minLines, maxLines := 4, 8
	if compact {
		minLines, maxLines = 3, 5
	}

	children := []gowaku.Widget{
		basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Text{Content: "Direct Multi-Sentence Editor", Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
			basic.Expanded{Child: basic.SizedBox{}},
			basic.Text{Content: statusInfo, Style: text.Style{Size: szTiny, Weight: 600, Color: statusCol, MaxLines: 1}},
		}},
		field.Input{
			Label:     "Multi-sentence paragraph draft",
			HideLabel: true,
			Multiline: true,
			MinLines:  minLines,
			MaxLines:  maxLines,
			Value:     c.s.ParaDraft,
			OnChange: func(v string) {
				if v != c.s.ParaDraft {
					c.SetState(func() { c.s.UpdateParaDraft(v) })
				}
			},
			OnFocus: func(focused bool) {
				if focused != c.s.ParaDraftFocus {
					c.SetState(func() { c.s.ParaDraftFocus = focused })
				}
			},
		},
		basic.Wrap{Spacing: 4, RunSpacing: 4, Children: []gowaku.Widget{
			c.btn("Apply Paragraph Edit (Ctrl+Enter)", control.ButtonPrimary, c.ui(c.s.ApplyParaDraft)),
			c.btn("Reset Draft", control.ButtonQuiet, c.ui(c.s.ResetParaDraft)),
		}},
	}
	if !compact {
		children = append(children, basic.Text{Content: "Split or merge freely with periods — sentence IDs update automatically.", Style: muted})
	}

	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: children}
}

// paragraphRightPane renders the right-pane controls & unified Details drawer when in ViewParagraph.
func (c *composeState) paragraphRightPane(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	cur, _ := c.s.ActiveParaFeedback()
	if cur == nil {
		cur = c.s.ParaEval
	}

	pillStyle := func(kind string, alert bool) control.ButtonStyle {
		if c.s.DetailActive == kind {
			return control.ButtonPrimary
		}
		if c.s.HasDetailTab(kind) {
			return control.ButtonNormal
		}
		if alert {
			return control.ButtonDanger
		}
		return control.ButtonQuiet
	}

	echoAlert := cur != nil && len(cur.Echoes) > 0
	mechAlert := cur != nil && len(cur.MechanicsNotes) > 0

	detailLaunchers := basic.Wrap{Spacing: 4, RunSpacing: 3, Children: []gowaku.Widget{
		c.btn("Regenerate (G)", pillStyle("regenerate", false), c.ui(c.s.ToggleRegenerate)),
		c.btn("Flow", pillStyle("para_flow", cur != nil && cur.Flow.Tier == BandLow), c.ui(func() { c.s.ToggleDetail("para_flow") })),
		c.btn("Rhythm", pillStyle("para_rhythm", cur != nil && cur.Rhythm.Tier == BandLow), c.ui(func() { c.s.ToggleDetail("para_rhythm") })),
		c.btn(fmt.Sprintf("Echoes (%d)", func() int {
			if cur != nil {
				return len(cur.Echoes)
			}
			return 0
		}()), pillStyle("para_economy", echoAlert), c.ui(func() { c.s.ToggleDetail("para_economy") })),
		c.btn("Grounding", pillStyle("para_grounding", cur != nil && cur.Grounding.Tier == BandLow), c.ui(func() { c.s.ToggleDetail("para_grounding") })),
		c.btn("Mechanics", pillStyle("para_mechanics", mechAlert), c.ui(func() { c.s.ToggleDetail("para_mechanics") })),
		c.btn("Define (D)", pillStyle("definitions", false), c.ui(c.s.ToggleDefOpen)),
	}}

	actionBtns := []gowaku.Widget{
		c.btn("Accept Paragraph & Next (Shift+A)", control.ButtonPrimary, c.ui(c.s.AcceptParagraph)),
	}
	if c.s.CanUndoParagraphEdit() {
		actionBtns = append(actionBtns, c.btn("Undo Para Edit", control.ButtonDanger, c.ui(c.s.UndoParagraphEdit)))
	}

	controls := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Paragraph Mode · P%d/%d", c.s.ParaPos+1, len(c.s.ProseBlocks)), Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
		basic.Wrap{Spacing: 4, RunSpacing: 4, Children: actionBtns},
		basic.Row{Spacing: 4, Children: []gowaku.Widget{
			c.btn("Prev Para (P)", control.ButtonQuiet, c.ui(c.s.PrevParagraph)),
			c.btn("Next Para (N)", control.ButtonQuiet, c.ui(c.s.NextParagraph)),
			c.btn(fmt.Sprintf("Zoom S%d → Lattice (1)", c.s.SentIdx+1), control.ButtonNormal, c.ui(func() { c.s.ZoomToSentenceLattice(c.s.SentIdx) })),
		}},
		c.paragraphDirectEditorSection(th, muted, c.s.DetailActive != ""),
		detailLaunchers,
	}

	if c.s.DetailActive != "" {
		return basic.Padding{
			Insets: geom.Insets{Left: 8, Right: 10, Top: 8, Bottom: 8},
			Child: basic.Column{Cross: layout.CrossStretch, Spacing: 8, Children: []gowaku.Widget{
				basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: controls},
				basic.Expanded{Child: c.unifiedDetailsPanel(th, body, muted)},
			}},
		}
	}

	// Quick paragraph snapshot notes when no detail tab is expanded.
	if cur != nil {
		if cur.PrevNote != "" {
			controls = append(controls, basic.Text{Content: "↑ From prev para: " + cur.PrevNote, Style: muted})
		}
		if cur.NextNote != "" {
			controls = append(controls, basic.Text{Content: "↓ Into next para: " + cur.NextNote, Style: muted})
		}
		if len(cur.Echoes) > 0 {
			controls = append(controls, basic.Text{Content: "Echoes detected:", Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Warning}})
			for _, ec := range cur.Echoes[:min(4, len(cur.Echoes))] {
				var locs []string
				for _, si := range ec.SentIdxs {
					locs = append(locs, fmt.Sprintf("S%d", si+1))
				}
				controls = append(controls, basic.Text{
					Content: fmt.Sprintf("• %q ×%d (%s)", ec.Lemma, ec.Count, strings.Join(locs, ", ")),
					Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
				})
			}
		}
	}
	controls = append(controls, basic.Text{
		Content: "Click any paragraph score card above (Flow, Rhythm, Economy, Grounding, Mechanics) for its full breakdown.",
		Style:   muted,
	})

	return basic.Padding{
		Insets: geom.Insets{Left: 8, Right: 10, Top: 8, Bottom: 8},
		Child: basic.Scroll{Child: basic.Column{
			Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 7,
			Children: controls,
		}},
	}
}

// --- Paragraph Detail Views inside Unified Right-Pane Details Drawer ---

func (c *composeState) paraDetailFeedback() *ParagraphFeedback {
	fb, _ := c.s.ActiveParaFeedback()
	if fb != nil {
		return fb
	}
	return c.s.ParaEval
}

func (c *composeState) paraFlowDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.paraDetailFeedback()
	if fb == nil {
		return basic.Text{Content: "No paragraph data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Flow & Seams %.0f/100 (%s · target %s)", fb.Flow.Value, fb.Flow.BandLabel, fb.Flow.TargetLabel),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if fb.PrevNote != "" {
		items = append(items, basic.Text{Content: fmt.Sprintf("Previous paragraph boundary: %s (overlap %.0f%%)", fb.PrevNote, fb.PrevHandoff*100), Style: muted})
	}
	for _, lnk := range fb.Links {
		lnk := lnk
		col := th.Color.Success
		if lnk.Weak || lnk.TreadWater {
			col = th.Color.Danger
		}
		simStr := ""
		if lnk.SemanticSim >= 0 {
			simStr = fmt.Sprintf(" · cosine %.2f", lnk.SemanticSim)
		}
		items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: basic.Text{
				Content: fmt.Sprintf("S%d → S%d: %s%s", lnk.FromIdx+1, lnk.ToIdx+1, lnk.Note, simStr),
				Style:   text.Style{Size: szSmall, Color: col},
			}},
			c.btn(fmt.Sprintf("Lattice S%d", lnk.ToIdx+1), control.ButtonQuiet, c.ui(func() { c.s.ZoomToSentenceLattice(lnk.ToIdx) })),
		}})
	}
	if fb.NextNote != "" {
		items = append(items, basic.Text{Content: fmt.Sprintf("Next paragraph boundary: %s (overlap %.0f%%)", fb.NextNote, fb.NextHandoff*100), Style: muted})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}
}

func (c *composeState) paraRhythmDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.paraDetailFeedback()
	if fb == nil {
		return basic.Text{Content: "No paragraph data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Rhythm Arc %.0f/100 (%s · %s)", fb.Rhythm.Value, fb.Rhythm.BandLabel, fb.Rhythm.Summary),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	for _, note := range fb.Rhythm.Notes {
		items = append(items, basic.Text{Content: "• " + note, Style: text.Style{Size: szSmall, Color: th.Color.Warning}})
	}
	for _, ss := range fb.Sentences {
		idx := ss.Index
		endLbl := "stressed"
		if !ss.EndStress {
			endLbl = "soft"
		}
		items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: basic.Text{
				Content: fmt.Sprintf("S%d: %dw · %s · Lin %.0f · %s end", idx+1, ss.Words, ss.Spine, ss.LinearScore, endLbl),
				Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
			}},
			c.btn("Lattice", control.ButtonQuiet, c.ui(func() { c.s.ZoomToSentenceLattice(idx) })),
		}})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}
}

func (c *composeState) paraEconomyDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.paraDetailFeedback()
	if fb == nil {
		return basic.Text{Content: "No paragraph data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Echo & Economy %.0f/100 (%s · %d words)", fb.Economy.Value, fb.Economy.BandLabel, fb.TotalWords),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if len(fb.Echoes) == 0 && len(fb.Economy.Notes) == 0 {
		items = append(items, basic.Text{Content: "No close cross-sentence or within-sentence echoes detected.", Style: text.Style{Size: szSmall, Color: th.Color.Success}})
		return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}
	}
	for _, ec := range fb.Echoes {
		var locs []string
		for _, si := range ec.SentIdxs {
			locs = append(locs, fmt.Sprintf("S%d", si+1))
		}
		firstIdx := 0
		if len(ec.SentIdxs) > 0 {
			firstIdx = ec.SentIdxs[len(ec.SentIdxs)-1]
		}
		items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: basic.Text{
				Content: fmt.Sprintf("• %q ×%d in %s (%s)", ec.Lemma, ec.Count, strings.Join(locs, ", "), strings.Join(ec.Words, "/")),
				Style:   text.Style{Size: szSmall, Color: th.Color.Warning},
			}},
			c.btn("Lattice", control.ButtonQuiet, c.ui(func() { c.s.ZoomToSentenceLattice(firstIdx) })),
		}})
	}
	for _, n := range fb.Economy.Notes {
		items = append(items, basic.Text{Content: "Note: " + n, Style: muted})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}
}

func (c *composeState) paraGroundingDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.paraDetailFeedback()
	if fb == nil {
		return basic.Text{Content: "No paragraph data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Concrete / Abstract Arc %.0f/100 (%s · avg %.2f/5)", fb.Grounding.Value, fb.ConcreteArc, fb.AvgConcreteness),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	for _, n := range fb.Grounding.Notes {
		items = append(items, basic.Text{Content: "• " + n, Style: text.Style{Size: szSmall, Color: th.Color.Accent}})
	}
	for _, ss := range fb.Sentences {
		idx := ss.Index
		lbl := "unrated"
		if ss.Concreteness > 0 {
			tag := "balanced"
			if ss.Concreteness >= 3.55 {
				tag = "concrete"
			} else if ss.Concreteness < 2.85 {
				tag = "abstract"
			}
			lbl = fmt.Sprintf("%.2f/5 (%s)", ss.Concreteness, tag)
		}
		items = append(items, basic.Text{
			Content: fmt.Sprintf("S%d: %s — %s", idx+1, lbl, truncUI(ss.Text, 55)),
			Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
		})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}
}

func (c *composeState) paraMechanicsDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.paraDetailFeedback()
	if fb == nil {
		return basic.Text{Content: "No paragraph data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Mechanics Rollup %.0f/100 (%s)", fb.Mechanics.Value, fb.Mechanics.Summary),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if len(fb.MechanicsNotes) == 0 {
		items = append(items, basic.Text{Content: "Zero spelling, grammar, or rare-word issues across this paragraph.", Style: text.Style{Size: szSmall, Color: th.Color.Success}})
		return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}
	}
	for _, note := range fb.MechanicsNotes {
		items = append(items, basic.Text{Content: "• " + note, Style: text.Style{Size: szSmall, Color: th.Color.Danger}})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}
