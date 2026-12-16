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

func detailTabLabel(kind string) string {
	switch kind {
	case "spelling":
		return "Spelling"
	case "grammar":
		return "Grammar"
	case "linear":
		return "Linear"
	case "ngram":
		return "N-gram"
	case "structure":
		return "Structure"
	case "definitions":
		return "Definitions"
	case "regenerate":
		return "Regenerate"
	case "diagnostics":
		return "Diagnostics"
	case "seams":
		return "Seams"
	case "para_flow":
		return "Flow"
	case "para_rhythm":
		return "Rhythm"
	case "para_economy":
		return "Economy"
	case "para_grounding":
		return "Grounding"
	case "para_mechanics":
		return "Mechanics"
	case "chap_flow":
		return "Ch. Flow"
	case "chap_pacing":
		return "Ch. Pacing"
	case "chap_redundancy":
		return "Redundancy"
	case "chap_grounding":
		return "Ch. Grounding"
	case "chap_mechanics":
		return "Ch. Mechanics"
	case "chap_preview":
		return "Preview"
	default:
		return kind
	}
}

// unifiedDetailsPanel renders the shared right-pane Details drawer that hosts
// all score breakdowns (Spelling, Grammar, Linear, N-gram, Structure),
// inline WordNet + OED Definitions, Sentence Diagnostics, and Paragraph Seams.
// Multiple detail views can remain open as switchable nested tabs and close
// individually or uniformly via × / Esc.
func (c *composeState) unifiedDetailsPanel(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	// Build switchable tab chips for all open detail views.
	var tabChips []gowaku.Widget
	for _, kind := range c.s.DetailTabs {
		kind := kind
		st := control.ButtonQuiet
		if kind == c.s.DetailActive {
			st = control.ButtonPrimary
		}
		tabChips = append(tabChips, c.btn(detailTabLabel(kind), st, c.ui(func() { c.s.OpenDetail(kind) })))
	}

	expLbl := "⤢"
	if c.s.DetailExpanded {
		expLbl = "⤡"
	}

	hdrRight := []gowaku.Widget{}
	if len(c.s.DetailTabs) > 1 {
		active := c.s.DetailActive
		hdrRight = append(hdrRight, c.btn("Close tab", control.ButtonQuiet, c.ui(func() { c.s.CloseDetailTab(active) })))
	}
	hdrRight = append(hdrRight,
		c.btn(expLbl, control.ButtonQuiet, c.ui(func() { c.s.DetailExpanded = !c.s.DetailExpanded })),
		c.btn("×", control.ButtonQuiet, c.ui(c.s.CloseAllDetails)),
	)

	headerRow := basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: append(
		[]gowaku.Widget{
			basic.Text{Content: detailTabLabel(c.s.DetailActive), Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent, MaxLines: 1}},
			basic.Expanded{Child: basic.SizedBox{}},
		},
		hdrRight...,
	)}

	var content gowaku.Widget
	switch c.s.DetailActive {
	case "spelling":
		content = c.spellingDetailView(th, muted)
	case "grammar":
		content = c.grammarDetailView(th, muted)
	case "linear":
		content = c.linearDetailView(th, muted)
	case "ngram":
		content = c.ngramDetailView(th, muted)
	case "structure":
		content = c.structureDetailView(th, muted)
	case "definitions":
		content = c.definitionsDetailView(th, body, muted)
	case "regenerate":
		content = c.regenerateDetailView(th, body, muted)
	case "seams":
		content = c.seamsDetailView(th, muted)
	case "para_flow":
		content = basic.Scroll{Child: c.paraFlowDetailView(th, muted)}
	case "para_rhythm":
		content = basic.Scroll{Child: c.paraRhythmDetailView(th, muted)}
	case "para_economy":
		content = basic.Scroll{Child: c.paraEconomyDetailView(th, muted)}
	case "para_grounding":
		content = basic.Scroll{Child: c.paraGroundingDetailView(th, muted)}
	case "para_mechanics":
		content = basic.Scroll{Child: c.paraMechanicsDetailView(th, muted)}
	case "chap_flow":
		content = basic.Scroll{Child: c.chapFlowDetailView(th, muted)}
	case "chap_pacing":
		content = basic.Scroll{Child: c.chapPacingDetailView(th, muted)}
	case "chap_redundancy":
		content = basic.Scroll{Child: c.chapRedundancyDetailView(th, muted)}
	case "chap_grounding":
		content = basic.Scroll{Child: c.chapGroundingDetailView(th, muted)}
	case "chap_mechanics":
		content = basic.Scroll{Child: c.chapMechanicsDetailView(th, muted)}
	case "chap_preview":
		content = c.chapterFullPreviewDetailView(th, body, muted)
	default:
		content = c.diagnosticsDetailView(th, muted)
	}

	rows := []gowaku.Widget{headerRow}
	if len(tabChips) > 1 {
		rows = append(rows, basic.Wrap{Spacing: 4, RunSpacing: 3, Children: tabChips})
	}
	rows = append(rows, basic.Expanded{Child: content})

	return basic.Container{
		Color:   th.Color.Card,
		Border:  paint.Stroke{Width: 1, Color: th.Color.Accent},
		Radius:  6,
		Padding: geom.Insets{Left: 8, Right: 8, Top: 6, Bottom: 6},
		Child:   basic.Column{Cross: layout.CrossStretch, Spacing: 6, Children: rows},
	}
}

func (c *composeState) detailFeedback() SentenceFeedback {
	fb := c.s.Plan.Feedback
	if prev, tag := c.s.ActivePreviewFeedback(); prev != nil && tag == "draft" {
		return *prev
	}
	return fb
}

func (c *composeState) detailScoreHeader(th *theme.Theme, muted text.Style, bs BandedScore) gowaku.Widget {
	var bandParts []string
	for _, b := range bs.Bands {
		bandParts = append(bandParts, fmt.Sprintf("%.0f–%.0f %s", b.Lo, b.Hi, b.Label))
	}
	return basic.Container{
		Color:   th.Color.Sidebar,
		Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
		Radius:  4,
		Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
		Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
			basic.Text{
				Content: fmt.Sprintf("%s: %.0f / 100 (%s · target %s)", bs.Name, bs.Value, bs.BandLabel, bs.TargetLabel),
				Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink},
			},
			basic.Text{
				Content: "Bands: " + strings.Join(bandParts, "  |  "),
				Style:   text.Style{Size: szTiny, Color: th.Color.Ink2},
			},
		}},
	}
}

func (c *composeState) spellingDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.detailFeedback()
	items := []gowaku.Widget{
		c.detailScoreHeader(th, muted, fb.Spelling),
	}
	if len(fb.SpellRep.Issues) == 0 {
		items = append(items, basic.Text{Content: "No spelling or UK→US house-style issues in this sentence.", Style: muted})
	} else {
		_, prevTag := c.s.ActivePreviewFeedback()
		isDraft := prevTag == "draft"
		for _, iss := range fb.SpellRep.Issues {
			iss := iss
			kindLbl := "Typo"
			bg := th.Color.Danger.WithAlpha(0.10)
			if iss.Kind == "british" {
				kindLbl = "UK→US"
				bg = th.Color.Warning.WithAlpha(0.16)
			}
			var actBtns []gowaku.Widget
			for _, sug := range iss.Suggestions {
				sug := sug
				lbl := fmt.Sprintf("Use %s", sug)
				actBtns = append(actBtns, c.btn(lbl, control.ButtonNormal, c.ui(func() {
					if isDraft {
						c.s.FixDraftSpelling(iss.Word, sug)
					} else {
						c.s.FixSpelling(iss.Word, sug)
					}
				})))
			}
			if iss.Kind == "typo" {
				wCopy := iss.Word
				actBtns = append(actBtns, c.btn("Ignore", control.ButtonQuiet, c.ui(func() {
					c.s.IgnoreSpellingWord(wCopy)
				})))
			}
			actBtns = append(actBtns, c.btn("Define", control.ButtonQuiet, c.ui(func() {
				c.s.DefineWord(iss.Word, "", "")
			})))

			cardRows := []gowaku.Widget{
				basic.Text{Content: fmt.Sprintf("[%s] %s", kindLbl, iss.Message), Style: text.Style{Size: szSmall, Weight: 600, Color: th.Color.Ink}},
				basic.Wrap{Spacing: 4, RunSpacing: 3, Children: actBtns},
			}
			items = append(items, basic.Container{
				Color:   bg,
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: cardRows},
			})
		}
	}
	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: items}}
}

func (c *composeState) grammarDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.detailFeedback()
	items := []gowaku.Widget{
		c.detailScoreHeader(th, muted, fb.Grammar),
	}
	if len(fb.GramRep.Issues) == 0 {
		items = append(items, basic.Text{Content: "No grammar or mechanics issues detected.", Style: muted})
	} else {
		for _, iss := range fb.GramRep.Issues {
			iss := iss
			bg := th.Color.Warning.WithAlpha(0.14)
			sevTag := "Watch"
			if iss.Severity == "fix" {
				bg = th.Color.Danger.WithAlpha(0.10)
				sevTag = "Fix"
			}
			rows := []gowaku.Widget{
				basic.Text{
					Content: fmt.Sprintf("[%s · %s] %s", sevTag, iss.Kind, iss.Message),
					Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
				},
			}
			if iss.FixFrom != "" && iss.FixTo != "" {
				from, to := iss.FixFrom, iss.FixTo
				rows = append(rows, basic.Row{Spacing: 4, Children: []gowaku.Widget{
					c.btn(fmt.Sprintf("Fix %s → %s", from, to), control.ButtonPrimary, c.ui(func() {
						c.s.FixGrammar(from, to)
					})),
				}})
			}
			items = append(items, basic.Container{
				Color:   bg,
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: rows},
			})
		}
	}
	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: items}}
}

func (c *composeState) linearDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.detailFeedback()
	m := fb.LinMet
	tr := c.s.Plan.ActiveTree
	mainVerb := "—"
	subjSpan := "—"
	if tr != nil && tr.N() > 0 {
		if mv := tr.MainVerb(); mv > 0 && mv <= tr.N() {
			mainVerb = fmt.Sprintf("%q (tok %d)", tr.Toks[mv].Word, mv)
		}
		if sj := tr.Subject(); sj > 0 && sj <= tr.N() {
			subjSpan = fmt.Sprintf("%q (%d words)", truncUI(tr.Surface(tr.Lo[sj], tr.Hi[sj]), 28), m.SubjLen)
		}
	}
	items := []gowaku.Widget{
		c.detailScoreHeader(th, muted, fb.Linear),
		basic.Container{
			Color:   th.Color.Sidebar,
			Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
			Radius:  4,
			Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
			Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
				basic.Text{Content: fmt.Sprintf("Main verb: %s · Pre-verb words: %d (target ≤ 10)", mainVerb, m.PreVerb), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				basic.Text{Content: fmt.Sprintf("Subject: %s (target ≤ 8)", subjSpan), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				basic.Text{Content: fmt.Sprintf("MDD: %.2f (target ≤ 2.8) · Depth: %d · Words: %d · Voice: %s", m.MDD, m.Depth, m.Words, m.Voice), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				basic.Text{Content: fmt.Sprintf("Rule 10 penalty total: %.2f · Spine: %s", m.Penalty, m.Spine), Style: text.Style{Size: szTiny, Color: th.Color.Ink2}},
			}},
		},
	}
	if len(m.Findings) == 0 {
		items = append(items, basic.Text{Content: "No Rule 10 linearity findings — crisp left-to-right flow.", Style: muted})
	} else {
		for _, f := range m.Findings {
			items = append(items, basic.Container{
				Color:   th.Color.Warning.WithAlpha(0.14),
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 4, Bottom: 4},
				Child:   basic.Text{Content: fmt.Sprintf("[Rule 10.%d · -%.1f] %s: %s", f.Part, f.Weight, f.Kind, f.Note), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
			})
		}
	}
	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: items}}
}

func (c *composeState) ngramDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.detailFeedback()
	det := c.s.Engine.Ngram.Detail(fb.Text)
	items := []gowaku.Widget{
		c.detailScoreHeader(th, muted, fb.Ngram),
		basic.Container{
			Color:   th.Color.Sidebar,
			Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
			Radius:  4,
			Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
			Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
				basic.Text{
					Content: fmt.Sprintf("Mean log10 freq: %.2f · Collocation log2P: %.2f · Rare words (<0.25/M): %d",
						det.Score.MeanLogFreq, det.Score.CollocScore, det.Score.RareWords),
					Style: text.Style{Size: szTiny, Color: th.Color.Ink},
				},
			}},
		},
	}

	// Rare 1850-1950 words with 1-click Select in Lattice & nested Define!
	items = append(items, basic.Text{Content: fmt.Sprintf("Rare 1850–1950 Words (%d):", len(det.Rare)), Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}})
	if len(det.Rare) == 0 {
		items = append(items, basic.Text{Content: "All content words are well-attested in 1850–1950 English print.", Style: muted})
	} else {
		for _, rw := range det.Rare {
			rw := rw
			items = append(items, basic.Container{
				Color:   th.Color.Danger.WithAlpha(0.10),
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 4, Bottom: 4},
				Child: basic.Row{Spacing: 5, Cross: layout.CrossCenter, Children: []gowaku.Widget{
					basic.Expanded{Child: basic.Text{
						Content: fmt.Sprintf("%s  (%.3f / million)", rw.Word, rw.Rate),
						Style:   text.Style{Size: szSmall, Weight: 600, Color: th.Color.Ink},
					}},
					c.btn("Select", control.ButtonNormal, c.ui(func() { c.s.SelectWordByText(rw.Word) })),
					c.btn("Define", control.ButtonQuiet, c.ui(func() { c.s.DefineWord(rw.Word, "", "") })),
				}},
			})
		}
	}

	// Weakest reference-corpus bigrams.
	if len(det.WeakBigrams) > 0 {
		items = append(items, basic.Text{Content: "Weakest Reference-Corpus Bigrams:", Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}})
		for _, bg := range det.WeakBigrams {
			items = append(items, basic.Text{
				Content: fmt.Sprintf("• %q  (log2 P = %.2f)", bg.Left+" "+bg.Right, bg.LogProb),
				Style:   text.Style{Size: szTiny, Color: th.Color.Ink2},
			})
		}
	}

	// Lowest-frequency content words in sentence (including non-rare ones for context).
	if len(det.Words) > 0 {
		items = append(items, basic.Text{Content: "Lowest-Frequency Content Words (1850–1950):", Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}})
		limit := min(8, len(det.Words))
		for _, ws := range det.Words[:limit] {
			ws := ws
			tag := ""
			if ws.Rare {
				tag = " [RARE]"
			}
			items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
				basic.Expanded{Child: basic.Text{
					Content: fmt.Sprintf("%-14s %.2f / M%s", ws.Word, ws.Rate, tag),
					Style:   text.Style{Size: szTiny, Color: th.Color.Ink2},
				}},
				c.btn("Define", control.ButtonQuiet, c.ui(func() { c.s.DefineWord(ws.Word, "", "") })),
			}})
		}
	}

	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: items}}
}

func (c *composeState) structureDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.detailFeedback()
	sm := fb.StructMet
	cad := c.s.Plan.Cadence
	endStr := "unstressed"
	if sm.EndStress {
		endStr = "stressed ✓"
	}
	items := []gowaku.Widget{
		c.detailScoreHeader(th, muted, fb.Structure),
		basic.Container{
			Color:   th.Color.Sidebar,
			Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
			Radius:  4,
			Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
			Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
				basic.Text{Content: fmt.Sprintf("Spine: %s · Voice: %s · Words: %d", sm.Spine, sm.Voice, sm.Words), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				basic.Text{Content: fmt.Sprintf("Cadence Snap %.0f (Rhythm %.0f · Weight %.0f) · Ending: %s", cad.Snap, cad.Rhythm, cad.Weight, endStr), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				basic.Text{Content: fmt.Sprintf("Max weak run: %d · Prep mud: %d · Clause pivots: %d", cad.MaxWeak, sm.MudCount, sm.PivotCount), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				basic.Text{Content: fmt.Sprintf("Given–New from prev: %.0f%% · Tail-to-next handoff: %.0f%%", sm.GivenNewPrev*100, sm.TailNext*100), Style: text.Style{Size: szTiny, Color: th.Color.Ink2}},
			}},
		},
	}
	if len(sm.Notes) == 0 {
		items = append(items, basic.Text{Content: "Strong sentence architecture with clean flow and cadence.", Style: muted})
	} else {
		for _, note := range sm.Notes {
			bg := th.Color.Warning.WithAlpha(0.14)
			if strings.Contains(note, "✓") {
				bg = th.Color.Success.WithAlpha(0.14)
			}
			items = append(items, basic.Container{
				Color:   bg,
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 4, Bottom: 4},
				Child:   basic.Text{Content: note, Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
			})
		}
	}
	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: items}}
}

func (c *composeState) diagnosticsDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	fb := c.detailFeedback()
	var notes []gowaku.Widget
	addNotes := func(kind, prefix string, bs BandedScore) {
		for _, n := range bs.Notes {
			kindCopy := kind
			bg := th.Color.Warning.WithAlpha(0.14)
			if bs.Tier == BandLow {
				bg = th.Color.Danger.WithAlpha(0.10)
			} else if bs.Tier == BandTarget {
				bg = th.Color.Success.WithAlpha(0.12)
			}
			notes = append(notes, interact.GestureDetector{
				OnTap: c.ui(func() { c.s.OpenDetail(kindCopy) }),
				Child: basic.Container{
					Color:   bg,
					Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
					Radius:  4,
					Padding: geom.Insets{Left: 6, Right: 6, Top: 4, Bottom: 4},
					Child:   basic.Text{Content: fmt.Sprintf("[%s · %s] %s", prefix, bs.BandLabel, n), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				},
			})
		}
	}
	addNotes("spelling", "Spell", fb.Spelling)
	addNotes("grammar", "Gram", fb.Grammar)
	addNotes("linear", "Linear", fb.Linear)
	addNotes("ngram", "N-gram", fb.Ngram)
	addNotes("structure", "Struct", fb.Structure)

	quickOpen := basic.Wrap{Spacing: 4, RunSpacing: 3, Children: []gowaku.Widget{
		c.btn("Spelling", control.ButtonQuiet, c.ui(func() { c.s.OpenDetail("spelling") })),
		c.btn("Grammar", control.ButtonQuiet, c.ui(func() { c.s.OpenDetail("grammar") })),
		c.btn("Linear", control.ButtonQuiet, c.ui(func() { c.s.OpenDetail("linear") })),
		c.btn("N-gram", control.ButtonQuiet, c.ui(func() { c.s.OpenDetail("ngram") })),
		c.btn("Structure", control.ButtonQuiet, c.ui(func() { c.s.OpenDetail("structure") })),
	}}

	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Sentence Diagnostics (%d) — click any note to inspect:", len(notes)), Style: text.Style{Size: szTiny, Weight: 700, Color: th.Color.Ink}},
		quickOpen,
	}
	if len(notes) == 0 {
		items = append(items, basic.Text{Content: "Spelling, Grammar, Linear, N-gram, and Structure all clean.", Style: muted})
	} else {
		items = append(items, notes...)
	}
	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}}
}

func (c *composeState) seamsDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Paragraph Seams (%d) — click a seam to jump to that sentence:", len(c.s.Seams)), Style: text.Style{Size: szTiny, Weight: 700, Color: th.Color.Ink}},
	}
	if len(c.s.Seams) == 0 {
		items = append(items, basic.Text{Content: "All paragraph seams clean.", Style: muted})
	} else {
		for _, sm := range c.s.Seams {
			sm := sm
			items = append(items, interact.GestureDetector{
				OnTap: c.ui(func() { c.s.JumpSentence(sm.SentIdx) }),
				Child: basic.Container{
					Color:   th.Color.Danger.WithAlpha(0.10),
					Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
					Radius:  4,
					Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
					Child:   basic.Text{Content: fmt.Sprintf("[%s] %s", sm.Kind, sm.Message), Style: text.Style{Size: szTiny, Color: th.Color.Ink}},
				},
			})
		}
	}
	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items}}
}

// definitionsDetailView renders WordNet 3.1 + local OED 2nd Edition inline
// inside the Unified Right-Pane Details panel (stacked vertically for clear
// sidebar reading, with Both | WordNet | OED tabs, Quotes, and Follow Hover).
func (c *composeState) definitionsDetailView(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	tabBtn := func(id, label string) gowaku.Widget {
		st := control.ButtonQuiet
		if c.s.DefTab == id || (c.s.DefTab == "" && id == "both") {
			st = control.ButtonPrimary
		}
		return c.btn(label, st, c.ui(func() { c.s.DefTab = id }))
	}
	quoteStyle := control.ButtonQuiet
	quoteLbl := "Quotes: OFF"
	if c.s.DefShowQuotes {
		quoteStyle = control.ButtonPrimary
		quoteLbl = "Quotes: ON"
	}
	followStyle := control.ButtonQuiet
	followLbl := "Follow Hover"
	if c.s.DefFollowHover {
		followStyle = control.ButtonPrimary
		followLbl = "Following Hover"
	}

	searchRow := basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Expanded{Child: field.Input{
			Label:       "Define word",
			HideLabel:   true,
			Placeholder: "Type a word and press Enter…",
			Value:       c.s.DefDraft,
			OnChange: func(v string) {
				if v != c.s.DefDraft {
					c.SetState(func() { c.s.DefDraft = v })
				}
			},
			OnSubmit: func(v string) {
				c.SetState(func() { c.s.DefineWord(v, "", "") })
			},
			OnFocus: func(focused bool) {
				if focused != c.s.DefFocus {
					c.SetState(func() { c.s.DefFocus = focused })
				}
			},
		}},
		c.btn("Lookup", control.ButtonNormal, c.ui(func() { c.s.DefineWord(c.s.DefDraft, "", "") })),
	}}

	controlsRow := basic.Wrap{Spacing: 4, RunSpacing: 3, Children: []gowaku.Widget{
		tabBtn("both", "Both"),
		tabBtn("wordnet", fmt.Sprintf("WordNet (%d)", len(c.s.DefWN.Senses))),
		tabBtn("oed", fmt.Sprintf("OED (%d)", len(c.s.DefOED.Articles))),
		c.btn(quoteLbl, quoteStyle, c.ui(func() { c.s.DefShowQuotes = !c.s.DefShowQuotes })),
		c.btn(followLbl, followStyle, c.ui(func() { c.s.DefFollowHover = !c.s.DefFollowHover })),
	}}

	var bodySections []gowaku.Widget
	switch c.s.DefTab {
	case "wordnet":
		bodySections = append(bodySections, c.wordNetDefSection(th, muted))
	case "oed":
		bodySections = append(bodySections, c.oedDefSection(th, muted))
	default:
		bodySections = append(bodySections,
			c.wordNetDefSection(th, muted),
			c.oedDefSection(th, muted),
		)
	}

	rows := []gowaku.Widget{searchRow, controlsRow}
	if len(c.s.DefChips) > 1 {
		var chips []gowaku.Widget
		for _, ch := range c.s.DefChips {
			ch := ch
			st := control.ButtonQuiet
			if strings.EqualFold(ch, c.s.DefQuery) {
				st = control.ButtonPrimary
			}
			chips = append(chips, c.btn(ch, st, c.ui(func() { c.s.DefineWord(ch, "", "") })))
		}
		rows = append(rows, basic.Wrap{Spacing: 4, RunSpacing: 3, Children: chips})
	}
	rows = append(rows, basic.Expanded{Child: basic.Scroll{
		Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: bodySections},
	}})

	return basic.Column{Cross: layout.CrossStretch, Spacing: 5, Children: rows}
}

func (c *composeState) wordNetDefSection(th *theme.Theme, muted text.Style) gowaku.Widget {
	wn := c.s.DefWN
	hdr := "WordNet 3.1"
	if wn.Query != "" {
		hdr = fmt.Sprintf("WordNet 3.1 · %s", wn.Query)
		if wn.Resolved != "" && !strings.EqualFold(wn.Resolved, wn.Query) {
			hdr += fmt.Sprintf(" (→ %s)", wn.Resolved)
		}
	}

	items := []gowaku.Widget{
		basic.Text{Content: hdr, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if c.s.DefQuery == "" {
		items = append(items, basic.Text{Content: "Right-click any word/option or press D to pull up WordNet & OED definitions.", Style: muted})
	} else if len(wn.Senses) == 0 {
		items = append(items, basic.Text{Content: fmt.Sprintf("No WordNet 3.1 entry for %q.", c.s.DefQuery), Style: muted})
	} else {
		for _, sn := range wn.Senses {
			sn := sn
			var senseRows []gowaku.Widget
			senseRows = append(senseRows, basic.Text{
				Content: fmt.Sprintf("%s %d. %s", sn.POS, sn.Rank, sn.Def),
				Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
			})
			for _, ex := range sn.Examples {
				senseRows = append(senseRows, basic.Padding{
					Insets: geom.Insets{Left: 10},
					Child:  basic.Text{Content: "“" + ex + "”", Style: text.Style{Size: szTiny, Color: th.Color.Ink2}},
				})
			}
			var relChips []gowaku.Widget
			addChips := func(prefix string, words []string, limit int) {
				for i, w := range words {
					if i >= limit {
						break
					}
					wCopy := w
					lbl := wCopy
					if i == 0 && prefix != "" {
						lbl = prefix + " " + wCopy
					}
					relChips = append(relChips, c.btn(lbl, control.ButtonQuiet, c.ui(func() { c.s.DefineWord(wCopy, "", "") })))
				}
			}
			addChips("syn:", sn.Synonyms, 5)
			addChips("sim:", sn.Similar, 3)
			addChips("ant:", sn.Antonyms, 2)
			addChips("is-a:", sn.Hypernyms, 2)
			if len(relChips) > 0 {
				senseRows = append(senseRows, basic.Wrap{Spacing: 3, RunSpacing: 2, Children: relChips})
			}
			items = append(items, basic.Container{
				Color:   th.Color.Sidebar,
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 4, Bottom: 4},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: senseRows},
			})
		}
	}

	return basic.Container{
		Color:   th.Color.Sidebar.WithAlpha(0.45),
		Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
		Radius:  5,
		Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
		Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items},
	}
}

func (c *composeState) oedDefSection(th *theme.Theme, muted text.Style) gowaku.Widget {
	oed := c.s.DefOED
	hdr := "Oxford English Dictionary (2nd Ed.)"
	if oed.Query != "" {
		hdr = fmt.Sprintf("OED 2nd Ed. · %s", oed.Query)
		if oed.Resolved != "" && !strings.EqualFold(oed.Resolved, oed.Query) {
			hdr += fmt.Sprintf(" (→ %s)", oed.Resolved)
		}
	}

	items := []gowaku.Widget{
		basic.Text{Content: hdr, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if c.s.Engine == nil || !c.s.Engine.OED.Ready() {
		items = append(items, basic.Text{
			Content: "Local OED dictionary not found (checked GoldenDict config & /usr/share/oad). Pass -oed-dir or set CIV_OED_DIR.",
			Style:   muted,
		})
	} else if c.s.DefQuery == "" {
		items = append(items, basic.Text{Content: "Right-click any word/option or press D to pull up OED definitions.", Style: muted})
	} else if len(oed.Articles) == 0 {
		items = append(items, basic.Text{Content: fmt.Sprintf("No OED entry for %q.", c.s.DefQuery), Style: muted})
	} else {
		const maxInitialSenses = 20
		totalSenses := 0
		for _, art := range oed.Articles {
			totalSenses += len(art.Senses)
		}
		shownSenses := 0
		truncated := false

		for _, art := range oed.Articles {
			var artRows []gowaku.Widget
			artRows = append(artRows, basic.Text{
				Content: art.Headword,
				Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent},
			})
			if art.Header != "" {
				artRows = append(artRows, basic.Text{
					Content: art.Header,
					Style:   text.Style{Size: szTiny, Color: th.Color.Ink2},
				})
			}
			for _, sn := range art.Senses {
				if !c.s.DefShowAllOED && shownSenses >= maxInitialSenses {
					truncated = true
					break
				}
				shownSenses++
				artRows = append(artRows, basic.Text{
					Content: sn.Definition,
					Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
				})
				if c.s.DefShowQuotes {
					for _, q := range sn.Quotes {
						artRows = append(artRows, basic.Padding{
							Insets: geom.Insets{Left: 10},
							Child:  basic.Text{Content: q, Style: text.Style{Size: szTiny, Color: th.Color.Ink2}},
						})
					}
				}
			}
			items = append(items, basic.Container{
				Color:   th.Color.Sidebar,
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  4,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 4, Bottom: 4},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: artRows},
			})
			if truncated {
				break
			}
		}
		if truncated {
			items = append(items, c.btn(
				fmt.Sprintf("Show all %d OED senses", totalSenses),
				control.ButtonNormal,
				c.ui(func() { c.s.DefShowAllOED = true }),
			))
		}
	}

	return basic.Container{
		Color:   th.Color.Sidebar.WithAlpha(0.45),
		Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
		Radius:  5,
		Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
		Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: items},
	}
}
