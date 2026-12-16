package main

import (
	"fmt"
	"strings"
	"unicode"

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

// chapSuggestionColor maps each editorial suggestion kind to one consistent color
// shared identically between its suggestion chip and its Full-Chapter Preview highlights:
//   - merge_para (MERGE): red (Danger) — removed paragraph break / upward displacement
//   - split_para (SPLIT): green (Success) — added paragraph break / new split block
//   - redundancy (REPRISE): amber (Warning) — overlapping reprise paragraphs & shared terms
//   - transition (SEAM): blue (Accent) — inter-paragraph seam divider & boundary sentences
func chapSuggestionColor(th *theme.Theme, kind string) geom.Color {
	switch kind {
	case "merge_para":
		return th.Color.Danger
	case "split_para":
		return th.Color.Success
	case "redundancy":
		return th.Color.Warning
	default:
		return th.Color.Accent
	}
}

func chapSuggestionTag(kind string) string {
	switch kind {
	case "merge_para":
		return "MERGE"
	case "split_para":
		return "SPLIT"
	case "redundancy":
		return "REPRISE"
	default:
		return "SEAM"
	}
}

// chapterWorkspacePane renders ViewChapter (5. Chapter):
//   - Top card: 5-dimension Chapter Banded Scoreboard (Flow, Pacing, Redundancy, Grounding, Mechanics)
//   - Scrollable body: Chapter Editorial Suggestions (with right-pane Preview checkboxes)
//     + Interactive Paragraph Architecture Map with Split/Merge/Reorder (always visible!).
func (c *composeState) chapterWorkspacePane(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	if c.s.ChapEval == nil {
		return basic.Center{Child: basic.Text{Content: "No chapter loaded.", Style: muted}}
	}
	return basic.Padding{
		Insets: geom.Insets{Left: 10, Right: 10, Top: 8, Bottom: 8},
		Child: basic.Column{Cross: layout.CrossStretch, Spacing: 8, Children: []gowaku.Widget{
			c.chapterSummaryCard(th, muted),
			basic.Expanded{Child: basic.Scroll{
				Child: basic.Column{
					Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 8,
					Children: []gowaku.Widget{
						c.chapterSuggestionsSection(th, muted),
						c.chapterHeatmapSection(th, body, muted),
					},
				},
			}},
		}},
	}
}

func (c *composeState) chapterSummaryCard(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	hdrItems := []gowaku.Widget{
		basic.Text{
			Content: fmt.Sprintf("Chapter %s · %d/%d paras done · %d sents · %dw",
				cf.Chapter, cf.DoneParas, cf.TotalParas, cf.TotalSents, cf.TotalWords),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent, MaxLines: 1},
		},
		c.btn("Refresh", control.ButtonQuiet, c.ui(c.s.RefreshChapterEval)),
	}
	if c.s.CanUndoChapterEdit() {
		hdrItems = append(hdrItems, c.btn("Undo Chapter Edit", control.ButtonDanger, c.ui(c.s.UndoChapterEdit)))
	}
	hdrItems = append(hdrItems,
		basic.Expanded{Child: basic.SizedBox{}},
		basic.Text{
			Content: fmt.Sprintf("Overall %.0f", cf.OverallScore),
			Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1},
		},
	)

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

	meter := func(kind string, bs BandedScore) gowaku.Widget {
		borderCol := th.Color.Hair
		borderW := float32(1)
		bgCol := th.Color.Sidebar.WithAlpha(0.6)
		if c.s.DetailActive == kind {
			borderCol = th.Color.Accent
			borderW = 1.5
			bgCol = th.Color.AccentTint.WithAlpha(0.55)
		}
		return basic.Expanded{Child: interact.Semantics{
			Label: bs.Name + " chapter score card",
			Child: interact.GestureDetector{
				OnTap: c.ui(func() { c.s.ToggleDetail(kind) }),
				Child: basic.Container{
					Color:   bgCol,
					Border:  paint.Stroke{Width: borderW, Color: borderCol},
					Radius:  4,
					Padding: geom.Insets{Left: 5, Right: 5, Top: 3, Bottom: 3},
					Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
						basic.Row{Spacing: 3, Cross: layout.CrossCenter, Children: []gowaku.Widget{
							basic.Text{Content: bs.Name, Style: text.Style{Size: szTiny, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
							basic.Text{Content: fmt.Sprintf("%.0f", bs.Value), Style: text.Style{Size: szTiny, Weight: 700, Color: badgeInk(bs.Tier), MaxLines: 1}},
							basic.Expanded{Child: basic.SizedBox{}},
							basic.Container{
								Color:   badgeBg(bs.Tier),
								Radius:  3,
								Padding: geom.Insets{Left: 4, Right: 4, Top: 1, Bottom: 1},
								Child:   basic.Text{Content: bs.BandLabel, Style: text.Style{Size: szTiny, Weight: 600, Color: badgeInk(bs.Tier), MaxLines: 1}},
							},
						}},
						BandGauge{
							Height:       10,
							Min:          0,
							Max:          100,
							Value:        bs.Value,
							Segments:     makeSegments(bs.Bands),
							MarkerColor:  th.Color.Ink,
							PreviewColor: th.Color.Accent,
							BorderColor:  th.Color.Hair,
						},
						basic.Text{Content: fmt.Sprintf("[%s] %s", bs.TargetLabel, bs.Summary), Style: text.Style{Size: szTiny, Color: th.Color.Ink2, MaxLines: 1}},
					}},
				},
			},
		}}
	}

	subLine := "Click any chapter score card for details · check Preview on any suggestion to read full chapter with color-coded diff"
	if c.s.ChapHoverNote != "" {
		subLine = c.s.ChapHoverNote
	}

	return basic.Container{
		Color:   th.Color.Card,
		Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
		Radius:  6,
		Padding: geom.Insets{Left: 10, Right: 10, Top: 7, Bottom: 7},
		Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 5, Children: []gowaku.Widget{
			basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: hdrItems},
			basic.Text{Content: subLine, Style: text.Style{Size: szTiny, Weight: 600, Color: th.Color.Ink2, MaxLines: 1}},
			basic.Row{Spacing: 5, Cross: layout.CrossStart, Children: []gowaku.Widget{
				meter("chap_flow", cf.Flow),
				meter("chap_pacing", cf.Pacing),
				meter("chap_redundancy", cf.Redundancy),
				meter("chap_grounding", cf.Grounding),
				meter("chap_mechanics", cf.Mechanics),
			}},
		}},
	}
}

func (c *composeState) chapterSuggestionsSection(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil || len(cf.Suggestions) == 0 {
		return basic.SizedBox{}
	}

	checkedCount := 0
	for _, sg := range cf.Suggestions {
		if c.s.ChapPreviewIDs[sg.ID] {
			checkedCount++
		}
	}

	hdrChildren := []gowaku.Widget{
		basic.Text{
			Content: fmt.Sprintf("Chapter Editorial Suggestions (%d) — check Preview to read full chapter", len(cf.Suggestions)),
			Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1},
		},
		basic.Expanded{Child: basic.SizedBox{}},
	}
	if checkedCount > 0 {
		hdrChildren = append(hdrChildren,
			c.btn(fmt.Sprintf("Clear Previews (%d)", checkedCount), control.ButtonQuiet, c.ui(c.s.ClearChapterPreviews)),
		)
	}

	rows := []gowaku.Widget{
		basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: hdrChildren},
	}
	for _, sug := range cf.Suggestions {
		sug := sug
		col := chapSuggestionColor(th, sug.Kind)
		checked := c.s.ChapPreviewIDs[sug.ID]
		cbState := CheckOff
		if checked {
			cbState = CheckFull
		}

		var actionBtn gowaku.Widget
		switch sug.Kind {
		case "merge_para":
			actionBtn = c.btn("Merge Now", control.ButtonPrimary, c.ui(func() { c.s.MergeParagraphWithNext(sug.ParaPos) }))
		case "split_para":
			actionBtn = c.btn("Split Now", control.ButtonPrimary, c.ui(func() { c.s.SplitParagraphAfter(sug.ParaPos, sug.SplitAfter) }))
		case "redundancy":
			actionBtn = basic.Row{Spacing: 4, Children: []gowaku.Widget{
				c.btn(fmt.Sprintf("P%d →", sug.ParaPos+1), control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(sug.ParaPos) })),
				c.btn(fmt.Sprintf("P%d →", sug.OtherPos+1), control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(sug.OtherPos) })),
			}}
		default:
			actionBtn = c.btn(fmt.Sprintf("Edit P%d →", sug.ParaPos+1), control.ButtonNormal, c.ui(func() { c.s.ZoomFromChapterToParagraph(sug.ParaPos) }))
		}

		previewCheck := interact.Semantics{
			Label: "Preview " + sug.Label,
			Child: interact.GestureDetector{
				OnTap: c.ui(func() { c.s.ToggleChapterPreview(sug.ID) }),
				Child: basic.Container{
					Color:   th.Color.Card,
					Border:  paint.Stroke{Width: 1, Color: col.WithAlpha(0.55)},
					Radius:  4,
					Padding: geom.Insets{Left: 5, Right: 6, Top: 3, Bottom: 3},
					Child: basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
						PhraseCheckbox{
							Size:        13,
							State:       cbState,
							FieldColor:  th.Color.Card,
							BorderColor: col.WithAlpha(0.75),
							GrayColor:   col,
							AccentColor: col,
							OnAccent:    th.Color.Card,
						},
						basic.Text{Content: "Preview", Style: text.Style{Size: szTiny, Weight: 600, Color: col, MaxLines: 1}},
					}},
				},
			},
		}

		rowBg := th.Color.Sidebar.WithAlpha(0.7)
		rowBorder := th.Color.Hair
		rowBorderW := float32(1)
		if checked {
			rowBg = col.WithAlpha(0.11)
			rowBorder = col
			rowBorderW = 1.5
		}

		rows = append(rows, basic.Container{
			Color:   rowBg,
			Border:  paint.Stroke{Width: rowBorderW, Color: rowBorder},
			Radius:  5,
			Padding: geom.Insets{Left: 8, Right: 8, Top: 5, Bottom: 5},
			Child: basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: []gowaku.Widget{
				previewCheck,
				basic.Container{
					Color:   col.WithAlpha(0.18),
					Radius:  3,
					Padding: geom.Insets{Left: 4, Right: 4, Top: 1, Bottom: 1},
					Child:   basic.Text{Content: chapSuggestionTag(sug.Kind), Style: text.Style{Size: szTiny, Weight: 700, Color: col, MaxLines: 1}},
				},
				basic.Expanded{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 1, Children: []gowaku.Widget{
					basic.Text{Content: sug.Label, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
					basic.Text{Content: sug.Rationale, Style: text.Style{Size: szTiny, Color: th.Color.Ink2, MaxLines: 1}},
				}}},
				actionBtn,
			}},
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

// chapterFullPreviewDetailView renders the full scrollable, selectable chapter
// reader inside the Right-Pane Unified Details Drawer ("chap_preview" tab).
// Altered lines/blocks use the exact same color language as the suggestion chips:
//   - MERGE (red / Danger): red bar + inline "━[−¶ break removed]━" + displaced text highlighted red
//   - SPLIT (green / Success): green divider "+¶ new paragraph break" + green-highlighted new block
//   - REPRISE (amber / Warning): amber block border + shared terms highlighted inline in amber
//   - SEAM (blue / Accent): accent seam divider + boundary tail/head sentences highlighted in accent
// Bullet lists, numbered lists, and block quotes are rendered cleanly and remain selectable.
func (c *composeState) chapterFullPreviewDetailView(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	prev := c.s.BuildChapterPreview()

	mergeCol := chapSuggestionColor(th, "merge_para")
	splitCol := chapSuggestionColor(th, "split_para")
	repriseCol := chapSuggestionColor(th, "redundancy")
	seamCol := chapSuggestionColor(th, "transition")

	legendChip := func(lbl string, col geom.Color) gowaku.Widget {
		return basic.Container{
			Color:   col.WithAlpha(0.16),
			Radius:  3,
			Padding: geom.Insets{Left: 5, Right: 5, Top: 1, Bottom: 1},
			Child:   basic.Text{Content: lbl, Style: text.Style{Size: szTiny, Weight: 700, Color: col, MaxLines: 1}},
		}
	}

	barItems := []gowaku.Widget{
		legendChip("−¶ Merge", mergeCol),
		legendChip("+¶ Split", splitCol),
		legendChip("Reprise", repriseCol),
		legendChip("Seam", seamCol),
	}
	if prev.StructuralCount > 0 {
		barItems = append(barItems, c.btn(
			fmt.Sprintf("Apply Checked (%d)", prev.StructuralCount),
			control.ButtonPrimary,
			c.ui(c.s.ApplyCheckedChapterSuggestions),
		))
	}
	if prev.CheckedCount > 0 {
		barItems = append(barItems, c.btn("Clear Checks", control.ButtonQuiet, c.ui(c.s.ClearChapterPreviews)))
	}

	subHdr := fmt.Sprintf("Full-Chapter Preview (%d checked · scroll & drag-select text)", prev.CheckedCount)
	if prev.CheckedCount == 0 {
		subHdr = "Full-Chapter Preview (check any suggestion on the left to highlight changes)"
	}

	var docItems []gowaku.Widget
	for _, blk := range prev.Blocks {
		blk := blk
		switch blk.Kind {
		case "heading":
			docItems = append(docItems, basic.Padding{
				Insets: geom.Insets{Top: 8, Bottom: 2},
				Child: basic.Text{
					Content: blk.Text,
					Style:   text.Style{Size: szTitle, Weight: 700, Color: th.Color.Ink},
				},
			})

		case "bullet_list":
			var bLines []gowaku.Widget
			for _, item := range blk.ListItems {
				bLines = append(bLines, basic.Padding{
					Insets: geom.Insets{Left: 10},
					Child: basic.RichText{
						Style: body,
						Spans: []text.Span{
							{Text: "• ", Style: text.Style{Size: szBody, Weight: 700, Color: th.Color.Accent}},
							{Text: item, Style: body},
						},
					},
				})
			}
			docItems = append(docItems, basic.Container{
				Color:   th.Color.Sidebar.WithAlpha(0.45),
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair.WithAlpha(0.6)},
				Radius:  5,
				Padding: geom.Insets{Left: 8, Right: 8, Top: 5, Bottom: 5},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: bLines},
			})

		case "numbered_list":
			var nLines []gowaku.Widget
			for _, item := range blk.ListItems {
				nLines = append(nLines, basic.Padding{
					Insets: geom.Insets{Left: 8},
					Child:  basic.Text{Content: item, Style: body},
				})
			}
			docItems = append(docItems, basic.Container{
				Color:   th.Color.Sidebar.WithAlpha(0.45),
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair.WithAlpha(0.6)},
				Radius:  5,
				Padding: geom.Insets{Left: 8, Right: 8, Top: 5, Bottom: 5},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: nLines},
			})

		case "blockquote":
			docItems = append(docItems, basic.Container{
				Color:   th.Color.AccentTint.WithAlpha(0.35),
				Border:  paint.Stroke{Width: 1.2, Color: th.Color.Accent.WithAlpha(0.65)},
				Radius:  5,
				Padding: geom.Insets{Left: 10, Right: 10, Top: 6, Bottom: 6},
				Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: []gowaku.Widget{
					basic.Container{Color: th.Color.Accent.WithAlpha(0.65), Child: basic.SizedBox{Height: 2}},
					basic.Text{Content: "“ " + blk.Text, Style: text.Style{Size: szBody, Italic: true, Color: th.Color.Ink}},
				}},
			})

		case "raw":
			docItems = append(docItems, basic.Text{
				Content: blk.Text,
				Style:   text.Style{Size: szSmall, Color: th.Color.Ink2},
			})

		case "merged":
			// Red MERGE displacement block: shows exact removed break + displaced pulled-up paragraph(s).
			var spans []text.Span
			for i, part := range blk.MergedParts {
				if i == 0 {
					spans = append(spans, text.Span{
						Text:  part,
						Style: text.Style{Size: szBody, Color: th.Color.Ink},
					})
				} else {
					lbl := ""
					if i < len(blk.MergedLabels) {
						lbl = blk.MergedLabels[i]
					}
					spans = append(spans,
						text.Span{
							Text:  fmt.Sprintf("  ━[−¶ %s pulled up]━  ", lbl),
							Style: text.Style{Size: szSmall, Weight: 700, Color: mergeCol},
						},
						text.Span{
							Text:  part,
							Style: text.Style{Size: szBody, Weight: 600, Color: mergeCol},
						},
					)
				}
			}
			docItems = append(docItems, basic.Container{
				Color:   mergeCol.WithAlpha(0.08),
				Border:  paint.Stroke{Width: 1.5, Color: mergeCol},
				Radius:  5,
				Padding: geom.Insets{Left: 10, Right: 10, Top: 7, Bottom: 7},
				Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: []gowaku.Widget{
					basic.Container{Color: mergeCol, Child: basic.SizedBox{Height: 3}},
					basic.Text{
						Content: fmt.Sprintf("%s  ·  %s", blk.Label, blk.Badge),
						Style:   text.Style{Size: szTiny, Weight: 700, Color: mergeCol},
					},
					basic.RichText{Style: body, Spans: spans},
				}},
			})

		case "split_head":
			docItems = append(docItems, basic.Container{
				Color:   splitCol.WithAlpha(0.04),
				Border:  paint.Stroke{Width: 1, Color: splitCol.WithAlpha(0.65)},
				Radius:  5,
				Padding: geom.Insets{Left: 10, Right: 10, Top: 6, Bottom: 6},
				Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: []gowaku.Widget{
					basic.Text{Content: blk.Label, Style: text.Style{Size: szTiny, Weight: 700, Color: splitCol}},
					basic.Text{Content: blk.Text, Style: body},
				}},
			})

		case "split_divider":
			// Prominent green insertion bar showing the exact added paragraph split.
			docItems = append(docItems, basic.Container{
				Color:   splitCol.WithAlpha(0.16),
				Border:  paint.Stroke{Width: 1.2, Color: splitCol},
				Radius:  4,
				Padding: geom.Insets{Left: 8, Right: 8, Top: 3, Bottom: 3},
				Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
					basic.Container{Color: splitCol, Child: basic.SizedBox{Height: 2}},
					basic.Text{Content: blk.Badge, Style: text.Style{Size: szTiny, Weight: 700, Color: splitCol}},
				}},
			})

		case "split_added":
			// Green-highlighted newly created paragraph block resulting from the split.
			docItems = append(docItems, basic.Container{
				Color:   splitCol.WithAlpha(0.11),
				Border:  paint.Stroke{Width: 1.5, Color: splitCol},
				Radius:  5,
				Padding: geom.Insets{Left: 10, Right: 10, Top: 7, Bottom: 7},
				Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: []gowaku.Widget{
					basic.Container{Color: splitCol, Child: basic.SizedBox{Height: 3}},
					basic.Text{
						Content: fmt.Sprintf("%s  ·  %s", blk.Label, blk.Badge),
						Style:   text.Style{Size: szTiny, Weight: 700, Color: splitCol},
					},
					basic.Text{Content: blk.Text, Style: text.Style{Size: szBody, Weight: 600, Color: splitCol}},
				}},
			})

		case "seam_divider":
			docItems = append(docItems, basic.Container{
				Color:   seamCol.WithAlpha(0.14),
				Border:  paint.Stroke{Width: 1.2, Color: seamCol},
				Radius:  4,
				Padding: geom.Insets{Left: 8, Right: 8, Top: 3, Bottom: 3},
				Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 2, Children: []gowaku.Widget{
					basic.Container{Color: seamCol, Child: basic.SizedBox{Height: 2}},
					basic.Text{Content: blk.Badge, Style: text.Style{Size: szTiny, Weight: 700, Color: seamCol}},
				}},
			})

		default: // "normal" (possibly annotated for Reprise or Seam boundary)
			bg := th.Color.Card
			bCol := th.Color.Hair.WithAlpha(0.55)
			bW := float32(1)
			var topBar gowaku.Widget
			var badgeLine gowaku.Widget

			if blk.RepriseBadge != "" {
				bg = repriseCol.WithAlpha(0.10)
				bCol = repriseCol
				bW = 1.5
				topBar = basic.Container{Color: repriseCol, Child: basic.SizedBox{Height: 3}}
				badgeLine = basic.Text{
					Content: fmt.Sprintf("%s  ·  %s", blk.Label, blk.RepriseBadge),
					Style:   text.Style{Size: szTiny, Weight: 700, Color: repriseCol},
				}
			} else if blk.SeamHighlight != "" {
				bg = seamCol.WithAlpha(0.07)
				bCol = seamCol
				bW = 1.2
				role := "tail into seam"
				if blk.SeamHighlight == "head" {
					role = "opener after seam"
				}
				badgeLine = basic.Text{
					Content: fmt.Sprintf("%s  ·  %s", blk.Label, role),
					Style:   text.Style{Size: szTiny, Weight: 700, Color: seamCol},
				}
			} else {
				badgeLine = basic.Text{
					Content: blk.Label,
					Style:   text.Style{Size: szTiny, Weight: 600, Color: th.Color.Ink2},
				}
			}

			var textWidget gowaku.Widget
			if len(blk.RepriseTerms) > 0 {
				textWidget = basic.RichText{
					Style: body,
					Spans: highlightTermsSpans(blk.Text, blk.RepriseTerms, body, text.Style{Size: szBody, Weight: 700, Color: repriseCol}),
				}
			} else if blk.SeamHighlight == "tail" && blk.TailSentence != "" && strings.HasSuffix(blk.Text, blk.TailSentence) {
				lead := strings.TrimSuffix(blk.Text, blk.TailSentence)
				textWidget = basic.RichText{
					Style: body,
					Spans: []text.Span{
						{Text: lead, Style: body},
						{Text: blk.TailSentence, Style: text.Style{Size: szBody, Weight: 600, Color: seamCol}},
					},
				}
			} else if blk.SeamHighlight == "head" && blk.HeadSentence != "" && strings.HasPrefix(blk.Text, blk.HeadSentence) {
				rest := strings.TrimPrefix(blk.Text, blk.HeadSentence)
				textWidget = basic.RichText{
					Style: body,
					Spans: []text.Span{
						{Text: blk.HeadSentence, Style: text.Style{Size: szBody, Weight: 600, Color: seamCol}},
						{Text: rest, Style: body},
					},
				}
			} else {
				textWidget = basic.Text{Content: blk.Text, Style: body}
			}

			colKids := []gowaku.Widget{}
			if topBar != nil {
				colKids = append(colKids, topBar)
			}
			colKids = append(colKids, badgeLine, textWidget)

			docItems = append(docItems, basic.Container{
				Color:   bg,
				Border:  paint.Stroke{Width: bW, Color: bCol},
				Radius:  5,
				Padding: geom.Insets{Left: 10, Right: 10, Top: 6, Bottom: 6},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: colKids},
			})
		}
	}

	return basic.Column{Cross: layout.CrossStretch, Spacing: 5, Children: []gowaku.Widget{
		basic.Text{Content: subHdr, Style: text.Style{Size: szTiny, Weight: 600, Color: th.Color.Ink2, MaxLines: 1}},
		basic.Wrap{Spacing: 4, RunSpacing: 3, Children: barItems},
		basic.Expanded{Child: basic.Scroll{
			Child: field.SelectionArea{
				Child: basic.Padding{
					Insets: geom.Insets{Right: 6, Bottom: 12},
					Child: basic.Column{
						Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 7,
						Children: docItems,
					},
				},
			},
		}},
	}}
}

// highlightTermsSpans splits text into RichText spans highlighting any word whose
// normalized lemma matches one of terms (used for inline amber Reprise highlights).
func highlightTermsSpans(s string, terms []string, base, hi text.Style) []text.Span {
	if len(terms) == 0 || s == "" {
		return []text.Span{{Text: s, Style: base}}
	}
	tset := make(map[string]bool, len(terms))
	for _, t := range terms {
		tset[strings.ToLower(t)] = true
	}
	var spans []text.Span
	runes := []rune(s)
	n := len(runes)
	bufStart := 0
	flush := func(end int) {
		if end > bufStart {
			spans = append(spans, text.Span{Text: string(runes[bufStart:end]), Style: base})
		}
	}
	for i := 0; i < n; {
		if !unicode.IsLetter(runes[i]) {
			i++
			continue
		}
		wStart := i
		for i < n && unicode.IsLetter(runes[i]) {
			i++
		}
		word := string(runes[wStart:i])
		lw := strings.ToLower(word)
		lem := normalizeEchoLemma("", lw)
		if tset[lw] || tset[lem] {
			flush(wStart)
			spans = append(spans, text.Span{Text: word, Style: hi})
			bufStart = i
		}
	}
	flush(n)
	if len(spans) == 0 {
		return []text.Span{{Text: s, Style: base}}
	}
	return spans
}

func (c *composeState) chapterHeatmapSection(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil || len(cf.Rows) == 0 {
		return basic.SizedBox{}
	}

	scoreCol := func(v float64) geom.Color {
		switch {
		case v >= 80:
			return th.Color.Success
		case v >= 62:
			return th.Color.Ink
		default:
			return th.Color.Danger
		}
	}

	var items []gowaku.Widget
	items = append(items, basic.Text{
		Content: fmt.Sprintf("Paragraph Architecture Map (%d paragraphs) — click a row to inspect, or split / merge / reorder", len(cf.Rows)),
		Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1},
	})

	lastHeading := ""
	for i, row := range cf.Rows {
		row := row
		if row.Heading != "" && row.Heading != lastHeading {
			lastHeading = row.Heading
			items = append(items, basic.Padding{
				Insets: geom.Insets{Top: 4},
				Child: basic.Text{
					Content: "§ " + row.Heading,
					Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent, MaxLines: 1},
				},
			})
		}

		selected := i == c.s.ParaPos
		bg := th.Color.Card
		bCol := th.Color.Hair
		bW := float32(1)
		if selected {
			bg = th.Color.AccentTint.WithAlpha(0.55)
			bCol = th.Color.Accent
			bW = 1.5
		}

		statusMark := "○"
		statusCol := th.Color.Ink2
		if row.Done {
			statusMark = "✓"
			statusCol = th.Color.Success
		}
		concStr := ""
		if row.Concreteness > 0 {
			concStr = fmt.Sprintf(" · Conc %.1f", row.Concreteness)
		}
		miniMetrics := fmt.Sprintf("Flow %.0f · Rhy %.0f · Eco %.0f · Mech %.0f%s",
			row.Eval.Flow.Value, row.Eval.Rhythm.Value, row.Eval.Economy.Value, row.Eval.Mechanics.Value, concStr)

		var actions []gowaku.Widget
		if row.CanMoveUp {
			pos := row.ParaPos
			actions = append(actions, c.btn("↑", control.ButtonQuiet, c.ui(func() { c.s.MoveParagraph(pos, -1) })))
		}
		if row.CanMoveDown {
			pos := row.ParaPos
			actions = append(actions, c.btn("↓", control.ButtonQuiet, c.ui(func() { c.s.MoveParagraph(pos, +1) })))
		}
		if row.CanMergeNext {
			pos := row.ParaPos
			actions = append(actions, c.btn("Merge ↓", control.ButtonQuiet, c.ui(func() { c.s.MergeParagraphWithNext(pos) })))
		}
		if row.SentCount >= 2 {
			bid := row.BlockID
			st := control.ButtonQuiet
			if c.s.ChapSplitParaID == bid {
				st = control.ButtonPrimary
			}
			actions = append(actions, c.btn("Split…", st, c.ui(func() {
				if c.s.ChapSplitParaID == bid {
					c.s.ChapSplitParaID = ""
				} else {
					c.s.ChapSplitParaID = bid
					c.s.ParaPos = row.ParaPos
				}
			})))
		}
		pos := row.ParaPos
		actions = append(actions,
			c.btn("Para →", control.ButtonNormal, c.ui(func() { c.s.ZoomFromChapterToParagraph(pos) })),
			c.btn("Lattice →", control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToLattice(pos) })),
		)

		rowBody := []gowaku.Widget{
			basic.Row{Spacing: 6, Cross: layout.CrossCenter, Children: []gowaku.Widget{
				basic.Text{Content: statusMark, Style: text.Style{Size: szSmall, Weight: 700, Color: statusCol, MaxLines: 1}},
				basic.Text{Content: fmt.Sprintf("P%d", row.ParaPos+1), Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent, MaxLines: 1}},
				basic.Text{
					Content: fmt.Sprintf("%ds · %dw", row.SentCount, row.Words),
					Style:   text.Style{Size: szTiny, Weight: 600, Color: th.Color.Ink2, MaxLines: 1},
				},
				basic.Text{
					Content: fmt.Sprintf("Score %.0f", row.Overall),
					Style:   text.Style{Size: szTiny, Weight: 700, Color: scoreCol(row.Overall), MaxLines: 1},
				},
				basic.Expanded{Child: basic.Text{Content: miniMetrics, Style: text.Style{Size: szTiny, Color: th.Color.Ink2, MaxLines: 1}}},
				basic.Row{Spacing: 3, Cross: layout.CrossCenter, Children: actions},
			}},
			basic.Text{Content: row.Gist, Style: text.Style{Size: szSmall, Color: th.Color.Ink, MaxLines: 1}},
		}

		// Inline split-point selector when user clicked "Split…" on this paragraph.
		if c.s.ChapSplitParaID == row.BlockID && row.SentCount >= 2 {
			var splitBtns []gowaku.Widget
			splitBtns = append(splitBtns, basic.Text{Content: "Split after:", Style: text.Style{Size: szTiny, Weight: 700, Color: th.Color.Accent}})
			for si := 0; si < row.SentCount-1; si++ {
				si := si
				previewTail := truncUI(row.Sentences[si], 26)
				splitBtns = append(splitBtns, c.btn(
					fmt.Sprintf("S%d (%s)", si+1, previewTail),
					control.ButtonNormal,
					c.ui(func() { c.s.SplitParagraphAfter(pos, si) }),
				))
			}
			rowBody = append(rowBody, basic.Wrap{Spacing: 4, RunSpacing: 3, Children: splitBtns})
		}

		items = append(items, interact.GestureDetector{
			OnTap: c.ui(func() { c.s.ParaPos = pos }),
			Child: basic.Container{
				Color:   bg,
				Border:  paint.Stroke{Width: bW, Color: bCol},
				Radius:  5,
				Padding: geom.Insets{Left: 8, Right: 8, Top: 5, Bottom: 5},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 3, Children: rowBody},
			},
		})

		// Show flagged inter-paragraph transition badge between P_i and P_{i+1}.
		if i < len(cf.Transitions) && cf.Transitions[i].Weak {
			tr := cf.Transitions[i]
			items = append(items, basic.Padding{
				Insets: geom.Insets{Left: 20},
				Child: basic.Text{
					Content: fmt.Sprintf("⚠ P%d→P%d: %s", tr.FromPos+1, tr.ToPos+1, tr.Note),
					Style:   text.Style{Size: szTiny, Weight: 600, Color: th.Color.Danger, MaxLines: 1},
				},
			})
		}
	}

	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}

// chapterRightPane renders the right-pane inspector & Unified Details Drawer for ViewChapter.
func (c *composeState) chapterRightPane(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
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

	detailLaunchers := basic.Wrap{Spacing: 4, RunSpacing: 3, Children: []gowaku.Widget{
		c.btn("Preview", pillStyle("chap_preview", c.s.HasChapterPreviews()), c.ui(func() { c.s.ToggleDetail("chap_preview") })),
		c.btn("Flow", pillStyle("chap_flow", cf != nil && cf.Flow.Tier == BandLow), c.ui(func() { c.s.ToggleDetail("chap_flow") })),
		c.btn("Pacing", pillStyle("chap_pacing", cf != nil && cf.Pacing.Tier == BandLow), c.ui(func() { c.s.ToggleDetail("chap_pacing") })),
		c.btn(fmt.Sprintf("Redundancy (%d)", func() int {
			if cf != nil {
				return len(cf.Redundancies)
			}
			return 0
		}()), pillStyle("chap_redundancy", cf != nil && len(cf.Redundancies) > 0), c.ui(func() { c.s.ToggleDetail("chap_redundancy") })),
		c.btn("Grounding", pillStyle("chap_grounding", cf != nil && cf.Grounding.Tier == BandLow), c.ui(func() { c.s.ToggleDetail("chap_grounding") })),
		c.btn("Mechanics", pillStyle("chap_mechanics", cf != nil && len(cf.MechanicsList) > 0), c.ui(func() { c.s.ToggleDetail("chap_mechanics") })),
	}}

	var selectedRow *ChapterParaRow
	if cf != nil && c.s.ParaPos >= 0 && c.s.ParaPos < len(cf.Rows) {
		selectedRow = &cf.Rows[c.s.ParaPos]
	}

	actionRow := []gowaku.Widget{
		c.btn("Open in Paragraph (4)", control.ButtonPrimary, c.ui(func() { c.s.ZoomFromChapterToParagraph(c.s.ParaPos) })),
		c.btn("Lattice (1)", control.ButtonNormal, c.ui(func() { c.s.ZoomFromChapterToLattice(c.s.ParaPos) })),
	}
	if c.s.CanUndoChapterEdit() {
		actionRow = append(actionRow, c.btn("Undo Chapter Edit", control.ButtonDanger, c.ui(c.s.UndoChapterEdit)))
	}

	controls := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Chapter Mode · %s", c.s.Chapter), Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
		basic.Wrap{Spacing: 4, RunSpacing: 4, Children: actionRow},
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

	if selectedRow != nil {
		controls = append(controls,
			basic.Text{
				Content: fmt.Sprintf("Selected: P%d (%d sents · %dw · Score %.0f)", selectedRow.ParaPos+1, selectedRow.SentCount, selectedRow.Words, selectedRow.Overall),
				Style:   text.Style{Size: szSmall, Weight: 700, Color: th.Color.Accent},
			},
			basic.Container{
				Color:   th.Color.Card,
				Border:  paint.Stroke{Width: 1, Color: th.Color.Hair},
				Radius:  5,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 6, Bottom: 6},
				Child:   basic.Text{Content: selectedRow.FullText, Style: text.Style{Size: szSmall, Color: th.Color.Ink}},
			},
		)
	}
	if cf != nil && len(cf.Concepts) > 0 {
		controls = append(controls, basic.Text{Content: "Key Concept Arc:", Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}})
		for _, cc := range cf.Concepts[:min(6, len(cf.Concepts))] {
			controls = append(controls, basic.Text{
				Content: fmt.Sprintf("• %s (%d× · P%d–P%d across %d paras)", cc.Lemma, cc.Count, cc.FirstPos+1, cc.LastPos+1, cc.ParaSpan),
				Style:   muted,
			})
		}
	}

	return basic.Padding{
		Insets: geom.Insets{Left: 8, Right: 10, Top: 8, Bottom: 8},
		Child: basic.Scroll{Child: basic.Column{
			Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 7,
			Children: controls,
		}},
	}
}

// --- Chapter Detail Views inside Unified Right-Pane Details Drawer ---

func (c *composeState) chapFlowDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil {
		return basic.Text{Content: "No chapter data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Chapter Flow %.0f/100 (%s · target %s)", cf.Flow.Value, cf.Flow.BandLabel, cf.Flow.TargetLabel),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	for _, tr := range cf.Transitions {
		tr := tr
		col := th.Color.Success
		if tr.Weak {
			col = th.Color.Danger
		} else if !tr.SameSection {
			col = th.Color.Accent
		}
		items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: basic.Text{
				Content: fmt.Sprintf("P%d → P%d: %s", tr.FromPos+1, tr.ToPos+1, tr.Note),
				Style:   text.Style{Size: szSmall, Color: col},
			}},
			c.btn(fmt.Sprintf("P%d", tr.FromPos+1), control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(tr.FromPos) })),
		}})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}

func (c *composeState) chapPacingDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil {
		return basic.Text{Content: "No chapter data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Chapter Pacing %.0f/100 (%s · %s)", cf.Pacing.Value, cf.Pacing.BandLabel, cf.Pacing.Summary),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	for _, note := range cf.Pacing.Notes {
		items = append(items, basic.Text{Content: "• " + note, Style: text.Style{Size: szSmall, Color: th.Color.Warning}})
	}
	for _, row := range cf.Rows {
		pos := row.ParaPos
		tag := ""
		if row.Words > 125 {
			tag = " [wall]"
		} else if row.Words <= 28 {
			tag = " [stub]"
		}
		items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: basic.Text{
				Content: fmt.Sprintf("P%d: %dw (%ds)%s — %s", pos+1, row.Words, row.SentCount, tag, truncUI(row.Gist, 36)),
				Style:   text.Style{Size: szSmall, Color: th.Color.Ink},
			}},
			c.btn("Para", control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(pos) })),
		}})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}

func (c *composeState) chapRedundancyDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil {
		return basic.Text{Content: "No chapter data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Redundancy & Reprises %.0f/100 (%s)", cf.Redundancy.Value, cf.Redundancy.Summary),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if len(cf.Redundancies) == 0 {
		items = append(items, basic.Text{Content: "No high-overlap paragraph pairs detected.", Style: text.Style{Size: szSmall, Color: th.Color.Success}})
	} else {
		for _, rd := range cf.Redundancies {
			rd := rd
			items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
				basic.Expanded{Child: basic.Text{Content: "• " + rd.Message, Style: text.Style{Size: szSmall, Color: th.Color.Warning}}},
				c.btn(fmt.Sprintf("P%d", rd.PosA+1), control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(rd.PosA) })),
				c.btn(fmt.Sprintf("P%d", rd.PosB+1), control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(rd.PosB) })),
			}})
		}
	}
	if len(cf.Concepts) > 0 {
		items = append(items, basic.Text{Content: "Recurring Concept Arc:", Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}})
		for _, cc := range cf.Concepts {
			items = append(items, basic.Text{
				Content: fmt.Sprintf("• %s: %d× (first P%d, last P%d, %d paras)", cc.Lemma, cc.Count, cc.FirstPos+1, cc.LastPos+1, cc.ParaSpan),
				Style:   muted,
			})
		}
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}

func (c *composeState) chapGroundingDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil {
		return basic.Text{Content: "No chapter data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Chapter Grounding %.0f/100 (%s)", cf.Grounding.Value, cf.Grounding.Summary),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if len(cf.AbstractRuns) == 0 {
		items = append(items, basic.Text{Content: "No long stretches of ungrounded abstract paragraphs detected.", Style: text.Style{Size: szSmall, Color: th.Color.Success}})
	} else {
		for _, run := range cf.AbstractRuns {
			items = append(items, basic.Text{Content: "⚠ " + run, Style: text.Style{Size: szSmall, Color: th.Color.Danger}})
		}
	}
	for _, row := range cf.Rows {
		if row.Concreteness == 0 {
			continue
		}
		pos := row.ParaPos
		col := th.Color.Ink
		if row.Concreteness < 2.95 {
			col = th.Color.Warning
		} else if row.Concreteness >= 3.5 {
			col = th.Color.Success
		}
		items = append(items, basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: basic.Text{
				Content: fmt.Sprintf("P%d: %.2f/5 — %s", pos+1, row.Concreteness, truncUI(row.Gist, 42)),
				Style:   text.Style{Size: szSmall, Color: col},
			}},
			c.btn("Para", control.ButtonQuiet, c.ui(func() { c.s.ZoomFromChapterToParagraph(pos) })),
		}})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}

func (c *composeState) chapMechanicsDetailView(th *theme.Theme, muted text.Style) gowaku.Widget {
	cf := c.s.ChapEval
	if cf == nil {
		return basic.Text{Content: "No chapter data.", Style: muted}
	}
	items := []gowaku.Widget{
		basic.Text{Content: fmt.Sprintf("Chapter Mechanics %.0f/100 (%s)", cf.Mechanics.Value, cf.Mechanics.Summary),
			Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink}},
	}
	if len(cf.MechanicsList) == 0 {
		items = append(items, basic.Text{Content: "Zero spelling, grammar, or rare-word issues across the entire chapter!", Style: text.Style{Size: szSmall, Color: th.Color.Success}})
		return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
	}
	for _, m := range cf.MechanicsList {
		items = append(items, basic.Text{Content: "• " + m, Style: text.Style{Size: szSmall, Color: th.Color.Danger}})
	}
	return basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: items}
}
