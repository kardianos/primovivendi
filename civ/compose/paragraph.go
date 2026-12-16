package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"

	"po/civ/sys/cadence"
	"po/civ/sys/corenlp"
	"po/civ/sys/embed"
	"po/civ/sys/lexicon"
	"po/civ/sys/linear"
	"po/civ/sys/prof"
)

// ParagraphEcho records a content lemma repeated within or across sentences of a paragraph.
type ParagraphEcho struct {
	Lemma    string   `json:"lemma"`
	Count    int      `json:"count"`
	SentIdxs []int    `json:"sent_idxs"`
	Words    []string `json:"words"`
}

// ParagraphSeamLink summarizes the transition from sentence FromIdx to ToIdx.
type ParagraphSeamLink struct {
	FromIdx      int      `json:"from_idx"`
	ToIdx        int      `json:"to_idx"`
	Overlap      float64  `json:"overlap"`
	SemanticSim  float64  `json:"semantic_sim"` // -1 when embeddings unavailable
	SharedLemmas []string `json:"shared_lemmas,omitempty"`
	Weak         bool     `json:"weak"`
	TreadWater   bool     `json:"tread_water"`
	Note         string   `json:"note"`
}

// ParagraphSentenceSummary holds compact per-sentence diagnostics for Paragraph Mode cards.
type ParagraphSentenceSummary struct {
	Index        int     `json:"index"`
	ID           string  `json:"id"`
	Text         string  `json:"text"`
	Words        int     `json:"words"`
	Concreteness float64 `json:"concreteness"` // 0 when unknown, else Brysbaert 1..5
	Spine        string  `json:"spine"`
	EndStress    bool    `json:"end_stress"`
	LinearScore  float64 `json:"linear_score"`
	SpellIssues  int     `json:"spell_issues"`
	GramIssues   int     `json:"gram_issues"`
	RareWords    int     `json:"rare_words"`
	Status       string  `json:"status"`
}

// ParagraphFeedback bundles the 5 paragraph-level banded scores and rich breakdowns.
type ParagraphFeedback struct {
	Texts           []string                   `json:"texts"`
	TotalWords      int                        `json:"total_words"`
	OverallScore    float64                    `json:"overall_score"`
	Flow            BandedScore                `json:"flow"`
	Rhythm          BandedScore                `json:"rhythm"`
	Economy         BandedScore                `json:"economy"`
	Grounding       BandedScore                `json:"grounding"`
	Mechanics       BandedScore                `json:"mechanics"`
	Sentences       []ParagraphSentenceSummary `json:"sentences"`
	Links           []ParagraphSeamLink        `json:"links,omitempty"`
	Echoes          []ParagraphEcho            `json:"echoes,omitempty"`
	Seams           []SeamIssue                `json:"seams,omitempty"`
	AvgConcreteness float64                    `json:"avg_concreteness"`
	ConcreteArc     string                     `json:"concrete_arc"`
	PrevHandoff     float64                    `json:"prev_handoff"`
	NextHandoff     float64                    `json:"next_handoff"`
	PrevNote        string                     `json:"prev_note,omitempty"`
	NextNote        string                     `json:"next_note,omitempty"`
	MechanicsNotes  []string                   `json:"mechanics_notes,omitempty"`
}

// ParagraphOption is one deterministic, live-scored structural or logical rewrite
// scoped to a sentence or multi-sentence span inside the active paragraph.
type ParagraphOption struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"` // "merge", "split", "de_echo", "reorder", "prune"
	Label        string            `json:"label"`
	Rationale    string            `json:"rationale"`
	ScopeLo      int               `json:"scope_lo"`
	ScopeHi      int               `json:"scope_hi"`
	NewSentences []string          `json:"new_sentences"`
	PreviewText  string            `json:"preview_text"`
	ScoreDelta   float64           `json:"score_delta"`
	Eval         ParagraphFeedback `json:"-"`
}

var (
	paraFlowBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Choppy"},
		{Lo: 60, Hi: 80, Tier: BandWatch, Label: "Uneven"},
		{Lo: 80, Hi: 100, Tier: BandTarget, Label: "Cohesive"},
	}
	paraRhythmBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Flat"},
		{Lo: 60, Hi: 80, Tier: BandWatch, Label: "Steady"},
		{Lo: 80, Hi: 100, Tier: BandTarget, Label: "Dynamic"},
	}
	paraEconomyBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Echoing"},
		{Lo: 60, Hi: 82, Tier: BandWatch, Label: "Trim"},
		{Lo: 82, Hi: 100, Tier: BandTarget, Label: "Tight"},
	}
	paraGroundingBands = []BandRange{
		{Lo: 0, Hi: 55, Tier: BandLow, Label: "Abstract"},
		{Lo: 55, Hi: 78, Tier: BandWatch, Label: "Mixed"},
		{Lo: 78, Hi: 100, Tier: BandTarget, Label: "Grounded"},
	}
	paraMechBands = []BandRange{
		{Lo: 0, Hi: 70, Tier: BandLow, Label: "Fix"},
		{Lo: 70, Hi: 92, Tier: BandWatch, Label: "Watch"},
		{Lo: 92, Hi: 100, Tier: BandTarget, Label: "Clean"},
	}
)

// EvaluateParagraph computes the 5-dimension paragraph evaluation (Flow & Seams,
// Rhythm Arc, Echo & Economy, Concrete/Abstract Grounding, and Mechanics Rollup)
// across all sentences of a paragraph, including cross-paragraph boundary handoffs.
func (e *Engine) EvaluateParagraph(
	ids []string,
	texts []string,
	trees []*corenlp.Tree,
	statuses []string,
	prevParaTail *corenlp.Tree,
	nextParaHead *corenlp.Tree,
	fastParse bool,
) ParagraphFeedback {
	defer prof.Span("paragraph.evaluate")()
	fb := ParagraphFeedback{
		Texts: append([]string(nil), texts...),
	}
	n := len(texts)
	if n == 0 {
		return fb
	}

	// Ensure trees are populated.
	if len(trees) != n {
		trees = make([]*corenlp.Tree, n)
	}
	for i := 0; i < n; i++ {
		if trees[i] == nil {
			if fastParse {
				trees[i] = e.ParseSentenceFast(texts[i])
			} else if e != nil {
				trees[i] = e.ParseSentence(texts[i])
			} else {
				trees[i] = corenlp.ParseFallback(texts[i])
			}
		}
	}
	if len(ids) != n {
		ids = make([]string, n)
		for i := 0; i < n; i++ {
			ids[i] = fmt.Sprintf("s%02d", i+1)
		}
	}

	var lex *lexicon.Bundle
	var emb *embed.Engine
	if e != nil {
		lex = e.Lex
		emb = e.Embed
	}

	goals := ComputeBackwardGoals(texts, trees, emb)
	fb.Seams = AnalyzeParagraphSeams(ids, texts, trees, goals, lex, emb)

	// Per-sentence summaries, concreteness, mechanics, and lemma counts.
	fb.Sentences = make([]ParagraphSentenceSummary, n)
	type lemmaTracker struct {
		count    int
		sentSet  map[int]bool
		sentIdxs []int
		words    []string
	}
	lemmaCounts := map[string]*lemmaTracker{}

	var (
		sumConc        float64
		concN          int
		totalSpell     int
		totalGramHard  int
		totalGramSoft  int
		totalRare      int
		sumLinear      float64
		endStressCount int
		spines         []string
		lengths        []int
	)

	for i := 0; i < n; i++ {
		tr := trees[i]
		lm := linear.Score(tr)
		cm := cadence.ScoreSentence(texts[i], lex)
		gr := CheckGrammar(texts[i], tr, lex)

		var spErrs int
		if e != nil && e.Spell != nil {
			sp := e.Spell.CheckSentence(texts[i])
			spErrs = len(sp.Issues)
			for _, iss := range sp.Issues {
				fb.MechanicsNotes = append(fb.MechanicsNotes, fmt.Sprintf("S%d spelling: %s", i+1, iss.Message))
			}
		}
		for _, iss := range gr.Issues {
			fb.MechanicsNotes = append(fb.MechanicsNotes, fmt.Sprintf("S%d grammar: %s", i+1, iss.Message))
		}
		var rareN int
		if e != nil && e.Ngram != nil {
			ng := e.Ngram.ScoreSentence(texts[i])
			rareN = ng.RareWords
			if rareN > 0 && len(ng.RareWordList) > 0 {
				fb.MechanicsNotes = append(fb.MechanicsNotes, fmt.Sprintf("S%d rare (1850-1950): %s", i+1, strings.Join(ng.RareWordList, ", ")))
			}
		}

		conc := sentenceConcreteness(tr, lex)
		if conc > 0 {
			sumConc += conc
			concN++
		}

		wc := cm.Words
		if wc == 0 && tr != nil {
			wc = tr.Words()
		}
		fb.TotalWords += wc
		lengths = append(lengths, wc)
		sumLinear += lm.Score
		if cm.EndStress {
			endStressCount++
		}
		spine := sentenceSpineLabel(tr)
		spines = append(spines, spine)

		totalSpell += spErrs
		totalGramHard += gr.HardCount
		totalGramSoft += gr.SoftCount
		totalRare += rareN

		stLbl := "open"
		if i < len(statuses) && statuses[i] != "" {
			stLbl = statuses[i]
		}
		fb.Sentences[i] = ParagraphSentenceSummary{
			Index:        i,
			ID:           ids[i],
			Text:         texts[i],
			Words:        wc,
			Concreteness: conc,
			Spine:        spine,
			EndStress:    cm.EndStress,
			LinearScore:  lm.Score,
			SpellIssues:  spErrs,
			GramIssues:   len(gr.Issues),
			RareWords:    rareN,
			Status:       stLbl,
		}

		// Collect content lemmas for echo detection (both within-sentence and cross-sentence).
		if tr != nil {
			for k := 1; k <= tr.N(); k++ {
				if tr.IsPunct(k) {
					continue
				}
				pos := tr.Toks[k].POS
				if !(strings.HasPrefix(pos, "NN") || strings.HasPrefix(pos, "VB") || strings.HasPrefix(pos, "JJ")) {
					continue
				}
				lem := normalizeEchoLemma(tr.Toks[k].Lemma, tr.Toks[k].Word)
				if len(lem) < 4 || echoSkip[lem] || paraEchoExtraSkip[lem] {
					continue
				}
				trck, ok := lemmaCounts[lem]
				if !ok {
					trck = &lemmaTracker{sentSet: map[int]bool{}}
					lemmaCounts[lem] = trck
				}
				trck.count++
				if !trck.sentSet[i] {
					trck.sentSet[i] = true
					trck.sentIdxs = append(trck.sentIdxs, i)
				}
				trck.words = append(trck.words, tokSurface(tr, k))
			}
		}
	}

	// Build sorted echo list: any lemma appearing >= 2 times across <= 2 sentences
	// or >= 3 times in the paragraph.
	for lem, trck := range lemmaCounts {
		if trck.count >= 3 || (trck.count == 2 && isCloseEcho(trck.sentIdxs)) {
			fb.Echoes = append(fb.Echoes, ParagraphEcho{
				Lemma:    lem,
				Count:    trck.count,
				SentIdxs: trck.sentIdxs,
				Words:    uniqueStrings(trck.words),
			})
		}
	}
	sort.Slice(fb.Echoes, func(i, j int) bool {
		if fb.Echoes[i].Count != fb.Echoes[j].Count {
			return fb.Echoes[i].Count > fb.Echoes[j].Count
		}
		return fb.Echoes[i].Lemma < fb.Echoes[j].Lemma
	})

	// 1. FLOW & SEAMS (adjacent sentence links + cross-paragraph boundaries).
	flowScore := 82.0
	var flowNotes []string
	weakLinks := 0
	treadLinks := 0
	for i := 0; i+1 < n; i++ {
		tail := tailContentLemmas(trees[i])
		open := openingLemmas(trees[i+1])
		shared := intersectMaps(tail, open)
		ov := 0.0
		if len(open) > 0 {
			ov = float64(len(shared)) / float64(len(open))
		}
		semSim := -1.0
		if emb != nil && emb.Ready() {
			v1, ok1 := emb.EmbedCached(texts[i])
			v2, ok2 := emb.EmbedCached(texts[i+1])
			if ok1 && ok2 {
				semSim = embed.Cosine(v1, v2)
			}
		}
		weak := ov == 0 && (semSim >= 0 && semSim < 0.48)
		// Even without embeddings, flag complete lexical disconnect if no shared
		// content lemma anywhere between Si and Si+1 and Si+1 lacks a demonstrative/conjunctive bridge.
		if semSim < 0 && ov == 0 {
			allI := distinctiveLemmas(trees[i])
			allNext := distinctiveLemmas(trees[i+1])
			if len(intersectMaps(allI, allNext)) == 0 && !startsWithDiscourseBridge(texts[i+1]) {
				weak = true
			}
		}
		tread := semSim >= 0.88
		note := "smooth bridge"
		if len(shared) > 0 {
			note = "bridges on: " + strings.Join(shared[:min(3, len(shared))], ", ")
		} else if startsWithDiscourseBridge(texts[i+1]) {
			note = "discourse bridge"
		}
		if tread {
			treadLinks++
			note = fmt.Sprintf("treading water (sim %.2f)", semSim)
			flowScore -= 12.0
			flowNotes = append(flowNotes, fmt.Sprintf("S%d→S%d repeats nearly the same point (sim %.2f)", i+1, i+2, semSim))
		} else if weak {
			weakLinks++
			note = "unbridged jump"
			flowScore -= 11.0
			flowNotes = append(flowNotes, fmt.Sprintf("S%d→S%d has weak given→new bridge", i+1, i+2))
		} else if len(shared) > 0 {
			flowScore += 3.5
		}
		fb.Links = append(fb.Links, ParagraphSeamLink{
			FromIdx:      i,
			ToIdx:        i + 1,
			Overlap:      ov,
			SemanticSim:  semSim,
			SharedLemmas: shared,
			Weak:         weak,
			TreadWater:   tread,
			Note:         note,
		})
	}
	// Cross-paragraph boundary awareness (e.g. catches P6→P7 seam!).
	if prevParaTail != nil && trees[0] != nil {
		ov := lemmaOverlap(tailContentLemmas(prevParaTail), openingLemmas(trees[0]))
		fb.PrevHandoff = ov
		if ov > 0 || startsWithDiscourseBridge(texts[0]) {
			fb.PrevNote = "connects cleanly from previous paragraph"
			flowScore += 3.0
		} else {
			fb.PrevNote = "fresh opener (low lexical link to previous paragraph)"
		}
	}
	if nextParaHead != nil && trees[n-1] != nil {
		ov := lemmaOverlap(tailContentLemmas(trees[n-1]), openingLemmas(nextParaHead))
		fb.NextHandoff = ov
		if ov > 0 {
			fb.NextNote = "hands off cleanly into next paragraph"
			flowScore += 3.0
		} else if n > 1 && lemmaOverlap(distinctiveLemmas(trees[n-2]), openingLemmas(nextParaHead)) > 0 {
			fb.NextNote = "next paragraph refers back to an earlier sentence rather than this paragraph's ending"
			flowScore -= 6.0
			flowNotes = append(flowNotes, "Next paragraph's opener skips past this paragraph's final sentence.")
		} else {
			fb.NextNote = "topic pivot into next paragraph"
		}
	}
	flowScore = clampScore(flowScore)
	flowTier, flowLbl := classifyBand(flowScore, paraFlowBands)
	flowSummary := fmt.Sprintf("%d/%d seams clean", max(0, len(fb.Links)-weakLinks-treadLinks), len(fb.Links))
	if len(fb.Links) == 0 {
		flowSummary = "1-sentence block"
	} else if weakLinks > 0 || treadLinks > 0 {
		flowSummary = fmt.Sprintf("%d weak · %d tread", weakLinks, treadLinks)
	}
	fb.Flow = BandedScore{
		Name:        "Flow",
		Value:       flowScore,
		BandLabel:   flowLbl,
		Tier:        flowTier,
		Bands:       paraFlowBands,
		TargetLabel: "80–100",
		Summary:     flowSummary,
		Notes:       flowNotes,
	}

	// 2. RHYTHM ARC (length variety, spine variety, landing end-stress, average linear flow).
	rhythmScore := 76.0
	var rhythmNotes []string
	var lenStrs []string
	for _, l := range lengths {
		lenStrs = append(lenStrs, fmt.Sprintf("%dw", l))
	}
	silhouette := strings.Join(lenStrs, "·")
	if n >= 2 {
		sd := stdDevInts(lengths)
		switch {
		case sd >= 4.0:
			rhythmScore += 10.0
		case sd >= 2.0:
			rhythmScore += 4.0
		default:
			rhythmScore -= 10.0
			rhythmNotes = append(rhythmNotes, fmt.Sprintf("uniform sentence lengths (%s)", silhouette))
		}
		// Penalize 3+ identical consecutive spines.
		run := 1
		for i := 1; i < len(spines); i++ {
			if spines[i] == spines[i-1] && spines[i] != "" {
				run++
				if run == 3 {
					rhythmScore -= 10.0
					rhythmNotes = append(rhythmNotes, fmt.Sprintf("repeated %s spine 3× in a row", spines[i]))
				}
			} else {
				run = 1
			}
		}
	}
	// Landing sentence punch.
	landing := fb.Sentences[n-1]
	if landing.EndStress {
		rhythmScore += 7.0
	} else if landing.Words >= 4 {
		rhythmScore -= 9.0
		rhythmNotes = append(rhythmNotes, "landing sentence ends on an unstressed syllable")
	}
	avgLin := sumLinear / float64(n)
	if avgLin < 72 {
		rhythmScore -= (72 - avgLin) * 0.4
		rhythmNotes = append(rhythmNotes, fmt.Sprintf("average Rule 10 linear score is %.0f", avgLin))
	} else if avgLin >= 85 {
		rhythmScore += 5.0
	}
	rhythmScore = clampScore(rhythmScore)
	rTier, rLbl := classifyBand(rhythmScore, paraRhythmBands)
	fb.Rhythm = BandedScore{
		Name:        "Rhythm",
		Value:       rhythmScore,
		BandLabel:   rLbl,
		Tier:        rTier,
		Bands:       paraRhythmBands,
		TargetLabel: "80–100",
		Summary:     truncUI(silhouette, 22),
		Notes:       rhythmNotes,
	}

	// 3. ECHO & ECONOMY (cross-sentence/within-sentence echoes + meta-opener check).
	econScore := 96.0
	var econNotes []string
	for _, ec := range fb.Echoes {
		pen := float64(ec.Count-1) * 7.5
		if len(ec.SentIdxs) == 1 {
			pen = 6.5 // within-sentence double like "rests on reality, and reality answers"
		}
		econScore -= pen
		var locs []string
		for _, si := range ec.SentIdxs {
			locs = append(locs, fmt.Sprintf("S%d", si+1))
		}
		econNotes = append(econNotes, fmt.Sprintf("%q ×%d (%s)", ec.Lemma, ec.Count, strings.Join(locs, ", ")))
	}
	// Check for throat-clearing setup sentence (short opener echoing into S2).
	if n >= 2 && isMetaSetupSentence(texts[0], trees[0], trees[1]) {
		econScore -= 8.0
		econNotes = append(econNotes, "S1 acts as a short meta-setup whose topic immediately repeats in S2")
	}
	// Check for bloated paragraph (> 130 words).
	if fb.TotalWords > 130 {
		econScore -= float64(fb.TotalWords-130) * 0.25
		econNotes = append(econNotes, fmt.Sprintf("dense block (%d words) — consider splitting", fb.TotalWords))
	}
	econScore = clampScore(econScore)
	eTier, eLbl := classifyBand(econScore, paraEconomyBands)
	econSum := "0 echoes"
	if len(fb.Echoes) > 0 {
		var top []string
		for _, ec := range fb.Echoes[:min(2, len(fb.Echoes))] {
			top = append(top, fmt.Sprintf("%s×%d", ec.Lemma, ec.Count))
		}
		econSum = strings.Join(top, " · ")
	}
	fb.Economy = BandedScore{
		Name:        "Economy",
		Value:       econScore,
		BandLabel:   eLbl,
		Tier:        eTier,
		Bands:       paraEconomyBands,
		TargetLabel: "82–100",
		Summary:     econSum,
		Notes:       econNotes,
	}

	// 4. CONCRETE / ABSTRACT GROUNDING ARC (Brysbaert concreteness).
	if concN > 0 {
		fb.AvgConcreteness = sumConc / float64(concN)
	}
	groundScore := 70.0
	var groundNotes []string
	if concN == 0 {
		fb.ConcreteArc = "unrated"
	} else {
		// Map average concreteness (typical treatise range 2.4..4.2) onto 0..100.
		groundScore = 40.0 + (fb.AvgConcreteness-2.2)*30.0
		firstC := fb.Sentences[0].Concreteness
		lastC := fb.Sentences[n-1].Concreteness
		maxC := 0.0
		for _, ss := range fb.Sentences {
			if ss.Concreteness > maxC {
				maxC = ss.Concreteness
			}
		}
		switch {
		case n >= 2 && firstC > 0 && lastC > 0 && lastC-firstC >= 0.45:
			fb.ConcreteArc = "abstract → concrete"
			groundScore += 10.0
			groundNotes = append(groundNotes, fmt.Sprintf("grounds claim in concrete imagery (%.2f → %.2f)", firstC, lastC))
		case n >= 2 && firstC > 0 && lastC > 0 && firstC-lastC >= 0.45:
			fb.ConcreteArc = "concrete → abstract"
			groundScore += 8.0
			groundNotes = append(groundNotes, fmt.Sprintf("moves from concrete example to principle (%.2f → %.2f)", firstC, lastC))
		case maxC >= 3.55:
			fb.ConcreteArc = "well-grounded"
			groundScore += 6.0
		case fb.AvgConcreteness < 2.85:
			fb.ConcreteArc = "all abstract"
			groundScore -= 10.0
			groundNotes = append(groundNotes, fmt.Sprintf("low physical concreteness (avg %.2f/5) — add a concrete example", fb.AvgConcreteness))
		default:
			fb.ConcreteArc = "balanced"
		}
	}
	groundScore = clampScore(groundScore)
	gTier, gLbl := classifyBand(groundScore, paraGroundingBands)
	groundSum := fb.ConcreteArc
	if fb.AvgConcreteness > 0 {
		groundSum = fmt.Sprintf("%.2f · %s", fb.AvgConcreteness, fb.ConcreteArc)
	}
	fb.Grounding = BandedScore{
		Name:        "Grounding",
		Value:       groundScore,
		BandLabel:   gLbl,
		Tier:        gTier,
		Bands:       paraGroundingBands,
		TargetLabel: "78–100",
		Summary:     truncUI(groundSum, 24),
		Notes:       groundNotes,
	}

	// 5. MECHANICS ROLLUP (Spelling + Grammar + Rare N-grams).
	mechScore := 100.0 - float64(totalSpell)*12.0 - float64(totalGramHard)*16.0 - float64(totalGramSoft)*6.0 - float64(totalRare)*5.0
	mechScore = clampScore(mechScore)
	mTier, mLbl := classifyBand(mechScore, paraMechBands)
	var mParts []string
	if totalSpell > 0 {
		mParts = append(mParts, fmt.Sprintf("%d spell", totalSpell))
	}
	if totalGramHard+totalGramSoft > 0 {
		mParts = append(mParts, fmt.Sprintf("%d gram", totalGramHard+totalGramSoft))
	}
	if totalRare > 0 {
		mParts = append(mParts, fmt.Sprintf("%d rare", totalRare))
	}
	mechSum := "0 issues"
	if len(mParts) > 0 {
		mechSum = strings.Join(mParts, " · ")
	}
	fb.Mechanics = BandedScore{
		Name:        "Mechanics",
		Value:       mechScore,
		BandLabel:   mLbl,
		Tier:        mTier,
		Bands:       paraMechBands,
		TargetLabel: "92–100",
		Summary:     mechSum,
		Notes:       fb.MechanicsNotes,
	}

	fb.OverallScore = 0.24*fb.Flow.Value + 0.22*fb.Rhythm.Value + 0.22*fb.Economy.Value + 0.14*fb.Grounding.Value + 0.18*fb.Mechanics.Value
	return fb
}

// GenerateParagraphOptions produces ranked, deterministic structural and logical
// rewrite candidates scoped to sentences [lo..hi] of the active paragraph.
func (e *Engine) GenerateParagraphOptions(
	texts []string,
	trees []*corenlp.Tree,
	baseEval ParagraphFeedback,
	lo, hi int,
	prevParaTail, nextParaHead *corenlp.Tree,
	weights WeightProfile,
) []ParagraphOption {
	defer prof.Span("paragraph.options")()
	n := len(texts)
	if n == 0 {
		return nil
	}
	if lo < 0 {
		lo = 0
	}
	if hi < lo || hi >= n {
		hi = n - 1
	}

	seen := map[string]bool{strings.Join(texts, " "): true}
	var opts []ParagraphOption
	optSeq := 0
	addOpt := func(kind, label, rationale string, sLo, sHi int, newSents []string) {
		if len(newSents) == 0 {
			return
		}
		joined := strings.Join(newSents, " ")
		if seen[joined] {
			return
		}
		seen[joined] = true
		ev := e.EvaluateParagraph(nil, newSents, nil, nil, prevParaTail, nextParaHead, true)
		optSeq++
		opts = append(opts, ParagraphOption{
			ID:           fmt.Sprintf("popt_%d_%s", optSeq, kind),
			Kind:         kind,
			Label:        label,
			Rationale:    rationale,
			ScopeLo:      sLo,
			ScopeHi:      sHi,
			NewSentences: newSents,
			PreviewText:  joined,
			ScoreDelta:   ev.OverallScore - baseEval.OverallScore,
			Eval:         ev,
		})
	}

	// 1. MERGE adjacent sentences within [lo..hi].
	for i := lo; i < hi; i++ {
		w1 := len(strings.Fields(texts[i]))
		w2 := len(strings.Fields(texts[i+1]))
		if w1+w2 > 38 {
			continue
		}
		// 1a. Anaphoric echo collapse ("... a practical answer." + "The answer rests..." -> "... a practical answer that rests...")
		if merged, shared, ok := tryAnaphoricMerge(texts[i], texts[i+1]); ok {
			ns := replaceSpan(texts, i, i+1, []string{merged})
			addOpt("merge",
				fmt.Sprintf("Merge S%d+S%d (collapse %q)", i+1, i+2, shared),
				fmt.Sprintf("Eliminates the repeated %q bridge between S%d and S%d.", shared, i+1, i+2),
				i, i+1, ns)
		}
		// 1b. Colon / semicolon merge when S_i is a concise setup (<= 14w) or combined <= 30w.
		if w1 <= 14 && !strings.HasSuffix(strings.TrimSpace(texts[i]), "?") {
			if merged, ok := tryPunctMerge(texts[i], texts[i+1], ": "); ok {
				ns := replaceSpan(texts, i, i+1, []string{merged})
				addOpt("merge",
					fmt.Sprintf("Merge S%d+S%d (colon)", i+1, i+2),
					fmt.Sprintf("Turns short setup S%d directly into S%d with a colon.", i+1, i+2),
					i, i+1, ns)
			}
		}
		if w1+w2 <= 30 && !strings.HasSuffix(strings.TrimSpace(texts[i]), "?") && !strings.HasSuffix(strings.TrimSpace(texts[i]), "!") {
			if merged, ok := tryPunctMerge(texts[i], texts[i+1], "; "); ok {
				ns := replaceSpan(texts, i, i+1, []string{merged})
				addOpt("merge",
					fmt.Sprintf("Merge S%d+S%d (semicolon)", i+1, i+2),
					fmt.Sprintf("Joins tightly paired S%d and S%d into one balanced period.", i+1, i+2),
					i, i+1, ns)
			}
		}
	}

	// 2. SPLIT heavy compound/complex sentences within [lo..hi].
	for i := lo; i <= hi; i++ {
		if len(strings.Fields(texts[i])) < 14 {
			continue
		}
		if left, right, pivot, ok := trySplitSentence(texts[i]); ok {
			ns := replaceSpan(texts, i, i, []string{left, right})
			addOpt("split",
				fmt.Sprintf("Split S%d at %q", i+1, strings.TrimSpace(pivot)),
				fmt.Sprintf("Breaks long S%d (%dw) into two crisp beats (%dw + %dw).",
					i+1, len(strings.Fields(texts[i])), len(strings.Fields(left)), len(strings.Fields(right))),
				i, i, ns)
		}
	}

	// 3. CROSS-SENTENCE & WITHIN-SENTENCE DE-ECHO (WordNet + 1850-1950 collocations).
	if e != nil && e.Lex != nil {
		deEchoAdded := 0
		for _, ec := range baseEval.Echoes {
			if deEchoAdded >= 4 {
				break
			}
			// Find secondary occurrence inside [lo..hi] (prefer the later occurrence).
			targetSent := -1
			for k := len(ec.SentIdxs) - 1; k >= 0; k-- {
				si := ec.SentIdxs[k]
				if si >= lo && si <= hi {
					targetSent = si
					break
				}
			}
			if targetSent < 0 || targetSent >= len(trees) || trees[targetSent] == nil {
				continue
			}
			tr := trees[targetSent]
			// Pick the LAST occurrence of this lemma in targetSent.
			tokIdx := -1
			for k := tr.N(); k >= 1; k-- {
				if tr.IsPunct(k) {
					continue
				}
				if normalizeEchoLemma(tr.Toks[k].Lemma, tr.Toks[k].Word) == ec.Lemma {
					tokIdx = k
					break
				}
			}
			if tokIdx <= 0 {
				continue
			}
			orig := tokSurface(tr, tokIdx)
			pos := tr.Toks[tokIdx].POS
			lem := strings.ToLower(tr.Toks[tokIdx].Lemma)
			if lem == "" {
				lem = strings.ToLower(orig)
			}
			alts := e.Lex.Alternatives(lem, orig, pos, 10)
			// Score alternatives by collocation fit + period rate, skipping any variant of the echoed lemma.
			prevW := ""
			if tokIdx > 1 {
				prevW = strings.ToLower(tokSurface(tr, tokIdx-1))
			}
			nextW := ""
			if tokIdx < tr.N() {
				nextW = strings.ToLower(tokSurface(tr, tokIdx+1))
			}
			bestWord := ""
			bestScore := -1e9
			for _, a := range alts {
				cand := strings.TrimSpace(a.Surface)
				if cand == "" || strings.Contains(cand, " ") {
					continue
				}
				if normalizeEchoLemma(a.Lemma, cand) == ec.Lemma || strings.EqualFold(cand, orig) {
					continue
				}
				sc := 0.0
				if e.Ngram != nil {
					r := e.Ngram.WordRate(cand)
					if r < 0.25 {
						continue // never introduce a rare word to fix an echo
					}
					sc += e.Ngram.CollocationFit(prevW, strings.ToLower(cand), nextW) * 40.0
					sc += math.Log10(r+1.0) * 6.0
				}
				if weights.Etym.Enabled {
					etymSc, _ := e.Lex.PhraseEtymologyScore(cand, weights.Etym.AngloBoost, weights.Etym.GreekBoost, weights.Etym.LatinPenalty)
					sc += etymSc
				}
				if sc > bestScore {
					bestScore = sc
					bestWord = matchGrammarCase(orig, cand)
				}
			}
			if bestWord != "" {
				updated := replaceTokenAt(tr, tokIdx, bestWord)
				if updated != "" && updated != texts[targetSent] {
					ns := replaceSpan(texts, targetSent, targetSent, []string{updated})
					addOpt("de_echo",
						fmt.Sprintf("De-echo S%d: %q → %q", targetSent+1, orig, bestWord),
						fmt.Sprintf("Breaks %q ×%d echo using period-attested synonym %q.", ec.Lemma, ec.Count, bestWord),
						targetSent, targetSent, ns)
					deEchoAdded++
				}
			}
		}
	}

	// 4. REORDER / INVERT LOGIC (adjacent swap inside [lo..hi]).
	for i := lo; i < hi; i++ {
		swapped := append([]string(nil), texts...)
		swapped[i], swapped[i+1] = swapped[i+1], swapped[i]
		lbl := fmt.Sprintf("Flip S%d ↔ S%d", i+1, i+2)
		rat := fmt.Sprintf("Tests reversing the order of S%d and S%d.", i+1, i+2)
		if i+1 < len(baseEval.Sentences) {
			c1 := baseEval.Sentences[i].Concreteness
			c2 := baseEval.Sentences[i+1].Concreteness
			if c1 > 0 && c2 > 0 {
				if c2-c1 >= 0.4 {
					lbl = fmt.Sprintf("Flip S%d ↔ S%d (example first)", i+1, i+2)
					rat = "Leads with the more concrete image before stating the principle (inductive)."
				} else if c1-c2 >= 0.4 {
					lbl = fmt.Sprintf("Flip S%d ↔ S%d (claim first)", i+1, i+2)
					rat = "States the principle before grounding it with the concrete image (deductive)."
				}
			}
		}
		addOpt("reorder", lbl, rat, i, i+1, swapped)
	}

	// 5. PRUNE THROAT-CLEARING SETUP (only when n >= 2 and S_i is short meta-setup inside [lo..hi]).
	if n >= 2 {
		for i := lo; i <= hi && i < n-1; i++ {
			if isMetaSetupSentence(texts[i], trees[i], trees[i+1]) {
				ns := replaceSpan(texts, i, i, nil)
				addOpt("prune",
					fmt.Sprintf("Trim setup S%d", i+1),
					fmt.Sprintf("Cuts short throat-clearing S%d (%dw) and opens directly on S%d.", i+1, len(strings.Fields(texts[i])), i+2),
					i, i+1, ns)
			}
		}
	}

	// Rank options by overall score delta (highest improvement first), keeping top 10.
	sort.SliceStable(opts, func(i, j int) bool {
		return opts[i].ScoreDelta > opts[j].ScoreDelta
	})
	if len(opts) > 10 {
		opts = opts[:10]
	}
	return opts
}

// --- Session methods for Paragraph / Multi-Sentence Mode ---

// EnterParagraphMode switches the active view to ViewParagraph and ensures
// paragraph evaluation, structural options, and live editor draft are ready.
func (s *Session) EnterParagraphMode() {
	s.View = ViewParagraph
	ids, texts, trees := s.ParagraphTexts()
	if s.ParaSelLo < 0 || s.ParaSelHi < s.ParaSelLo || s.ParaSelHi >= len(texts) {
		s.ParaSelLo = 0
		s.ParaSelHi = max(0, len(texts)-1)
	}
	s.refreshParagraphMode(ids, texts, trees)
	s.StatusMsg = fmt.Sprintf("Paragraph Mode · P%d (%d sentences selected: %s)", s.ParaPos+1, s.ParaSelHi-s.ParaSelLo+1, s.ParaSelectionLabel())
}

func (s *Session) resetParaSelection() {
	sents := s.ActiveBlockSentences()
	s.ParaSelLo = 0
	s.ParaSelHi = max(0, len(sents)-1)
	s.ParaHoverOptID = ""
	s.ParaHoverEval = nil
	s.ParaDraftDirty = false
	s.ParaDraftEval = nil
}

// ParaSelectionLabel returns a compact label for the active sentence span ("All (S1–S3)", "S1–S2", "S2").
func (s *Session) ParaSelectionLabel() string {
	n := len(s.ActiveBlockSentences())
	if n == 0 {
		return "none"
	}
	lo, hi := s.paraSpanBounds(n)
	if lo == 0 && hi == n-1 && n > 1 {
		return fmt.Sprintf("All (S1–S%d)", n)
	}
	if lo == hi {
		return fmt.Sprintf("S%d", lo+1)
	}
	return fmt.Sprintf("S%d–S%d", lo+1, hi+1)
}

func (s *Session) paraSpanBounds(n int) (int, int) {
	if n <= 0 {
		return 0, -1
	}
	lo, hi := s.ParaSelLo, s.ParaSelHi
	if lo < 0 || lo >= n {
		lo = 0
	}
	if hi < lo || hi >= n {
		hi = n - 1
	}
	return lo, hi
}

func (s *Session) neighborParaTrees() (prevTail, nextHead *corenlp.Tree) {
	if s.Snapshot == nil || len(s.ProseBlocks) == 0 {
		return nil, nil
	}
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	if s.ParaPos > 0 {
		pb := blocks[s.ProseBlocks[s.ParaPos-1]]
		ps := s.Store.BlockSentences(pb)
		if len(ps) > 0 {
			last := ps[len(ps)-1]
			txt := last.Text
			if st, ok := s.Store.States[last.ID]; ok && st.CurrentText != "" {
				txt = st.CurrentText
			}
			prevTail = s.Engine.ParseSentenceFast(txt)
		}
	}
	if s.ParaPos+1 < len(s.ProseBlocks) {
		nb := blocks[s.ProseBlocks[s.ParaPos+1]]
		ns := s.Store.BlockSentences(nb)
		if len(ns) > 0 {
			first := ns[0]
			txt := first.Text
			if st, ok := s.Store.States[first.ID]; ok && st.CurrentText != "" {
				txt = st.CurrentText
			}
			nextHead = s.Engine.ParseSentenceFast(txt)
		}
	}
	return prevTail, nextHead
}

func (s *Session) refreshParagraphMode(ids, texts []string, trees []*corenlp.Tree) {
	n := len(texts)
	if n == 0 {
		s.ParaEval = nil
		s.ParaOptions = nil
		s.ParaDraft = ""
		s.ParaDraftEval = nil
		s.ParaDraftDirty = false
		return
	}
	lo, hi := s.paraSpanBounds(n)
	s.ParaSelLo, s.ParaSelHi = lo, hi

	// Always keep ParaDraft synced with the current span when not dirty.
	s.ParaDraft = strings.Join(texts[lo:hi+1], " ")
	s.ParaDraftScopeLo, s.ParaDraftScopeHi = lo, hi
	s.ParaDraftDirty = false
	s.ParaDraftEval = nil
	s.ParaHoverOptID = ""
	s.ParaHoverEval = nil

	// Only run full paragraph evaluation + option generation when in Paragraph Mode
	// (or when a paragraph detail tab is open) so Sentence Mode stays snappy.
	if s.View != ViewParagraph && !strings.HasPrefix(s.DetailActive, "para_") {
		return
	}
	statuses := make([]string, n)
	for i, id := range ids {
		if st, ok := s.Store.States[id]; ok {
			statuses[i] = st.Status
		}
	}
	prevTail, nextHead := s.neighborParaTrees()
	ev := s.Engine.EvaluateParagraph(ids, texts, trees, statuses, prevTail, nextHead, false)
	s.ParaEval = &ev
	s.ParaOptions = s.Engine.GenerateParagraphOptions(texts, trees, ev, lo, hi, prevTail, nextHead, s.Store.Weights)
}

// SelectParaSentence clicks a sentence body in Paragraph Mode: focuses that
// single sentence (matching the word-lattice single-click mental model).
func (s *Session) SelectParaSentence(idx int) {
	ids, texts, trees := s.ParagraphTexts()
	if idx < 0 || idx >= len(texts) {
		return
	}
	s.SentIdx = idx
	s.ParaSelLo = idx
	s.ParaSelHi = idx
	s.refreshParagraphMode(ids, texts, trees)
	s.StatusMsg = fmt.Sprintf("Focused S%d · click another checkbox to select a multi-sentence range.", idx+1)
}

// ToggleParaSentenceCheckbox extends or toggles a multi-sentence range when
// clicking a sentence's integrated checkbox in Paragraph Mode.
func (s *Session) ToggleParaSentenceCheckbox(idx int) {
	ids, texts, trees := s.ParagraphTexts()
	n := len(texts)
	if idx < 0 || idx >= n {
		return
	}
	lo, hi := s.paraSpanBounds(n)
	switch {
	case lo == hi && lo == idx:
		// Toggle full paragraph when re-clicking the sole selected sentence checkbox.
		s.ParaSelLo, s.ParaSelHi = 0, n-1
	case lo == 0 && hi == n-1 && n > 1:
		// Starting a sub-range from full-paragraph selection: anchor at idx.
		s.ParaSelLo, s.ParaSelHi = idx, idx
	case idx < lo:
		s.ParaSelLo = idx
	case idx > hi:
		s.ParaSelHi = idx
	case idx == lo && lo < hi:
		s.ParaSelLo = lo + 1
	case idx == hi && hi > lo:
		s.ParaSelHi = hi - 1
	default:
		s.ParaSelLo, s.ParaSelHi = idx, idx
	}
	s.SentIdx = s.ParaSelLo
	s.refreshParagraphMode(ids, texts, trees)
	s.StatusMsg = fmt.Sprintf("Selected %s in P%d (%d structural suggestions).", s.ParaSelectionLabel(), s.ParaPos+1, len(s.ParaOptions))
}

// SelectAllParaSentences selects the full paragraph [0..n-1] in Paragraph Mode.
func (s *Session) SelectAllParaSentences() {
	ids, texts, trees := s.ParagraphTexts()
	if len(texts) == 0 {
		return
	}
	s.ParaSelLo = 0
	s.ParaSelHi = len(texts) - 1
	s.refreshParagraphMode(ids, texts, trees)
}

// HoverParaOption previews a structural paragraph suggestion live on the 5 gauges.
func (s *Session) HoverParaOption(optID string) {
	if s.ParaHoverOptID == optID {
		return
	}
	for i := range s.ParaOptions {
		if s.ParaOptions[i].ID == optID {
			ev := s.ParaOptions[i].Eval
			s.ParaHoverOptID = optID
			s.ParaHoverEval = &ev
			return
		}
	}
}

// ClearParaHover clears any active structural option hover preview.
func (s *Session) ClearParaHover() {
	s.ParaHoverOptID = ""
	s.ParaHoverEval = nil
}

// ApplyParaOption commits a clicked ParagraphOption as a rewrite_paragraph decision node.
func (s *Session) ApplyParaOption(optID string) {
	blk := s.ActiveBlock()
	if blk == nil {
		return
	}
	var chosen *ParagraphOption
	for i := range s.ParaOptions {
		if s.ParaOptions[i].ID == optID {
			chosen = &s.ParaOptions[i]
			break
		}
	}
	if chosen == nil || len(chosen.NewSentences) == 0 {
		return
	}
	s.commitParagraphSentences(chosen.NewSentences, chosen.Kind, chosen.Label)
}

// UpdateParaDraft updates the live multi-sentence editor text and recomputes
// live preview scores across the entire paragraph immediately.
func (s *Session) UpdateParaDraft(draft string) {
	s.ParaDraft = draft
	_, texts, _ := s.ParagraphTexts()
	if len(texts) == 0 {
		return
	}
	lo, hi := s.ParaDraftScopeLo, s.ParaDraftScopeHi
	if lo < 0 || hi < lo || hi >= len(texts) {
		lo, hi = s.paraSpanBounds(len(texts))
	}
	origSpan := strings.Join(texts[lo:hi+1], " ")
	trimmed := strings.TrimSpace(draft)
	if trimmed == "" || trimmed == origSpan {
		s.ParaDraftDirty = false
		s.ParaDraftEval = nil
		return
	}
	s.ParaDraftDirty = true
	newSpan := SplitSentences(trimmed)
	if len(newSpan) == 0 {
		newSpan = []string{trimmed}
	}
	candSents := replaceSpan(texts, lo, hi, newSpan)
	prevTail, nextHead := s.neighborParaTrees()
	ev := s.Engine.EvaluateParagraph(nil, candSents, nil, nil, prevTail, nextHead, true)
	s.ParaDraftEval = &ev
}

// ApplyParaDraft commits the live multi-sentence editor buffer to the paragraph.
func (s *Session) ApplyParaDraft() {
	trimmed := strings.TrimSpace(s.ParaDraft)
	if trimmed == "" {
		return
	}
	_, texts, _ := s.ParagraphTexts()
	if len(texts) == 0 {
		return
	}
	lo, hi := s.ParaDraftScopeLo, s.ParaDraftScopeHi
	if lo < 0 || hi < lo || hi >= len(texts) {
		lo, hi = s.paraSpanBounds(len(texts))
	}
	newSpan := SplitSentences(trimmed)
	if len(newSpan) == 0 {
		newSpan = []string{trimmed}
	}
	candSents := replaceSpan(texts, lo, hi, newSpan)
	if strings.Join(candSents, " ") == strings.Join(texts, " ") {
		s.ParaDraftDirty = false
		s.ParaDraftEval = nil
		return
	}
	s.commitParagraphSentences(candSents, "direct_edit", fmt.Sprintf("Edited %s (%d → %d sentences)", s.ParaSelectionLabel(), len(texts), len(candSents)))
}

// ResetParaDraft discards unsaved edits in the multi-sentence editor box.
func (s *Session) ResetParaDraft() {
	_, texts, _ := s.ParagraphTexts()
	if len(texts) == 0 {
		return
	}
	lo, hi := s.paraSpanBounds(len(texts))
	s.ParaDraft = strings.Join(texts[lo:hi+1], " ")
	s.ParaDraftDirty = false
	s.ParaDraftEval = nil
}

// CanUndoParagraphEdit reports whether the active paragraph has a prior
// sentence structure to revert to.
func (s *Session) CanUndoParagraphEdit() bool {
	blk := s.ActiveBlock()
	if blk == nil || s.Store == nil {
		return false
	}
	bs, ok := s.Store.BlockStates[blk.ID]
	return ok && len(bs.Sentences) > 0
}

// UndoParagraphEdit reverts the last rewrite_paragraph op on the active paragraph.
func (s *Session) UndoParagraphEdit() {
	blk := s.ActiveBlock()
	if blk == nil || s.Store == nil {
		return
	}
	bs, ok := s.Store.BlockStates[blk.ID]
	if !ok || len(bs.Sentences) == 0 {
		s.StatusMsg = "No paragraph restructure to undo on this block."
		return
	}
	var prev []string
	if len(bs.PrevSentences) > 0 {
		prev = append([]string(nil), bs.PrevSentences[len(bs.PrevSentences)-1]...)
		bs.PrevSentences = bs.PrevSentences[:len(bs.PrevSentences)-1]
	} else {
		for _, ss := range blk.Sentences {
			prev = append(prev, ss.Text)
		}
	}
	if len(prev) == 0 {
		return
	}
	// Commit restore node (popping the extra undo entry that applyNode pushes).
	beforeLen := len(bs.PrevSentences)
	s.commitParagraphSentences(prev, "undo_paragraph", "Reverted previous paragraph edit")
	if len(bs.PrevSentences) > beforeLen {
		bs.PrevSentences = bs.PrevSentences[:beforeLen]
	}
}

func (s *Session) commitParagraphSentences(newSents []string, kind, label string) {
	blk := s.ActiveBlock()
	if blk == nil || len(newSents) == 0 {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   blk.ID,
		SentID:    "",
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "rewrite_paragraph",
		Text:      strings.Join(newSents, " "),
		Sentences: append([]string(nil), newSents...),
		Note:      fmt.Sprintf("[%s] %s", kind, label),
	})
	s.SentIdx = min(s.SentIdx, len(newSents)-1)
	if s.SentIdx < 0 {
		s.SentIdx = 0
	}
	s.ParaSelLo = 0
	s.ParaSelHi = len(newSents) - 1
	s.refreshParagraph()
	s.StatusMsg = fmt.Sprintf("Applied %s (%d sentences in P%d).", label, len(newSents), s.ParaPos+1)
}

// ZoomToSentenceLattice switches from Paragraph Mode down into Sentence Mode
// (ViewLattice) focused on sentence idx.
func (s *Session) ZoomToSentenceLattice(idx int) {
	sents := s.ActiveBlockSentences()
	if idx < 0 || idx >= len(sents) {
		return
	}
	s.SentIdx = idx
	s.View = ViewLattice
	if strings.HasPrefix(s.DetailActive, "para_") {
		s.CloseAllDetails()
	}
	s.refreshParagraph()
	s.StatusMsg = fmt.Sprintf("Zoomed to S%d in Sentence Lattice.", idx+1)
}

// ActiveParaFeedback returns the live preview ParagraphFeedback (hover > draft > committed)
// along with a badge label when showing a live preview.
func (s *Session) ActiveParaFeedback() (*ParagraphFeedback, string) {
	if s.ParaHoverEval != nil {
		return s.ParaHoverEval, "preview"
	}
	if s.ParaDraftDirty && s.ParaDraftEval != nil {
		return s.ParaDraftEval, "draft"
	}
	return s.ParaEval, ""
}

// --- Pure-Go Structural Transform Helpers ---

func replaceSpan(sents []string, lo, hi int, repl []string) []string {
	out := make([]string, 0, len(sents)-(hi-lo+1)+len(repl))
	out = append(out, sents[:lo]...)
	out = append(out, repl...)
	out = append(out, sents[hi+1:]...)
	return out
}

// tryAnaphoricMerge detects when s2 opens with "The <X> ..." / "This <X> ..." /
// "That <X> ..." / "Such <X> ..." echoing a noun near the end of s1 (e.g.,
// "That question has a practical answer." + "The answer rests on reality...")
// and collapses the repeated bridge into a tight relative clause ("... that rests on reality...").
func tryAnaphoricMerge(s1, s2 string) (merged string, shared string, ok bool) {
	t1 := strings.TrimSpace(s1)
	t2 := strings.TrimSpace(s2)
	if t1 == "" || t2 == "" || strings.HasSuffix(t1, "?") || strings.HasSuffix(t1, "!") {
		return "", "", false
	}
	body1 := strings.TrimRight(t1, ".")
	f1 := strings.Fields(body1)
	f2 := strings.Fields(t2)
	if len(f1) < 3 || len(f2) < 4 {
		return "", "", false
	}
	det := strings.ToLower(strings.Trim(f2[0], `"'“‘(`))
	if det != "the" && det != "this" && det != "that" && det != "those" && det != "these" && det != "such" {
		return "", "", false
	}
	noun2 := strings.ToLower(strings.Trim(f2[1], ".,;:!?\"'”’)"))
	if len(noun2) < 3 || echoSkip[noun2] {
		return "", "", false
	}
	// Check if s1 ends with noun2 (last 1-2 words).
	last1 := strings.ToLower(strings.Trim(f1[len(f1)-1], ".,;:!?\"'”’)"))
	if last1 != noun2 {
		return "", "", false
	}
	rest2 := strings.Join(f2[2:], " ")
	if rest2 == "" {
		return "", "", false
	}
	// Keep existing capitalization only for proper nouns / "I"; otherwise lowercase first word of rest2.
	rest2 = lowerLeadingUnlessProper(rest2)
	return body1 + " that " + rest2, noun2, true
}

func tryPunctMerge(s1, s2, sep string) (string, bool) {
	t1 := strings.TrimSpace(s1)
	t2 := strings.TrimSpace(s2)
	if t1 == "" || t2 == "" {
		return "", false
	}
	body1 := strings.TrimRight(t1, ".")
	if body1 == t1 { // did not end in period
		return "", false
	}
	return body1 + sep + lowerLeadingUnlessProper(t2), true
}

func trySplitSentence(s string) (left, right, pivot string, ok bool) {
	// Prefer balanced coordinate/semicolon pivots nearest the middle of the sentence.
	pivots := []string{"; ", " — ", ", and ", ", but ", ", yet ", ", so "}
	mid := len(s) / 2
	bestDist := 1 << 30
	bestIdx := -1
	bestPiv := ""
	for _, p := range pivots {
		offset := 0
		for {
			idx := strings.Index(s[offset:], p)
			if idx < 0 {
				break
			}
			absIdx := offset + idx
			lPart := strings.TrimSpace(s[:absIdx])
			rPart := strings.TrimSpace(s[absIdx+len(p):])
			if len(strings.Fields(lPart)) >= 5 && len(strings.Fields(rPart)) >= 5 {
				dist := absInt(absIdx - mid)
				if dist < bestDist {
					bestDist = dist
					bestIdx = absIdx
					bestPiv = p
				}
			}
			offset = absIdx + len(p)
		}
	}
	if bestIdx < 0 {
		return "", "", "", false
	}
	l := strings.TrimSpace(s[:bestIdx])
	r := strings.TrimSpace(s[bestIdx+len(bestPiv):])
	if !strings.HasSuffix(l, ".") && !strings.HasSuffix(l, "?") && !strings.HasSuffix(l, "!") {
		l += "."
	}
	r = upperLeading(r)
	return l, r, bestPiv, true
}

func replaceTokenAt(t *corenlp.Tree, idx int, repl string) string {
	if t == nil || idx < 1 || idx > t.N() {
		return ""
	}
	parts := make([]string, t.N())
	for i := 1; i <= t.N(); i++ {
		if i == idx {
			parts[i-1] = repl
		} else {
			parts[i-1] = tokSurface(t, i)
		}
	}
	// Rejoin tokens with clean English punctuation spacing.
	var sb strings.Builder
	for i, p := range parts {
		if i > 0 && !noSpaceBeforePunct(p) && !noSpaceAfterPunct(parts[i-1]) {
			sb.WriteByte(' ')
		}
		sb.WriteString(p)
	}
	return sb.String()
}

func noSpaceBeforePunct(tok string) bool {
	if tok == "" {
		return false
	}
	switch tok {
	case ".", ",", ";", ":", "!", "?", ")", "]", "”", "’", "'s", "n't", "'re", "'ve", "'ll", "'d", "'m":
		return true
	}
	return false
}

func noSpaceAfterPunct(tok string) bool {
	return tok == "(" || tok == "[" || tok == "“" || tok == "‘"
}

func sentenceConcreteness(t *corenlp.Tree, lex *lexicon.Bundle) float64 {
	if t == nil || lex == nil || len(lex.Concreteness) == 0 {
		return 0
	}
	sum := 0.0
	cnt := 0
	for i := 1; i <= t.N(); i++ {
		if t.IsPunct(i) {
			continue
		}
		pos := t.Toks[i].POS
		if !(strings.HasPrefix(pos, "NN") || strings.HasPrefix(pos, "VB") || strings.HasPrefix(pos, "JJ")) {
			continue
		}
		w := strings.ToLower(tokSurface(t, i))
		lem := strings.ToLower(t.Toks[i].Lemma)
		if c, ok := lex.Concreteness[w]; ok {
			sum += c
			cnt++
		} else if c, ok := lex.Concreteness[lem]; ok {
			sum += c
			cnt++
		}
	}
	if cnt == 0 {
		return 0
	}
	return sum / float64(cnt)
}

func sentenceSpineLabel(t *corenlp.Tree) string {
	if t == nil || t.N() == 0 {
		return ""
	}
	// Simple structural opener classification for rhythm variety checks.
	pos1 := t.Toks[1].POS
	w1 := strings.ToLower(tokSurface(t, 1))
	switch {
	case pos1 == "IN" || w1 == "when" || w1 == "while" || w1 == "if" || w1 == "although" || w1 == "because" || w1 == "once" || w1 == "until":
		return "subord-opener"
	case pos1 == "RB" || pos1 == "CC":
		return "pivot-opener"
	case pos1 == "PRP" || pos1 == "DT" || strings.HasPrefix(pos1, "NN"):
		return "SVO"
	default:
		return pos1
	}
}

func tailContentLemmas(t *corenlp.Tree) map[string]bool {
	out := map[string]bool{}
	if t == nil || t.N() == 0 {
		return out
	}
	start := max(1, t.N()-7)
	for i := start; i <= t.N(); i++ {
		if t.IsPunct(i) {
			continue
		}
		p := t.Toks[i].POS
		if !(strings.HasPrefix(p, "NN") || strings.HasPrefix(p, "VB") || strings.HasPrefix(p, "JJ")) {
			continue
		}
		l := normalizeEchoLemma(t.Toks[i].Lemma, t.Toks[i].Word)
		if len(l) < 3 || echoSkip[l] {
			continue
		}
		out[l] = true
	}
	return out
}

func intersectMaps(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if b[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func lemmaOverlap(a, b map[string]bool) float64 {
	if len(b) == 0 {
		return 0
	}
	return float64(len(intersectMaps(a, b))) / float64(len(b))
}

func startsWithDiscourseBridge(s string) bool {
	f := strings.Fields(strings.ToLower(strings.TrimLeft(strings.TrimSpace(s), `"'“‘(`)))
	if len(f) == 0 {
		return false
	}
	w := strings.TrimRight(f[0], ",;:")
	switch w {
	case "that", "this", "these", "those", "it", "they", "he", "she", "yet", "but", "however",
		"therefore", "thus", "moreover", "likewise", "consequently", "still", "instead", "again", "such":
		return true
	}
	return false
}

func isMetaSetupSentence(s string, t1, t2 *corenlp.Tree) bool {
	ws := strings.Fields(strings.TrimSpace(s))
	if len(ws) == 0 || len(ws) > 10 || strings.HasSuffix(strings.TrimSpace(s), "?") {
		return false
	}
	ls := strings.ToLower(strings.TrimSpace(s))
	metaPrefix := strings.HasPrefix(ls, "that question ") ||
		strings.HasPrefix(ls, "this question ") ||
		strings.HasPrefix(ls, "there is a ") ||
		strings.HasPrefix(ls, "here is ") ||
		strings.HasPrefix(ls, "the point is ") ||
		strings.HasPrefix(ls, "this raises ")
	if !metaPrefix {
		return false
	}
	if t1 != nil && t2 != nil {
		return len(intersectMaps(distinctiveLemmas(t1), openingLemmas(t2))) > 0
	}
	return true
}

func normalizeEchoLemma(lemma, word string) string {
	l := strings.ToLower(strings.TrimSpace(lemma))
	if l == "" {
		l = strings.ToLower(strings.Trim(word, ".,;:!?\"'()[]{}“”‘’"))
	}
	// Strip simple plural/3sg -s when ParseFallback left surface form in lemma.
	if len(l) > 4 && strings.HasSuffix(l, "s") && !strings.HasSuffix(l, "ss") && !strings.HasSuffix(l, "us") && !strings.HasSuffix(l, "is") {
		l = strings.TrimSuffix(l, "s")
	}
	return l
}

var paraEchoExtraSkip = map[string]bool{
	"be": true, "do": true, "go": true, "say": true, "get": true, "see": true, "know": true,
	"people": true, "person": true, "thing": true, "time": true, "way": true, "life": true,
	"work": true, "good": true, "same": true, "first": true, "every": true, "both": true,
	"human": true, "world": true,
}

func isCloseEcho(sentIdxs []int) bool {
	if len(sentIdxs) == 1 {
		return true // repeated twice inside the same sentence
	}
	for i := 1; i < len(sentIdxs); i++ {
		if sentIdxs[i]-sentIdxs[i-1] <= 1 {
			return true
		}
	}
	return false
}

func stdDevInts(xs []int) float64 {
	if len(xs) < 2 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += float64(x)
	}
	mean := sum / float64(len(xs))
	varSq := 0.0
	for _, x := range xs {
		d := float64(x) - mean
		varSq += d * d
	}
	return math.Sqrt(varSq / float64(len(xs)))
}

func clampScore(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func lowerLeadingUnlessProper(s string) string {
	rs := []rune(s)
	if len(rs) == 0 {
		return s
	}
	// Keep "I" or "I'..." capitalized.
	if rs[0] == 'I' && (len(rs) == 1 || rs[1] == ' ' || rs[1] == '\'' || rs[1] == '’') {
		return s
	}
	rs[0] = unicode.ToLower(rs[0])
	return string(rs)
}

func upperLeading(s string) string {
	rs := []rune(s)
	if len(rs) == 0 {
		return s
	}
	rs[0] = unicode.ToUpper(rs[0])
	return string(rs)
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
