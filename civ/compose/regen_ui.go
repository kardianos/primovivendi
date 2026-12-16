package main

import (
	"context"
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

// ToggleRegenerate opens or closes the Guided Regenerate tab in the right-pane
// Unified Details drawer.
func (s *Session) ToggleRegenerate() {
	s.ToggleDetail("regenerate")
}

// CancelRegeneration cancels any in-flight API generation request.
func (s *Session) CancelRegeneration() {
	if s.RegenCancel != nil {
		s.RegenCancel()
		s.RegenCancel = nil
	}
	if s.RegenRunning {
		s.RegenRunning = false
		s.RegenSeq++
		s.RegenStatus = "Cancelled."
	}
}

// BuildRegenRequest captures an immutable snapshot of the active sentence or
// selected paragraph span, surrounding edited paragraphs, voice calibration
// edits, locks, weights, and the user's background note.
func (s *Session) BuildRegenRequest() (RegenRequest, error) {
	blk := s.ActiveBlock()
	if blk == nil {
		return RegenRequest{}, fmt.Errorf("no active paragraph")
	}
	_, texts, _ := s.ParagraphTexts()
	if len(texts) == 0 {
		return RegenRequest{}, fmt.Errorf("active paragraph has no sentences")
	}

	req := RegenRequest{
		Chapter:     s.Chapter,
		BlockID:     blk.ID,
		ParaPos:     s.ParaPos,
		ParaTexts:   append([]string(nil), texts...),
		Heading:     blk.Heading,
		Background:  strings.TrimSpace(s.RegenBgDraft),
		EtymBiasOn:  s.Store != nil && s.Store.Weights.Etym.Enabled,
		RecentEdits: s.recentVoiceExamples(5),
	}

	// Collect up to 2 preceding prose paragraphs and the following paragraph/heading.
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	if s.ParaPos > 0 {
		start := s.ParaPos - 2
		if start < 0 {
			start = 0
		}
		for pi := start; pi < s.ParaPos; pi++ {
			pb := blocks[s.ProseBlocks[pi]]
			pTexts := s.blockCurrentTexts(pb)
			if len(pTexts) > 0 {
				req.PrevParas = append(req.PrevParas, strings.Join(pTexts, " "))
			}
		}
	}
	if s.ParaPos+1 < len(s.ProseBlocks) {
		nb := blocks[s.ProseBlocks[s.ParaPos+1]]
		nTexts := s.blockCurrentTexts(nb)
		if len(nTexts) > 0 {
			req.NextPara = strings.Join(nTexts, " ")
		}
	} else {
		// Check if a heading immediately follows the active block.
		curBlkIdx := s.ProseBlocks[s.ParaPos]
		if curBlkIdx+1 < len(blocks) && blocks[curBlkIdx+1].Kind == "heading" {
			req.NextPara = "[Next section heading] " + blocks[curBlkIdx+1].Heading
		}
	}

	// Collect locked phrases, boosts, and de-weights.
	lockSeen := map[string]bool{}
	addLock := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !lockSeen[strings.ToLower(p)] {
			lockSeen[strings.ToLower(p)] = true
			req.Locks = append(req.Locks, p)
		}
	}
	if s.Store != nil {
		for _, g := range s.Store.Glossary {
			addLock(g)
		}
		req.Boosts = append(req.Boosts, s.Store.Weights.Boost...)
		req.Deweights = append(req.Deweights, s.Store.Weights.Deweight...)
	}
	req.Boosts = append(req.Boosts, s.LocalBoosts...)
	req.Deweights = append(req.Deweights, s.LocalDeweights...)

	if s.View == ViewParagraph {
		req.Mode = "paragraph"
		lo, hi := s.paraSpanBounds(len(texts))
		req.ScopeLo = lo
		req.ScopeHi = hi
		req.ScopeLabel = s.ParaSelectionLabel()
		req.TargetText = strings.Join(texts[lo:hi+1], " ")
		req.PrevParaTail, req.NextParaHead = s.neighborParaTrees()
		if s.ParaEval != nil {
			req.BaseScore = s.ParaEval.OverallScore
		}
		return req, nil
	}

	// Sentence mode (Lattice / Diagram / Hybrid).
	req.Mode = "sentence"
	if s.Plan == nil {
		return RegenRequest{}, fmt.Errorf("no active sentence plan")
	}
	req.ScopeLo = s.SentIdx
	req.ScopeHi = s.SentIdx
	req.ScopeLabel = fmt.Sprintf("S%d", s.SentIdx+1)
	req.TargetText = s.Plan.ActiveText
	req.Goal = s.Plan.Goal
	req.GoalSummary = s.Plan.Goal.Summary
	req.BaseScore = sentenceOverallScore(s.Plan.Feedback)
	for _, sl := range s.Plan.Slots {
		if sl.Locked {
			addLock(sl.Text)
		}
	}
	return req, nil
}

func (s *Session) blockCurrentTexts(blk DocBlock) []string {
	sents := s.Store.BlockSentences(blk)
	out := make([]string, 0, len(sents))
	for _, ss := range sents {
		txt := ss.Text
		if st := s.Store.States[ss.ID]; st != nil && strings.TrimSpace(st.CurrentText) != "" {
			txt = st.CurrentText
		}
		out = append(out, txt)
	}
	return out
}

// recentVoiceExamples extracts up to limit recent accepted sentence rewrites
// (before -> after) from the chapter's decision log for in-context voice calibration.
func (s *Session) recentVoiceExamples(limit int) []VoiceExample {
	if s.Store == nil || s.Snapshot == nil || limit <= 0 {
		return nil
	}
	origByID := map[string]string{}
	for _, blk := range s.Snapshot.Blocks {
		for _, ss := range blk.Sentences {
			origByID[ss.ID] = strings.TrimSpace(ss.Text)
		}
	}
	seen := map[string]bool{}
	var out []VoiceExample
	for i := len(s.Store.Nodes) - 1; i >= 0 && len(out) < limit; i-- {
		nd := s.Store.Nodes[i]
		if nd.SentID == "" || seen[nd.SentID] {
			continue
		}
		switch nd.Action {
		case "accept", "pin_anchor", "manual_rewrite":
		default:
			continue
		}
		orig := origByID[nd.SentID]
		after := strings.TrimSpace(nd.Text)
		if orig == "" || after == "" || strings.EqualFold(orig, after) {
			continue
		}
		// Skip tiny 1-char typo fixes so voice examples reflect real phrasing choices.
		if len(strings.Fields(orig)) < 4 || len(strings.Fields(after)) < 4 {
			continue
		}
		seen[nd.SentID] = true
		out = append(out, VoiceExample{Before: orig, After: after})
	}
	return out
}

// ApplyRegenResult stores completed generation results if seq matches the active run.
func (s *Session) ApplyRegenResult(seq int, req RegenRequest, res *RegenResult, err error) {
	if seq != s.RegenSeq {
		return
	}
	s.RegenRunning = false
	s.RegenCancel = nil
	if err != nil {
		s.RegenError = err.Error()
		s.RegenStatus = "Regeneration failed."
		s.StatusMsg = "Regenerate error: " + err.Error()
		return
	}
	s.RegenError = ""
	s.RegenScopeMode = req.Mode
	s.RegenScopeBlock = req.BlockID
	s.RegenScopeLo = req.ScopeLo
	s.RegenScopeHi = req.ScopeHi
	s.RegenCands = res.Candidates
	s.RegenHoverID = ""

	editTag := "1-shot"
	if res.SelfEdited {
		if res.ToolCalls > 0 {
			editTag = fmt.Sprintf("self-edited (%d tool checks)", res.ToolCalls)
		} else {
			editTag = fmt.Sprintf("self-edited (%d critique pass)", max(1, res.ToolRounds))
		}
	}
	cachePart := ""
	if res.CachedTokens > 0 {
		cachePart = fmt.Sprintf(" · %d cached tok", res.CachedTokens)
	}
	s.RegenMeta = fmt.Sprintf("%s · %s%s · %.1fs", res.Model, editTag, cachePart, res.Elapsed.Seconds())
	s.RegenStatus = fmt.Sprintf("Ready: %d scored options for P%d %s.", len(res.Candidates), req.ParaPos+1, req.ScopeLabel)
	s.StatusMsg = fmt.Sprintf("Generated %d options via %s (%s).", len(res.Candidates), res.Model, editTag)
}

// HoverRegenCandidate previews one AI-generated candidate live in the active
// paragraph/sentence preview and across all 5 banded gauges.
func (s *Session) HoverRegenCandidate(id string) {
	if s.RegenHoverID == id {
		return
	}
	for i := range s.RegenCands {
		if s.RegenCands[i].ID != id {
			continue
		}
		cand := s.RegenCands[i]
		s.RegenHoverID = id
		if s.View == ViewParagraph && cand.ParaFeedback != nil {
			ev := *cand.ParaFeedback
			s.ParaHoverOptID = "regen:" + id
			s.ParaHoverEval = &ev
			return
		}
		if s.View != ViewParagraph && cand.SentFeedback != nil {
			fb := *cand.SentFeedback
			s.HoverKind = "regen"
			s.HoverOptID = id
			s.HoverText = cand.Text
			s.HoverSummary = fmt.Sprintf("[AI] %s · %s", cand.Label, cand.DiagSummary)
			s.HoverFeedback = &fb
			return
		}
	}
}

// ClearRegenHover clears any active AI candidate hover preview.
func (s *Session) ClearRegenHover() {
	if s.RegenHoverID == "" {
		return
	}
	s.RegenHoverID = ""
	if strings.HasPrefix(s.ParaHoverOptID, "regen:") {
		s.ClearParaHover()
	}
	if s.HoverKind == "regen" {
		s.ClearHover()
	}
}

// AdoptRegenCandidate commits the selected AI candidate directly into the active
// sentence or paragraph span and logs it cleanly in the decision tree.
func (s *Session) AdoptRegenCandidate(id string) {
	s.ClearRegenHover()
	var chosen *RegenCandidate
	for i := range s.RegenCands {
		if s.RegenCands[i].ID == id {
			chosen = &s.RegenCands[i]
			break
		}
	}
	if chosen == nil || strings.TrimSpace(chosen.Text) == "" {
		return
	}
	if s.RegenScopeMode == "paragraph" || s.View == ViewParagraph {
		newSents := chosen.NewSentences
		if len(newSents) == 0 {
			_, texts, _ := s.ParagraphTexts()
			lo, hi := s.paraSpanBounds(len(texts))
			span := SplitSentences(chosen.Text)
			if len(span) == 0 {
				span = []string{chosen.Text}
			}
			newSents = replaceSpan(texts, lo, hi, span)
		}
		s.commitParagraphSentences(newSents, "ai_regen", chosen.Label)
		return
	}
	s.ApplyManualRewrite(chosen.Text)
	s.StatusMsg = fmt.Sprintf("Adopted AI option %q as new diagrammed base.", chosen.Label)
}

// LoadRegenCandidateToEditor copies a candidate into the right-pane text editor
// so the author can tweak words with live gauge feedback before committing.
func (s *Session) LoadRegenCandidateToEditor(id string) {
	s.ClearRegenHover()
	for i := range s.RegenCands {
		if s.RegenCands[i].ID != id {
			continue
		}
		txt := s.RegenCands[i].Text
		if s.View == ViewParagraph {
			s.UpdateParaDraft(txt)
			s.StatusMsg = fmt.Sprintf("Loaded %q into Direct Multi-Sentence Editor — press Ctrl+Enter to apply.", s.RegenCands[i].Label)
		} else {
			s.UpdateRewriteDraft(txt)
			s.StatusMsg = fmt.Sprintf("Loaded %q into Manual Rewrite editor — press Ctrl+Enter to apply.", s.RegenCands[i].Label)
		}
		return
	}
}

// startRegeneration launches guided API regeneration in a background goroutine
// and marshals progress/results back onto the gowaku UI thread via gowaku.Post.
func (c *composeState) startRegeneration() {
	if c.s.RegenRunning {
		c.s.CancelRegeneration()
		return
	}
	req, err := c.s.BuildRegenRequest()
	if err != nil {
		c.s.RegenError = err.Error()
		return
	}
	cfg := c.s.Engine.GenCfg
	if m := strings.TrimSpace(c.s.RegenModelDraft); m != "" {
		cfg.Model = m
	}
	if cfg.APIKey == "" {
		// Re-check env/file in case the user created civ/.xaikey after launch.
		cfg.APIKey, cfg.APIKeySource = resolveGenAPIKey(c.s.Engine.Root, cfg.Endpoint)
		c.s.Engine.GenCfg.APIKey = cfg.APIKey
		c.s.Engine.GenCfg.APIKeySource = cfg.APIKeySource
	}

	c.s.CancelRegeneration()
	c.s.RegenSeq++
	seq := c.s.RegenSeq
	ctx, cancel := context.WithCancel(context.Background())
	c.s.RegenCancel = cancel
	c.s.RegenRunning = true
	c.s.RegenError = ""
	c.s.RegenStatus = fmt.Sprintf("Contacting %s…", cfg.Model)
	c.s.StatusMsg = fmt.Sprintf("Regenerating P%d %s via %s…", req.ParaPos+1, req.ScopeLabel, cfg.Model)

	eng := c.s.Engine
	go func() {
		res, runErr := eng.RunRegeneration(ctx, cfg, req, func(p RegenProgress) {
			gowaku.Post(func() {
				c.SetState(func() {
					if c.s.RegenSeq == seq && c.s.RegenRunning {
						c.s.RegenStatus = p.Message
						c.s.StatusMsg = p.Message
					}
				})
			})
		})
		gowaku.Post(func() {
			c.SetState(func() {
				c.s.ApplyRegenResult(seq, req, res, runErr)
			})
		})
	}()
}

// regenerateDetailView renders the Guided Regenerate tab inside the unified
// right-pane Details drawer (works in both Sentence and Paragraph modes).
func (c *composeState) regenerateDetailView(th *theme.Theme, body, muted text.Style) gowaku.Widget {
	scopeDesc := fmt.Sprintf("P%d · S%d (Sentence)", c.s.ParaPos+1, c.s.SentIdx+1)
	if c.s.View == ViewParagraph {
		scopeDesc = fmt.Sprintf("P%d · %s (Paragraph)", c.s.ParaPos+1, c.s.ParaSelectionLabel())
	}

	cfg := c.s.Engine.GenCfg
	keyBadge := "No key (set XAI_API_KEY)"
	keyCol := th.Color.Danger
	if cfg.APIKey != "" {
		src := cfg.APIKeySource
		if src == "" {
			src = "loaded"
		}
		keyBadge = "Key: " + src
		keyCol = th.Color.Success
	} else if isLocalEndpoint(cfg.Endpoint) {
		keyBadge = "Local API"
		keyCol = th.Color.Success
	}

	selfEditLbl := "Self-Edit: OFF"
	selfEditStyle := control.ButtonQuiet
	if cfg.SelfEdit {
		selfEditLbl = "Self-Edit: ON"
		selfEditStyle = control.ButtonNormal
	}
	eff := cfg.ReasoningEffort
	if eff == "" {
		eff = "low"
	}
	effortLbl := "Effort: " + eff
	cycleEffort := func() {
		switch c.s.Engine.GenCfg.ReasoningEffort {
		case "low", "":
			c.s.Engine.GenCfg.ReasoningEffort = "medium"
		case "medium":
			c.s.Engine.GenCfg.ReasoningEffort = "high"
		default:
			c.s.Engine.GenCfg.ReasoningEffort = "low"
		}
	}

	genBtnLbl := "Generate 3 Angles"
	genBtnStyle := control.ButtonPrimary
	if c.s.RegenRunning {
		genBtnLbl = "Cancel"
		genBtnStyle = control.ButtonDanger
	}

	items := []gowaku.Widget{
		basic.Wrap{Spacing: 6, RunSpacing: 2, Children: []gowaku.Widget{
			basic.Text{Content: "Target: " + scopeDesc, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
			basic.Text{Content: keyBadge, Style: text.Style{Size: szTiny, Weight: 600, Color: keyCol, MaxLines: 1}},
		}},
		basic.Text{
			Content: "Describe what you want this span to say, examples to include, or the transition you need:",
			Style:   muted,
		},
		field.Input{
			Label:       "Background and intent",
			HideLabel:   true,
			Placeholder: "e.g. Take religions seriously; they contradict one another. Don't dilute or argue theology—state principles to live together, and tie back to the airplane/will test…",
			Multiline:   true,
			MinLines:    3,
			MaxLines:    6,
			Value:       c.s.RegenBgDraft,
			OnChange: func(v string) {
				if v != c.s.RegenBgDraft {
					c.SetState(func() { c.s.RegenBgDraft = v })
				}
			},
			OnFocus: func(focused bool) {
				if focused != c.s.RegenBgFocus {
					c.SetState(func() { c.s.RegenBgFocus = focused })
				}
			},
		},
		basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Text{Content: "Model:", Style: muted},
			basic.Expanded{Child: field.Input{
				Label:     "Model name",
				HideLabel: true,
				Value:     c.s.RegenModelDraft,
				OnChange: func(v string) {
					if v != c.s.RegenModelDraft {
						c.SetState(func() { c.s.RegenModelDraft = v })
					}
				},
				OnFocus: func(focused bool) {
					if focused != c.s.RegenModelFocus {
						c.SetState(func() { c.s.RegenModelFocus = focused })
					}
				},
			}},
			c.btn(effortLbl, control.ButtonQuiet, c.ui(cycleEffort)),
			c.btn(selfEditLbl, selfEditStyle, c.ui(func() {
				c.s.Engine.GenCfg.SelfEdit = !c.s.Engine.GenCfg.SelfEdit
			})),
		}},
		basic.Row{Spacing: 4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			c.btn(genBtnLbl, genBtnStyle, c.ui(c.startRegeneration)),
			basic.Expanded{Child: basic.Text{
				Content: c.s.RegenStatus,
				Style:   text.Style{Size: szTiny, Color: th.Color.Accent, MaxLines: 2},
			}},
		}},
	}

	if c.s.RegenError != "" {
		items = append(items, basic.Container{
			Color:   th.Color.Danger.WithAlpha(0.12),
			Border:  paint.Stroke{Width: 1, Color: th.Color.Danger},
			Radius:  4,
			Padding: geom.Insets{Left: 7, Right: 7, Top: 5, Bottom: 5},
			Child:   basic.Text{Content: c.s.RegenError, Style: text.Style{Size: szSmall, Color: th.Color.Danger}},
		})
	}

	if c.s.RegenMeta != "" {
		items = append(items, basic.Text{
			Content: "Last run: " + c.s.RegenMeta + " · hover any card to preview on gauges",
			Style:   text.Style{Size: szTiny, Color: th.Color.Ink2},
		})
	}

	if len(c.s.RegenCands) == 0 && !c.s.RegenRunning {
		items = append(items, basic.Text{
			Content: "Context sent automatically: your preceding edited paragraphs, recent accepted edits for voice calibration, active locks/weights, and compose's local score_prose tool so Grok can self-edit before presenting options.",
			Style:   muted,
		})
	}

	for _, cand := range c.s.RegenCands {
		cand := cand
		hovered := c.s.RegenHoverID == cand.ID
		bg := th.Color.Sidebar.WithAlpha(0.65)
		bCol := th.Color.Hair
		if hovered {
			bg = th.Color.AccentTint
			bCol = th.Color.Accent
		}
		deltaCol := th.Color.Ink2
		if cand.ScoreDelta >= 0.5 {
			deltaCol = th.Color.Success
		} else if cand.ScoreDelta <= -0.5 {
			deltaCol = th.Color.Danger
		}
		scoreBadge := fmt.Sprintf("%.0f/100 (%+.1f)", cand.OverallScore, cand.ScoreDelta)

		cardRows := []gowaku.Widget{
			basic.Row{Spacing: 5, Cross: layout.CrossCenter, Children: []gowaku.Widget{
				basic.Text{Content: cand.Label, Style: text.Style{Size: szSmall, Weight: 700, Color: th.Color.Ink, MaxLines: 1}},
				basic.Expanded{Child: basic.SizedBox{}},
				basic.Text{Content: scoreBadge, Style: text.Style{Size: szSmall, Weight: 700, Color: deltaCol, MaxLines: 1}},
			}},
			basic.Text{Content: cand.DiagSummary, Style: text.Style{Size: szTiny, Color: th.Color.Ink2}},
		}
		if len(cand.StyleIssues) > 0 {
			cardRows = append(cardRows, basic.Text{
				Content: "⚠ " + strings.Join(cand.StyleIssues, " · "),
				Style:   text.Style{Size: szTiny, Color: th.Color.Warning},
			})
		} else {
			cardRows = append(cardRows, basic.Text{
				Content: "✓ House style clean",
				Style:   text.Style{Size: szTiny, Color: th.Color.Success},
			})
		}
		if cand.Rationale != "" {
			cardRows = append(cardRows, basic.Text{Content: cand.Rationale, Style: text.Style{Size: szTiny, Color: th.Color.Ink2}})
		}
		cardRows = append(cardRows,
			basic.Text{Content: cand.Text, Style: body},
			basic.Row{Spacing: 4, Children: []gowaku.Widget{
				c.btn("Adopt", control.ButtonPrimary, c.ui(func() { c.s.AdoptRegenCandidate(cand.ID) })),
				c.btn("Load in Editor", control.ButtonNormal, c.ui(func() { c.s.LoadRegenCandidateToEditor(cand.ID) })),
			}},
		)

		items = append(items, interact.MouseRegion{
			OnEnter: c.ui(func() { c.s.HoverRegenCandidate(cand.ID) }),
			OnExit:  c.ui(c.s.ClearRegenHover),
			Child: basic.Container{
				Color:   bg,
				Border:  paint.Stroke{Width: 1, Color: bCol},
				Radius:  5,
				Padding: geom.Insets{Left: 7, Right: 7, Top: 6, Bottom: 6},
				Child:   basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 4, Children: cardRows},
			},
		})
	}

	return basic.Scroll{Child: basic.Column{Size: layout.MainMin, Cross: layout.CrossStretch, Spacing: 6, Children: items}}
}
