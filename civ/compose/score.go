package main

import (
	"fmt"
	"strings"

	"po/civ/sys/cadence"
	"po/civ/sys/corenlp"
	"po/civ/sys/lexicon"
	"po/civ/sys/linear"
	"po/civ/sys/ngram"
)

// BandTier classifies a score into one of three visual feedback zones.
type BandTier int

const (
	BandLow    BandTier = iota // needs attention (red / danger)
	BandWatch                  // borderline / watch (amber / warning)
	BandTarget                 // ideal target range (green / success)
)

// BandRange defines one labeled range segment on a 0..100 banded gauge.
type BandRange struct {
	Lo, Hi float64
	Tier   BandTier
	Label  string
}

// BandedScore pairs a 0..100 numeric score with its explicit visual band
// thresholds, active tier label, compact diagnostic summary, and notes.
type BandedScore struct {
	Name        string      `json:"name"`
	Value       float64     `json:"value"`
	BandLabel   string      `json:"band_label"`
	Tier        BandTier    `json:"tier"`
	Bands       []BandRange `json:"bands"`
	TargetLabel string      `json:"target_label"`
	Summary     string      `json:"summary"`
	Notes       []string    `json:"notes,omitempty"`
}

// StructureMetrics holds composer-level sentence structure scoring combining
// clause/spine architecture, prosodic cadence structure, and paragraph flow.
type StructureMetrics struct {
	Score        float64  `json:"score"` // 0..100
	Spine        string   `json:"spine"`
	Voice        string   `json:"voice"`
	Words        int      `json:"words"`
	EndStress    bool     `json:"end_stress"`
	GivenNewPrev float64  `json:"given_new_prev"`
	TailNext     float64  `json:"tail_next"`
	SpineEcho    bool     `json:"spine_echo"`
	PivotCount   int      `json:"pivot_count"`
	MudCount     int      `json:"mud_count"`
	MudSpans     []string `json:"mud_spans,omitempty"`
	Notes        []string `json:"notes,omitempty"`
}

// SentenceFeedback bundles all five banded composer feedback dimensions for a
// sentence (or live preview/rewrite draft).
type SentenceFeedback struct {
	Text      string              `json:"text"`
	Spelling  BandedScore         `json:"spelling"`
	Grammar   BandedScore         `json:"grammar"`
	Linear    BandedScore         `json:"linear"`
	Ngram     BandedScore         `json:"ngram"`
	Structure BandedScore         `json:"structure"`
	SpellRep  lexicon.SpellReport `json:"spell_rep"`
	GramRep   GrammarReport       `json:"gram_rep"`
	LinMet    linear.Metrics      `json:"lin_met"`
	NgScore   ngram.Score         `json:"ng_score"`
	StructMet StructureMetrics    `json:"struct_met"`
}

var (
	spellingBands = []BandRange{
		{Lo: 0, Hi: 70, Tier: BandLow, Label: "Fix"},
		{Lo: 70, Hi: 95, Tier: BandWatch, Label: "Watch"},
		{Lo: 95, Hi: 100, Tier: BandTarget, Label: "Clean"},
	}
	grammarBands = []BandRange{
		{Lo: 0, Hi: 70, Tier: BandLow, Label: "Fix"},
		{Lo: 70, Hi: 95, Tier: BandWatch, Label: "Watch"},
		{Lo: 95, Hi: 100, Tier: BandTarget, Label: "Clean"},
	}
	linearBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Tangled"},
		{Lo: 60, Hi: 80, Tier: BandWatch, Label: "Watch"},
		{Lo: 80, Hi: 100, Tier: BandTarget, Label: "Linear"},
	}
	ngramBands = []BandRange{
		{Lo: 0, Hi: 55, Tier: BandLow, Label: "Rare/Off"},
		{Lo: 55, Hi: 75, Tier: BandWatch, Label: "Mixed"},
		{Lo: 75, Hi: 100, Tier: BandTarget, Label: "Period"},
	}
	structureBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Weak"},
		{Lo: 60, Hi: 80, Tier: BandWatch, Label: "Solid"},
		{Lo: 80, Hi: 100, Tier: BandTarget, Label: "Strong"},
	}
)

func classifyBand(v float64, bands []BandRange) (BandTier, string) {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	for i, b := range bands {
		if i == len(bands)-1 || v < b.Hi {
			return b.Tier, b.Label
		}
	}
	return BandWatch, "Fair"
}

// ScoreSentenceStructure evaluates sentence architecture inside its paragraph:
// clause spine, voice, nesting, length/landing role fit, cadence end-stress,
// prepositional mud, given-new/tail-next handoff, and spine variety.
func ScoreSentenceStructure(
	tree *corenlp.Tree,
	lin linear.Metrics,
	cad cadence.SentenceMetrics,
	prevTree *corenlp.Tree,
	prev2Tree *corenlp.Tree,
	nextTree *corenlp.Tree,
	goal BackwardGoal,
) StructureMetrics {
	m := StructureMetrics{
		Spine:      lin.Spine,
		Voice:      lin.Voice,
		Words:      lin.Words,
		EndStress:  cad.EndStress,
		PivotCount: cad.PivotCount,
		MudCount:   cad.MudCount,
		MudSpans:   append([]string(nil), cad.MudSpans...),
	}
	if m.Spine == "" {
		m.Spine = "—"
	}
	if m.Voice == "" {
		m.Voice = "active"
	}
	if tree == nil || tree.N() == 0 {
		m.Score = 50
		return m
	}

	m.GivenNewPrev = linear.GivenNewOverlap(prevTree, tree)
	m.TailNext = linear.TailOverlap(tree, nextTree)
	if prevTree != nil && prev2Tree != nil && m.Spine != "" {
		if linear.Spine(prevTree) == m.Spine && linear.Spine(prev2Tree) == m.Spine {
			m.SpineEcho = true
		}
	}

	score := 72.0

	// 1. Voice & clause architecture.
	switch m.Voice {
	case "active":
		score += 6.0
	case "passive":
		score -= 10.0
		m.Notes = append(m.Notes, "passive main clause")
	case "expletive":
		score -= 12.0
		m.Notes = append(m.Notes, "expletive opener (it is / there is)")
	}
	if lin.Depth >= 3 {
		score -= float64(lin.Depth-2) * 8.0
		m.Notes = append(m.Notes, fmt.Sprintf("nested clauses (depth %d)", lin.Depth))
	}
	if lin.SubjLen > 8 {
		pen := float64(lin.SubjLen-8) * 1.8
		if pen > 14 {
			pen = 14
		}
		score -= pen
		m.Notes = append(m.Notes, fmt.Sprintf("heavy subject (%d words)", lin.SubjLen))
	}
	if lin.PreVerb > 10 {
		pen := float64(lin.PreVerb-10) * 1.4
		if pen > 14 {
			pen = 14
		}
		score -= pen
		m.Notes = append(m.Notes, fmt.Sprintf("late verb (%d pre-verb words)", lin.PreVerb))
	}

	// 2. Sentence length & landing-role architecture.
	if goal.WantLandingPunch {
		switch {
		case lin.Words >= 4 && lin.Words <= 14 && cad.EndStress:
			score += 8.0
			m.Notes = append(m.Notes, "crisp landing punch ✓")
		case lin.Words > 28:
			score -= 9.0
			m.Notes = append(m.Notes, fmt.Sprintf("long landing sentence (%d words)", lin.Words))
		}
	} else {
		switch {
		case lin.Words >= 6 && lin.Words <= 28:
			score += 5.0
		case lin.Words > 42:
			score -= 12.0
			m.Notes = append(m.Notes, fmt.Sprintf("overlong (%d words)", lin.Words))
		case lin.Words > 34:
			score -= 6.0
			m.Notes = append(m.Notes, fmt.Sprintf("long (%d words)", lin.Words))
		case lin.Words > 0 && lin.Words < 4:
			score -= 4.0
		}
	}

	// 3. Prosodic & phrasal structure.
	if cad.EndStress {
		score += 7.0
	} else if lin.Words >= 4 {
		score -= 4.0
		m.Notes = append(m.Notes, "unstressed ending")
	}
	if cad.MaxWeak >= 4 {
		score -= float64(cad.MaxWeak-3) * 4.5
		m.Notes = append(m.Notes, fmt.Sprintf("weak syllable run (%d)", cad.MaxWeak))
	}
	if cad.MudCount > 0 {
		score -= float64(cad.MudCount) * 7.0
		if len(cad.MudSpans) > 0 {
			m.Notes = append(m.Notes, fmt.Sprintf("prepositional mud (%d): %s", cad.MudCount, strings.Join(cad.MudSpans, "; ")))
		} else {
			m.Notes = append(m.Notes, fmt.Sprintf("prepositional mud (%d)", cad.MudCount))
		}
	}
	if cad.PivotCount > 3 {
		score -= float64(cad.PivotCount-3) * 4.0
		m.Notes = append(m.Notes, fmt.Sprintf("choppy pivots (%d)", cad.PivotCount))
	}

	// 4. Paragraph seam & spine flow.
	if prevTree != nil {
		if m.GivenNewPrev >= 0.25 {
			score += 6.0 * minFloat(1.0, m.GivenNewPrev*2.0)
		}
	}
	if nextTree != nil {
		if m.TailNext >= 0.20 {
			score += 6.0 * minFloat(1.0, m.TailNext*2.0)
		} else if len(goal.NextOpening) > 0 {
			score -= 4.0
			m.Notes = append(m.Notes, "weak handoff to next sentence")
		}
	}
	if m.SpineEcho {
		score -= 8.0
		m.Notes = append(m.Notes, fmt.Sprintf("repeated spine (%s 3×)", m.Spine))
	}

	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	m.Score = score
	return m
}

// BandedSpelling wraps a SpellReport into a BandedScore.
func BandedSpelling(rep lexicon.SpellReport) BandedScore {
	tier, lbl := classifyBand(rep.Score, spellingBands)
	summary := "0 issues"
	var notes []string
	if len(rep.Issues) > 0 {
		var parts []string
		if rep.TypoCount > 0 {
			parts = append(parts, fmt.Sprintf("%d typo", rep.TypoCount))
		}
		if rep.BritishCount > 0 {
			parts = append(parts, fmt.Sprintf("%d UK→US", rep.BritishCount))
		}
		summary = strings.Join(parts, " · ")
		for _, iss := range rep.Issues {
			notes = append(notes, iss.Message)
		}
	}
	return BandedScore{
		Name:        "Spelling",
		Value:       rep.Score,
		BandLabel:   lbl,
		Tier:        tier,
		Bands:       spellingBands,
		TargetLabel: "95–100",
		Summary:     summary,
		Notes:       notes,
	}
}

// BandedGrammar wraps a GrammarReport into a BandedScore.
func BandedGrammar(rep GrammarReport) BandedScore {
	tier, lbl := classifyBand(rep.Score, grammarBands)
	summary := "0 issues"
	var notes []string
	if len(rep.Issues) > 0 {
		var parts []string
		if rep.HardCount > 0 {
			parts = append(parts, fmt.Sprintf("%d err", rep.HardCount))
		}
		if rep.SoftCount > 0 {
			parts = append(parts, fmt.Sprintf("%d watch", rep.SoftCount))
		}
		summary = strings.Join(parts, " · ")
		for _, iss := range rep.Issues {
			notes = append(notes, iss.Message)
		}
	}
	return BandedScore{
		Name:        "Grammar",
		Value:       rep.Score,
		BandLabel:   lbl,
		Tier:        tier,
		Bands:       grammarBands,
		TargetLabel: "95–100",
		Summary:     summary,
		Notes:       notes,
	}
}

// BandedLinear wraps Rule 10 linear.Metrics into a BandedScore.
func BandedLinear(m linear.Metrics) BandedScore {
	tier, lbl := classifyBand(m.Score, linearBands)
	summary := fmt.Sprintf("PreV %d · Subj %d · MDD %.1f · D%d", m.PreVerb, m.SubjLen, m.MDD, m.Depth)
	var notes []string
	for _, f := range m.Findings {
		notes = append(notes, fmt.Sprintf("%s: %s", f.Kind, f.Note))
	}
	return BandedScore{
		Name:        "Linear",
		Value:       m.Score,
		BandLabel:   lbl,
		Tier:        tier,
		Bands:       linearBands,
		TargetLabel: "80–100",
		Summary:     summary,
		Notes:       notes,
	}
}

// BandedNgram wraps ngram.Score into a BandedScore.
func BandedNgram(ng ngram.Score) BandedScore {
	tier, lbl := classifyBand(ng.PeriodFit, ngramBands)
	summary := fmt.Sprintf("LogF %.1f · Col %.1f · Rare %d", ng.MeanLogFreq, ng.CollocScore, ng.RareWords)
	var notes []string
	if len(ng.RareWordList) > 0 {
		notes = append(notes, "1850–1950 rare: "+strings.Join(ng.RareWordList, ", "))
	}
	return BandedScore{
		Name:        "N-gram",
		Value:       ng.PeriodFit,
		BandLabel:   lbl,
		Tier:        tier,
		Bands:       ngramBands,
		TargetLabel: "75–100",
		Summary:     summary,
		Notes:       notes,
	}
}

// BandedStructure wraps StructureMetrics into a BandedScore.
func BandedStructure(sm StructureMetrics) BandedScore {
	tier, lbl := classifyBand(sm.Score, structureBands)
	endMark := "flat-end"
	if sm.EndStress {
		endMark = "end-stress ✓"
	}
	summary := fmt.Sprintf("%s · %s · %s", sm.Spine, sm.Voice, endMark)
	return BandedScore{
		Name:        "Structure",
		Value:       sm.Score,
		BandLabel:   lbl,
		Tier:        tier,
		Bands:       structureBands,
		TargetLabel: "80–100",
		Summary:     summary,
		Notes:       append([]string(nil), sm.Notes...),
	}
}

// EvaluateFeedback computes all four banded feedback scores (Spelling, Linear,
// N-gram, Structure) for text in its paragraph context. If tree is nil, fastParse
// avoids blocking on a remote CoreNLP HTTP server while still using the tree
// cache and sub-millisecond pure-Go parser so hover/draft previews match
// committed click ratings.
func (e *Engine) EvaluateFeedback(
	text string,
	tree *corenlp.Tree,
	prevTree *corenlp.Tree,
	prev2Tree *corenlp.Tree,
	nextTree *corenlp.Tree,
	goal BackwardGoal,
	fastParse bool,
) SentenceFeedback {
	if tree == nil && strings.TrimSpace(text) != "" {
		if fastParse {
			tree = e.ParseSentenceFast(text)
		} else if e != nil {
			tree = e.ParseSentence(text)
		} else {
			tree = corenlp.ParseFallback(text)
		}
	}
	var spellRep lexicon.SpellReport
	if e != nil && e.Spell != nil {
		spellRep = e.Spell.CheckSentence(text)
	} else {
		spellRep = lexicon.SpellReport{Score: 100}
	}
	linMet := linear.Score(tree)
	var ngScore ngram.Score
	if e != nil && e.Ngram != nil {
		ngScore = e.Ngram.ScoreSentence(text)
	} else {
		ngScore = ngram.Score{PeriodFit: 50}
	}
	var lex *lexicon.Bundle
	if e != nil {
		lex = e.Lex
	}
	gramRep := CheckGrammar(text, tree, lex)
	cadMet := cadence.ScoreSentence(text, lex)
	structMet := ScoreSentenceStructure(tree, linMet, cadMet, prevTree, prev2Tree, nextTree, goal)

	return SentenceFeedback{
		Text:      text,
		Spelling:  BandedSpelling(spellRep),
		Grammar:   BandedGrammar(gramRep),
		Linear:    BandedLinear(linMet),
		Ngram:     BandedNgram(ngScore),
		Structure: BandedStructure(structMet),
		SpellRep:  spellRep,
		GramRep:   gramRep,
		LinMet:    linMet,
		NgScore:   ngScore,
		StructMet: structMet,
	}
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
