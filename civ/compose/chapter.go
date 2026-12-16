package main

import (
	"fmt"
	"sort"
	"strings"

	"po/civ/sys/corenlp"
	"po/civ/sys/embed"
	"po/civ/sys/prof"
)

// ChapterParaRow summarizes one prose paragraph inside the Chapter Mode heatmap.
type ChapterParaRow struct {
	ParaPos      int               `json:"para_pos"`
	BlockIdx     int               `json:"block_idx"`
	BlockID      string            `json:"block_id"`
	Heading      string            `json:"heading,omitempty"`
	Done         bool              `json:"done"`
	SentCount    int               `json:"sent_count"`
	Words        int               `json:"words"`
	Overall      float64           `json:"overall"`
	Concreteness float64           `json:"concreteness"`
	Gist         string            `json:"gist"`
	FullText     string            `json:"full_text"`
	Sentences    []string          `json:"sentences"`
	Eval         ParagraphFeedback `json:"-"`
	CanMergeNext bool              `json:"can_merge_next"`
	CanMoveUp    bool              `json:"can_move_up"`
	CanMoveDown  bool              `json:"can_move_down"`
}

// ChapterTransition describes the inter-paragraph seam from ParaPos to ParaPos+1.
type ChapterTransition struct {
	FromPos     int     `json:"from_pos"`
	ToPos       int     `json:"to_pos"`
	SameSection bool    `json:"same_section"`
	Overlap     float64 `json:"overlap"`
	SemanticSim float64 `json:"semantic_sim"` // -1 when embeddings unavailable
	Weak        bool    `json:"weak"`
	SkippedEnd  bool    `json:"skipped_end"`
	Note        string  `json:"note"`
}

// ChapterRedundancy flags two non-adjacent (or adjacent) paragraphs making closely overlapping points.
type ChapterRedundancy struct {
	PosA         int      `json:"pos_a"`
	PosB         int      `json:"pos_b"`
	Similarity   float64  `json:"similarity"`
	SharedTerms  []string `json:"shared_terms,omitempty"`
	Message      string   `json:"message"`
}

// ChapterConcept tracks where a key domain term appears across the chapter.
type ChapterConcept struct {
	Lemma    string `json:"lemma"`
	Count    int    `json:"count"`
	FirstPos int    `json:"first_pos"`
	LastPos  int    `json:"last_pos"`
	ParaSpan int    `json:"para_span"`
}

// ChapterSuggestion is one actionable chapter-level structural or editorial move.
type ChapterSuggestion struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"` // "merge_para", "split_para", "redundancy", "transition"
	Label       string   `json:"label"`
	Rationale   string   `json:"rationale"`
	ParaPos     int      `json:"para_pos"`
	OtherPos    int      `json:"other_pos"`   // for redundancy/merge/transition
	SplitAfter  int      `json:"split_after"` // 0-based sentence index for split_para
	SharedTerms []string `json:"shared_terms,omitempty"`
}

// ChapterPreviewBlock is one visual block inside the scrollable, selectable
// Full-Chapter Preview triggered by checking editorial suggestion preview boxes.
type ChapterPreviewBlock struct {
	Kind          string   // "heading", "raw", "bullet_list", "numbered_list", "blockquote", "normal", "merged", "split_head", "split_divider", "split_added", "seam_divider"
	ParaPos       int      // 0-based prose paragraph index (-1 for headings/raw/lists/quotes/dividers)
	Label         string   // e.g. "P4 + P5", "P7 (part 1)", "P7 (new block)"
	Badge         string   // e.g. "−¶ break removed (P4 + P5 merged)" or "+¶ new paragraph break after S4"
	Text          string   // primary text (heading, raw, blockquote, normal, split_head, split_added)
	ListItems     []string // for bullet_list / numbered_list: cleaned item lines
	MergedParts   []string // for Kind=="merged": original paragraph texts joined with inline displacement markers
	MergedLabels  []string // for Kind=="merged": e.g. ["P4", "P5"]
	RepriseBadge  string   // non-empty when paragraph is part of a checked reprise suggestion
	RepriseTerms  []string // shared terms to highlight in amber inside this block
	SeamHighlight string   // "tail" or "head" when adjacent to a checked seam suggestion
	TailSentence  string   // final sentence for SeamHighlight=="tail"
	HeadSentence  string   // opening sentence for SeamHighlight=="head"
}

// ChapterPreview holds the projected full-chapter preview blocks and summary counts.
type ChapterPreview struct {
	CheckedCount     int
	StructuralCount  int // number of checked merge_para / split_para suggestions that can be batch-applied
	Blocks           []ChapterPreviewBlock
}

// ChapterFeedback bundles the 5 chapter-level banded gauges, per-paragraph
// heatmap rows, inter-paragraph transitions, redundancy pairs, concept arc,
// and actionable structural suggestions.
type ChapterFeedback struct {
	Chapter       string              `json:"chapter"`
	TotalParas    int                 `json:"total_paras"`
	DoneParas     int                 `json:"done_paras"`
	TotalSents    int                 `json:"total_sents"`
	TotalWords    int                 `json:"total_words"`
	OverallScore  float64             `json:"overall_score"`
	Flow          BandedScore         `json:"flow"`
	Pacing        BandedScore         `json:"pacing"`
	Redundancy    BandedScore         `json:"redundancy"`
	Grounding     BandedScore         `json:"grounding"`
	Mechanics     BandedScore         `json:"mechanics"`
	Rows          []ChapterParaRow    `json:"rows"`
	Transitions   []ChapterTransition `json:"transitions,omitempty"`
	Redundancies  []ChapterRedundancy `json:"redundancies,omitempty"`
	Concepts      []ChapterConcept    `json:"concepts,omitempty"`
	Suggestions   []ChapterSuggestion `json:"suggestions,omitempty"`
	AbstractRuns  []string            `json:"abstract_runs,omitempty"`
	MechanicsList []string            `json:"mechanics_list,omitempty"`
}

var (
	chapFlowBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Fragmented"},
		{Lo: 60, Hi: 80, Tier: BandWatch, Label: "Uneven"},
		{Lo: 80, Hi: 100, Tier: BandTarget, Label: "Cohesive"},
	}
	chapPacingBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Lopsided"},
		{Lo: 60, Hi: 80, Tier: BandWatch, Label: "Mixed"},
		{Lo: 80, Hi: 100, Tier: BandTarget, Label: "Balanced"},
	}
	chapRedundBands = []BandRange{
		{Lo: 0, Hi: 60, Tier: BandLow, Label: "Overlapping"},
		{Lo: 60, Hi: 82, Tier: BandWatch, Label: "Reprises"},
		{Lo: 82, Hi: 100, Tier: BandTarget, Label: "Distinct"},
	}
	chapGroundBands = []BandRange{
		{Lo: 0, Hi: 55, Tier: BandLow, Label: "Abstract"},
		{Lo: 55, Hi: 78, Tier: BandWatch, Label: "Mixed"},
		{Lo: 78, Hi: 100, Tier: BandTarget, Label: "Grounded"},
	}
	chapMechBands = []BandRange{
		{Lo: 0, Hi: 70, Tier: BandLow, Label: "Fix"},
		{Lo: 70, Hi: 92, Tier: BandWatch, Label: "Watch"},
		{Lo: 92, Hi: 100, Tier: BandTarget, Label: "Clean"},
	}
)

// EvaluateChapter analyzes all prose paragraphs of the active chapter, returning
// the 5 chapter-level banded gauges, per-paragraph heatmap rows, inter-paragraph
// transitions, redundancy pairs, concept arc, and chapter-level structural suggestions.
func (s *Session) EvaluateChapter() ChapterFeedback {
	defer prof.Span("chapter.evaluate")()
	cf := ChapterFeedback{Chapter: s.Chapter}
	if s.Snapshot == nil || s.Store == nil || len(s.ProseBlocks) == 0 {
		return cf
	}
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	n := len(s.ProseBlocks)
	cf.TotalParas = n

	// Pre-collect per-paragraph texts, sentence trees, and statuses.
	paraTexts := make([][]string, n)
	paraIDs := make([][]string, n)
	paraTrees := make([][]*corenlp.Tree, n)
	paraStatuses := make([][]string, n)
	paraJoined := make([]string, n)
	paraLemmas := make([]map[string]bool, n)

	type conceptTrack struct {
		count    int
		firstPos int
		lastPos  int
		paraSet  map[int]bool
	}
	concepts := map[string]*conceptTrack{}

	for p, blkIdx := range s.ProseBlocks {
		blk := blocks[blkIdx]
		sents := s.Store.BlockSentences(blk)
		ids := make([]string, len(sents))
		txts := make([]string, len(sents))
		trs := make([]*corenlp.Tree, len(sents))
		sts := make([]string, len(sents))
		lemSet := map[string]bool{}
		for i, ss := range sents {
			ids[i] = ss.ID
			t := ss.Text
			stLbl := "open"
			if st, ok := s.Store.States[ss.ID]; ok {
				if st.CurrentText != "" {
					t = st.CurrentText
				}
				if st.Status != "" {
					stLbl = st.Status
				}
			}
			txts[i] = t
			trs[i] = s.Engine.ParseSentenceFast(t)
			sts[i] = stLbl
			if trs[i] != nil {
				for k := 1; k <= trs[i].N(); k++ {
					if trs[i].IsPunct(k) {
						continue
					}
					pos := trs[i].Toks[k].POS
					if !(strings.HasPrefix(pos, "NN") || strings.HasPrefix(pos, "VB") || strings.HasPrefix(pos, "JJ")) {
						continue
					}
					lem := normalizeEchoLemma(trs[i].Toks[k].Lemma, trs[i].Toks[k].Word)
					if len(lem) < 4 || echoSkip[lem] || paraEchoExtraSkip[lem] {
						continue
					}
					lemSet[lem] = true
					ct, ok := concepts[lem]
					if !ok {
						ct = &conceptTrack{firstPos: p, lastPos: p, paraSet: map[int]bool{}}
						concepts[lem] = ct
					}
					ct.count++
					ct.lastPos = p
					ct.paraSet[p] = true
				}
			}
		}
		paraIDs[p] = ids
		paraTexts[p] = txts
		paraTrees[p] = trs
		paraStatuses[p] = sts
		paraJoined[p] = strings.Join(txts, " ")
		paraLemmas[p] = lemSet
	}

	// Prefetch paragraph embeddings asynchronously if BGE is ready.
	var paraVecs [][]float32
	if s.Engine != nil && s.Engine.Embed != nil && s.Engine.Embed.Ready() {
		paraVecs = make([][]float32, n)
		var misses []string
		for p := 0; p < n; p++ {
			if v, ok := s.Engine.Embed.EmbedCached(paraJoined[p]); ok {
				paraVecs[p] = v
			} else {
				misses = append(misses, paraJoined[p])
			}
		}
		if len(misses) > 0 {
			s.Engine.Embed.Prefetch(misses)
		}
	}

	// Build each paragraph row using EvaluateParagraph.
	cf.Rows = make([]ChapterParaRow, n)
	var (
		totalSpell  int
		totalGram   int
		totalRare   int
		concSum     float64
		concN       int
		paraWords   []int
		stubRuns    int
		wallCount   int
		absRunStart = -1
		absRunLen   = 0
	)
	for p := 0; p < n; p++ {
		blkIdx := s.ProseBlocks[p]
		blk := blocks[blkIdx]
		var prevTail, nextHead *corenlp.Tree
		if p > 0 && len(paraTrees[p-1]) > 0 {
			prevTail = paraTrees[p-1][len(paraTrees[p-1])-1]
		}
		if p+1 < n && len(paraTrees[p+1]) > 0 {
			nextHead = paraTrees[p+1][0]
		}
		ev := s.Engine.EvaluateParagraph(paraIDs[p], paraTexts[p], paraTrees[p], paraStatuses[p], prevTail, nextHead, true)
		done := s.IsParagraphDone(blk.ID)
		if done {
			cf.DoneParas++
		}
		cf.TotalSents += len(paraTexts[p])
		cf.TotalWords += ev.TotalWords
		paraWords = append(paraWords, ev.TotalWords)
		if ev.AvgConcreteness > 0 {
			concSum += ev.AvgConcreteness
			concN++
			if ev.AvgConcreteness < 2.95 {
				if absRunStart < 0 {
					absRunStart = p
				}
				absRunLen++
			} else {
				if absRunLen >= 3 {
					cf.AbstractRuns = append(cf.AbstractRuns, fmt.Sprintf("P%d–P%d (%d consecutive abstract paragraphs)", absRunStart+1, p, absRunLen))
				}
				absRunStart = -1
				absRunLen = 0
			}
		}
		for _, ss := range ev.Sentences {
			totalSpell += ss.SpellIssues
			totalGram += ss.GramIssues
			totalRare += ss.RareWords
		}
		for _, mn := range ev.MechanicsNotes {
			if len(cf.MechanicsList) < 40 {
				cf.MechanicsList = append(cf.MechanicsList, fmt.Sprintf("P%d %s", p+1, mn))
			}
		}
		if ev.TotalWords > 125 {
			wallCount++
		}
		if p > 0 && ev.TotalWords <= 28 && paraWords[p-1] <= 28 && blocks[s.ProseBlocks[p-1]].Heading == blk.Heading {
			stubRuns++
		}

		// Can merge with next prose paragraph when next prose block is immediately
		// adjacent in blocks (same section, no heading/raw block between them).
		canMergeNext := p+1 < n && s.ProseBlocks[p+1] == blkIdx+1
		gist := ""
		if len(paraTexts[p]) > 0 {
			gist = truncUI(paraTexts[p][0], 88)
		}
		cf.Rows[p] = ChapterParaRow{
			ParaPos:      p,
			BlockIdx:     blkIdx,
			BlockID:      blk.ID,
			Heading:      blk.Heading,
			Done:         done,
			SentCount:    len(paraTexts[p]),
			Words:        ev.TotalWords,
			Overall:      ev.OverallScore,
			Concreteness: ev.AvgConcreteness,
			Gist:         gist,
			FullText:     paraJoined[p],
			Sentences:    paraTexts[p],
			Eval:         ev,
			CanMergeNext: canMergeNext,
			CanMoveUp:    p > 0,
			CanMoveDown:  p+1 < n,
		}
	}
	if absRunLen >= 3 {
		cf.AbstractRuns = append(cf.AbstractRuns, fmt.Sprintf("P%d–P%d (%d consecutive abstract paragraphs)", absRunStart+1, n, absRunLen))
	}

	// 1. INTER-PARAGRAPH FLOW & TRANSITIONS.
	flowScore := 84.0
	var flowNotes []string
	weakTrans := 0
	for p := 0; p+1 < n; p++ {
		sameSec := cf.Rows[p].Heading == cf.Rows[p+1].Heading
		trTail := paraTrees[p][len(paraTrees[p])-1]
		trHead := paraTrees[p+1][0]
		ov := lemmaOverlap(tailContentLemmas(trTail), openingLemmas(trHead))
		semSim := -1.0
		if len(paraVecs) > p+1 && len(paraVecs[p]) > 0 && len(paraVecs[p+1]) > 0 {
			semSim = embed.Cosine(paraVecs[p], paraVecs[p+1])
		}
		skippedEnd := false
		if ov == 0 && len(paraTrees[p]) > 1 {
			prevBeforeEnd := paraTrees[p][len(paraTrees[p])-2]
			if lemmaOverlap(distinctiveLemmas(prevBeforeEnd), openingLemmas(trHead)) > 0 {
				skippedEnd = true
			}
		}
		weak := false
		note := "smooth transition"
		if !sameSec {
			note = "new section heading"
		} else if skippedEnd {
			weak = true
			note = fmt.Sprintf("P%d opener skips past P%d's final sentence", p+2, p+1)
			flowScore -= 7.0
			flowNotes = append(flowNotes, fmt.Sprintf("P%d→P%d: %s", p+1, p+2, note))
		} else if ov > 0 {
			note = "clean lexical handoff"
			flowScore += 1.5
		} else if semSim >= 0 && semSim < 0.45 && !startsWithDiscourseBridge(paraTexts[p+1][0]) {
			weak = true
			note = fmt.Sprintf("abrupt topic jump (sim %.2f)", semSim)
			flowScore -= 8.0
			flowNotes = append(flowNotes, fmt.Sprintf("P%d→P%d: %s", p+1, p+2, note))
		} else if startsWithDiscourseBridge(paraTexts[p+1][0]) {
			note = "discourse bridge"
		}
		if weak {
			weakTrans++
		}
		cf.Transitions = append(cf.Transitions, ChapterTransition{
			FromPos:     p,
			ToPos:       p + 1,
			SameSection: sameSec,
			Overlap:     ov,
			SemanticSim: semSim,
			Weak:        weak,
			SkippedEnd:  skippedEnd,
			Note:        note,
		})
	}
	flowScore = clampScore(flowScore)
	fTier, fLbl := classifyBand(flowScore, chapFlowBands)
	flowSum := fmt.Sprintf("%d/%d seams clean", max(0, len(cf.Transitions)-weakTrans), len(cf.Transitions))
	if weakTrans > 0 {
		flowSum = fmt.Sprintf("%d weak transitions", weakTrans)
	}
	cf.Flow = BandedScore{
		Name:        "Flow",
		Value:       flowScore,
		BandLabel:   fLbl,
		Tier:        fTier,
		Bands:       chapFlowBands,
		TargetLabel: "80–100",
		Summary:     flowSum,
		Notes:       flowNotes,
	}

	// 2. PACING & BLOCK BALANCE.
	pacingScore := 84.0
	var pacingNotes []string
	if n >= 3 {
		sd := stdDevInts(paraWords)
		if sd >= 18 {
			pacingScore += 6.0
		} else if sd < 8 {
			pacingScore -= 8.0
			pacingNotes = append(pacingNotes, "uniform paragraph lengths across chapter")
		}
	}
	if stubRuns > 0 {
		pacingScore -= float64(stubRuns) * 6.0
		pacingNotes = append(pacingNotes, fmt.Sprintf("%d consecutive stub paragraph pair(s) (<=28w)", stubRuns))
	}
	if wallCount > 0 {
		pacingScore -= float64(wallCount) * 5.0
		pacingNotes = append(pacingNotes, fmt.Sprintf("%d dense wall paragraph(s) (>125w)", wallCount))
	}
	pacingScore = clampScore(pacingScore)
	pTier, pLbl := classifyBand(pacingScore, chapPacingBands)
	avgW := 0
	if n > 0 {
		avgW = cf.TotalWords / n
	}
	cf.Pacing = BandedScore{
		Name:        "Pacing",
		Value:       pacingScore,
		BandLabel:   pLbl,
		Tier:        pTier,
		Bands:       chapPacingBands,
		TargetLabel: "80–100",
		Summary:     fmt.Sprintf("avg %dw · %d walls", avgW, wallCount),
		Notes:       pacingNotes,
	}

	// 3. CROSS-PARAGRAPH REDUNDANCY / REPRISE DETECTOR.
	for a := 0; a < n; a++ {
		for b := a + 1; b < n; b++ {
			shared := intersectMaps(paraLemmas[a], paraLemmas[b])
			union := len(paraLemmas[a]) + len(paraLemmas[b]) - len(shared)
			jacc := 0.0
			if union > 0 {
				jacc = float64(len(shared)) / float64(union)
			}
			sem := -1.0
			if len(paraVecs) > b && len(paraVecs[a]) > 0 && len(paraVecs[b]) > 0 {
				sem = embed.Cosine(paraVecs[a], paraVecs[b])
			}
			flagged := (sem >= 0.84) || (len(shared) >= 4 && jacc >= 0.28)
			if !flagged {
				continue
			}
			simVal := jacc
			if sem >= 0 {
				simVal = sem
			}
			terms := shared
			if len(terms) > 4 {
				terms = terms[:4]
			}
			msg := fmt.Sprintf("P%d & P%d overlap strongly (%.2f · %s)", a+1, b+1, simVal, strings.Join(terms, ", "))
			cf.Redundancies = append(cf.Redundancies, ChapterRedundancy{
				PosA:        a,
				PosB:        b,
				Similarity:  simVal,
				SharedTerms: terms,
				Message:     msg,
			})
		}
	}
	sort.Slice(cf.Redundancies, func(i, j int) bool {
		return cf.Redundancies[i].Similarity > cf.Redundancies[j].Similarity
	})
	if len(cf.Redundancies) > 10 {
		cf.Redundancies = cf.Redundancies[:10]
	}
	redScore := clampScore(96.0 - float64(len(cf.Redundancies))*7.5)
	rTier, rLbl := classifyBand(redScore, chapRedundBands)
	var redNotes []string
	for _, rd := range cf.Redundancies {
		redNotes = append(redNotes, rd.Message)
	}
	redSum := "0 overlaps"
	if len(cf.Redundancies) > 0 {
		redSum = fmt.Sprintf("%d reprise pair(s)", len(cf.Redundancies))
	}
	cf.Redundancy = BandedScore{
		Name:        "Redundancy",
		Value:       redScore,
		BandLabel:   rLbl,
		Tier:        rTier,
		Bands:       chapRedundBands,
		TargetLabel: "82–100",
		Summary:     redSum,
		Notes:       redNotes,
	}

	// 4. CHAPTER GROUNDING (concreteness balance + abstract stretches).
	groundScore := 72.0
	avgConc := 0.0
	if concN > 0 {
		avgConc = concSum / float64(concN)
		groundScore = 42.0 + (avgConc-2.2)*30.0
	}
	groundScore -= float64(len(cf.AbstractRuns)) * 9.0
	groundScore = clampScore(groundScore)
	gTier, gLbl := classifyBand(groundScore, chapGroundBands)
	groundSum := "unrated"
	if avgConc > 0 {
		groundSum = fmt.Sprintf("avg %.2f · %d abs runs", avgConc, len(cf.AbstractRuns))
	}
	cf.Grounding = BandedScore{
		Name:        "Grounding",
		Value:       groundScore,
		BandLabel:   gLbl,
		Tier:        gTier,
		Bands:       chapGroundBands,
		TargetLabel: "78–100",
		Summary:     groundSum,
		Notes:       cf.AbstractRuns,
	}

	// 5. CHAPTER MECHANICS & PROGRESS ROLLUP.
	issueDensity := float64(totalSpell*3+totalGram*2+totalRare) / float64(max(1, n))
	mechScore := clampScore(100.0 - issueDensity*10.0)
	mTier, mLbl := classifyBand(mechScore, chapMechBands)
	mechSum := fmt.Sprintf("%d/%d done · %d flags", cf.DoneParas, cf.TotalParas, totalSpell+totalGram+totalRare)
	cf.Mechanics = BandedScore{
		Name:        "Mechanics",
		Value:       mechScore,
		BandLabel:   mLbl,
		Tier:        mTier,
		Bands:       chapMechBands,
		TargetLabel: "92–100",
		Summary:     mechSum,
		Notes:       cf.MechanicsList,
	}

	// Build top concept & term arc list.
	for lem, ct := range concepts {
		if ct.count < 3 {
			continue
		}
		cf.Concepts = append(cf.Concepts, ChapterConcept{
			Lemma:    lem,
			Count:    ct.count,
			FirstPos: ct.firstPos,
			LastPos:  ct.lastPos,
			ParaSpan: len(ct.paraSet),
		})
	}
	sort.Slice(cf.Concepts, func(i, j int) bool {
		if cf.Concepts[i].Count != cf.Concepts[j].Count {
			return cf.Concepts[i].Count > cf.Concepts[j].Count
		}
		return cf.Concepts[i].Lemma < cf.Concepts[j].Lemma
	})
	if len(cf.Concepts) > 12 {
		cf.Concepts = cf.Concepts[:12]
	}

	// Build actionable chapter-level structural suggestions.
	sugSeq := 0
	addSug := func(sug ChapterSuggestion) {
		sugSeq++
		sug.ID = fmt.Sprintf("csug_%d_%s", sugSeq, sug.Kind)
		cf.Suggestions = append(cf.Suggestions, sug)
	}
	for p := 0; p < n; p++ {
		row := cf.Rows[p]
		// Suggest merging consecutive stub paragraphs in the same section.
		if row.CanMergeNext && row.SentCount <= 2 && cf.Rows[p+1].SentCount <= 2 && row.Words+cf.Rows[p+1].Words <= 55 {
			addSug(ChapterSuggestion{
				Kind:      "merge_para",
				Label:     fmt.Sprintf("Merge stub paragraphs P%d + P%d (%dw + %dw)", p+1, p+2, row.Words, cf.Rows[p+1].Words),
				Rationale: "Two short adjacent paragraphs in the same section can form one firmer beat.",
				ParaPos:   p,
				OtherPos:  p + 1,
			})
		}
		// Suggest splitting overly long paragraphs at their cleanest internal topic boundary.
		if row.SentCount >= 4 && row.Words >= 105 {
			splitAt := bestSplitSentenceIndex(paraTrees[p])
			addSug(ChapterSuggestion{
				Kind:       "split_para",
				Label:      fmt.Sprintf("Split dense P%d (%dw, %ds) after S%d", p+1, row.Words, row.SentCount, splitAt+1),
				Rationale:  "Breaks a long block at its natural topic shift for cleaner chapter pacing.",
				ParaPos:    p,
				SplitAfter: splitAt,
			})
		}
	}
	for _, tr := range cf.Transitions {
		if tr.Weak && len(cf.Suggestions) < 12 {
			addSug(ChapterSuggestion{
				Kind:      "transition",
				Label:     fmt.Sprintf("Tighten seam P%d → P%d", tr.FromPos+1, tr.ToPos+1),
				Rationale: tr.Note,
				ParaPos:   tr.FromPos,
				OtherPos:  tr.ToPos,
			})
		}
	}
	for _, rd := range cf.Redundancies {
		if len(cf.Suggestions) < 12 {
			addSug(ChapterSuggestion{
				Kind:        "redundancy",
				Label:       fmt.Sprintf("Inspect reprise: P%d ↔ P%d", rd.PosA+1, rd.PosB+1),
				Rationale:   rd.Message,
				ParaPos:     rd.PosA,
				OtherPos:    rd.PosB,
				SharedTerms: append([]string(nil), rd.SharedTerms...),
			})
		}
	}

	cf.OverallScore = 0.24*cf.Flow.Value + 0.20*cf.Pacing.Value + 0.20*cf.Redundancy.Value + 0.16*cf.Grounding.Value + 0.20*cf.Mechanics.Value
	return cf
}

func bestSplitSentenceIndex(trees []*corenlp.Tree) int {
	n := len(trees)
	if n < 2 {
		return 0
	}
	// Pick the interior boundary near the middle with lowest lexical overlap between left & right.
	lo := max(0, n/3-1)
	hi := min(n-2, (2*n)/3)
	best := n/2 - 1
	bestOv := 2.0
	for i := lo; i <= hi; i++ {
		ov := lemmaOverlap(distinctiveLemmas(trees[i]), openingLemmas(trees[i+1]))
		if ov < bestOv {
			bestOv = ov
			best = i
		}
	}
	return best
}

// --- Session Methods for Chapter Mode (split, merge, reorder, undo, zoom) ---

// EnterChapterMode switches the active view to ViewChapter and computes the chapter evaluation.
func (s *Session) EnterChapterMode() {
	s.View = ViewChapter
	s.ChapSplitParaID = ""
	s.ChapHoverNote = ""
	s.RefreshChapterEval()
	s.StatusMsg = fmt.Sprintf("Chapter Mode · %s (%d paragraphs · Overall %.0f)", s.Chapter, len(s.ProseBlocks), s.ChapEval.OverallScore)
}

// RefreshChapterEval recomputes ChapterFeedback for the active chapter.
func (s *Session) RefreshChapterEval() {
	cf := s.EvaluateChapter()
	s.ChapEval = &cf
}

func (s *Session) currentChapterSpecs() []ChapterBlockSpec {
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	specs := make([]ChapterBlockSpec, len(blocks))
	for i, blk := range blocks {
		sp := ChapterBlockSpec{
			ID:        blk.ID,
			Kind:      blk.Kind,
			Heading:   blk.Heading,
			Raw:       blk.Raw,
			Separator: blk.Separator,
		}
		if blk.Kind == "prose" {
			sents := s.Store.BlockSentences(blk)
			txts := make([]string, len(sents))
			for j, ss := range sents {
				t := ss.Text
				if st, ok := s.Store.States[ss.ID]; ok && st.CurrentText != "" {
					t = st.CurrentText
				}
				txts[j] = t
			}
			sp.Sentences = txts
			sp.Raw = strings.Join(txts, " ")
		}
		specs[i] = sp
	}
	return specs
}

func (s *Session) commitChapterSpecs(specs []ChapterBlockSpec, targetParaPos int, note string) {
	if len(specs) == 0 {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   "chapter",
		SentID:    "",
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "restructure_chapter",
		Blocks:    specs,
		Note:      note,
	})
	s.syncProseBlocks()
	if targetParaPos < 0 {
		targetParaPos = 0
	}
	if targetParaPos >= len(s.ProseBlocks) {
		targetParaPos = max(0, len(s.ProseBlocks)-1)
	}
	s.ParaPos = targetParaPos
	s.SentIdx = 0
	s.ChapSplitParaID = ""
	s.ChapPreviewIDs = nil
	s.CloseDetailTab("chap_preview")
	s.resetParaSelection()
	s.refreshParagraph()
	if s.View == ViewChapter {
		s.RefreshChapterEval()
	}
	s.StatusMsg = note
}

// MergeParagraphWithNext merges prose paragraph paraPos with paraPos+1 when
// adjacent in the same section.
func (s *Session) MergeParagraphWithNext(paraPos int) {
	if paraPos < 0 || paraPos+1 >= len(s.ProseBlocks) {
		return
	}
	idxA := s.ProseBlocks[paraPos]
	idxB := s.ProseBlocks[paraPos+1]
	if idxB != idxA+1 {
		s.StatusMsg = fmt.Sprintf("Cannot merge P%d and P%d across a heading or non-prose block.", paraPos+1, paraPos+2)
		return
	}
	specs := s.currentChapterSpecs()
	merged := specs[idxA]
	merged.Sentences = append(append([]string(nil), specs[idxA].Sentences...), specs[idxB].Sentences...)
	merged.Raw = strings.Join(merged.Sentences, " ")
	merged.Separator = specs[idxB].Separator

	nextSpecs := make([]ChapterBlockSpec, 0, len(specs)-1)
	nextSpecs = append(nextSpecs, specs[:idxA]...)
	nextSpecs = append(nextSpecs, merged)
	nextSpecs = append(nextSpecs, specs[idxB+1:]...)

	s.commitChapterSpecs(nextSpecs, paraPos, fmt.Sprintf("Merged P%d + P%d (%d sentences)", paraPos+1, paraPos+2, len(merged.Sentences)))
}

// SplitParagraphAfter splits prose paragraph paraPos into two paragraphs right
// after sentence index afterSentIdx (0 <= afterSentIdx < len(sents)-1).
func (s *Session) SplitParagraphAfter(paraPos, afterSentIdx int) {
	if paraPos < 0 || paraPos >= len(s.ProseBlocks) {
		return
	}
	idx := s.ProseBlocks[paraPos]
	specs := s.currentChapterSpecs()
	orig := specs[idx]
	if afterSentIdx < 0 || afterSentIdx >= len(orig.Sentences)-1 {
		return
	}
	left := orig
	left.Sentences = append([]string(nil), orig.Sentences[:afterSentIdx+1]...)
	left.Raw = strings.Join(left.Sentences, " ")
	left.Separator = "\n\n"

	rightID := fmt.Sprintf("%s_b%d", orig.ID, s.Store.ChapterRev+1)
	right := ChapterBlockSpec{
		ID:        rightID,
		Kind:      "prose",
		Heading:   orig.Heading,
		Sentences: append([]string(nil), orig.Sentences[afterSentIdx+1:]...),
		Separator: orig.Separator,
	}
	right.Raw = strings.Join(right.Sentences, " ")

	nextSpecs := make([]ChapterBlockSpec, 0, len(specs)+1)
	nextSpecs = append(nextSpecs, specs[:idx]...)
	nextSpecs = append(nextSpecs, left, right)
	nextSpecs = append(nextSpecs, specs[idx+1:]...)

	s.commitChapterSpecs(nextSpecs, paraPos, fmt.Sprintf("Split P%d after S%d (%d + %d sentences)", paraPos+1, afterSentIdx+1, len(left.Sentences), len(right.Sentences)))
}

// MoveParagraph reorders prose paragraph paraPos up (delta=-1) or down (delta=+1)
// by swapping it with the neighboring prose paragraph.
func (s *Session) MoveParagraph(paraPos, delta int) {
	target := paraPos + delta
	if paraPos < 0 || paraPos >= len(s.ProseBlocks) || target < 0 || target >= len(s.ProseBlocks) {
		return
	}
	idxA := s.ProseBlocks[paraPos]
	idxB := s.ProseBlocks[target]
	specs := s.currentChapterSpecs()

	// Preserve each slot's section heading and trailing separator while swapping prose payloads.
	headA, sepA := specs[idxA].Heading, specs[idxA].Separator
	headB, sepB := specs[idxB].Heading, specs[idxB].Separator
	specs[idxA], specs[idxB] = specs[idxB], specs[idxA]
	specs[idxA].Heading, specs[idxA].Separator = headA, sepA
	specs[idxB].Heading, specs[idxB].Separator = headB, sepB

	dirLbl := "down"
	if delta < 0 {
		dirLbl = "up"
	}
	s.commitChapterSpecs(specs, target, fmt.Sprintf("Moved P%d %s to P%d", paraPos+1, dirLbl, target+1))
}

// CanUndoChapterEdit reports whether a chapter-level paragraph split/merge/reorder can be undone.
func (s *Session) CanUndoChapterEdit() bool {
	return s.Store != nil && len(s.Store.BlockOrder) > 0
}

// UndoChapterEdit reverts the last chapter-level split/merge/reorder operation.
func (s *Session) UndoChapterEdit() {
	if s.Store == nil || len(s.Store.BlockOrder) == 0 {
		s.StatusMsg = "No chapter restructure to undo."
		return
	}
	var prev []DocBlock
	if len(s.Store.PrevBlocks) > 0 {
		prev = s.Store.PrevBlocks[len(s.Store.PrevBlocks)-1]
		s.Store.PrevBlocks = s.Store.PrevBlocks[:len(s.Store.PrevBlocks)-1]
	} else if s.Snapshot != nil {
		prev = s.Snapshot.Blocks
	}
	if len(prev) == 0 {
		return
	}
	specs := make([]ChapterBlockSpec, len(prev))
	for i, blk := range prev {
		sp := ChapterBlockSpec{
			ID:        blk.ID,
			Kind:      blk.Kind,
			Heading:   blk.Heading,
			Raw:       blk.Raw,
			Separator: blk.Separator,
		}
		if blk.Kind == "prose" {
			txts := make([]string, len(blk.Sentences))
			for j, ss := range blk.Sentences {
				txts[j] = ss.Text
			}
			sp.Sentences = txts
		}
		specs[i] = sp
	}
	beforeLen := len(s.Store.PrevBlocks)
	s.commitChapterSpecs(specs, s.ParaPos, "Reverted previous chapter restructure")
	if len(s.Store.PrevBlocks) > beforeLen {
		s.Store.PrevBlocks = s.Store.PrevBlocks[:beforeLen]
	}
}

// ZoomFromChapterToParagraph opens Paragraph Mode focused on paraPos.
func (s *Session) ZoomFromChapterToParagraph(paraPos int) {
	if paraPos < 0 || paraPos >= len(s.ProseBlocks) {
		return
	}
	s.ParaPos = paraPos
	s.SentIdx = 0
	s.resetParaSelection()
	if strings.HasPrefix(s.DetailActive, "chap_") {
		s.CloseAllDetails()
	}
	s.refreshParagraph()
	s.EnterParagraphMode()
}

// ZoomFromChapterToLattice opens Sentence Lattice Mode focused on paraPos S1.
func (s *Session) ZoomFromChapterToLattice(paraPos int) {
	if paraPos < 0 || paraPos >= len(s.ProseBlocks) {
		return
	}
	s.ParaPos = paraPos
	s.SentIdx = 0
	s.View = ViewLattice
	if strings.HasPrefix(s.DetailActive, "chap_") || strings.HasPrefix(s.DetailActive, "para_") {
		s.CloseAllDetails()
	}
	s.refreshParagraph()
}

// ToggleChapterPreview checks or unchecks a chapter editorial suggestion's
// preview checkbox, opening/focusing the Full-Chapter Preview tab in the
// right-pane Unified Details drawer (or closing it when the last box unchecks).
func (s *Session) ToggleChapterPreview(sugID string) {
	if sugID == "" {
		return
	}
	if s.ChapPreviewIDs == nil {
		s.ChapPreviewIDs = map[string]bool{}
	}
	if s.ChapPreviewIDs[sugID] {
		delete(s.ChapPreviewIDs, sugID)
	} else {
		s.ChapPreviewIDs[sugID] = true
	}
	if len(s.ChapPreviewIDs) == 0 {
		s.CloseDetailTab("chap_preview")
		s.StatusMsg = "Closed Full-Chapter Preview."
	} else {
		s.OpenDetail("chap_preview")
		s.StatusMsg = fmt.Sprintf("Full-Chapter Preview open in right pane (%d suggestion(s) checked).", len(s.ChapPreviewIDs))
	}
}

// ClearChapterPreviews unchecks all chapter preview checkboxes and closes the Preview tab.
func (s *Session) ClearChapterPreviews() {
	s.ChapPreviewIDs = nil
	s.CloseDetailTab("chap_preview")
	s.StatusMsg = "Cleared Full-Chapter Previews."
}

// HasChapterPreviews reports whether at least one valid editorial suggestion preview box is checked.
func (s *Session) HasChapterPreviews() bool {
	if s.ChapEval == nil || len(s.ChapPreviewIDs) == 0 {
		return false
	}
	for _, sg := range s.ChapEval.Suggestions {
		if s.ChapPreviewIDs[sg.ID] {
			return true
		}
	}
	return false
}

// BuildChapterPreview projects the entire chapter (headings, raw blocks, and all
// prose paragraphs) with every checked editorial suggestion visually applied and
// annotated so the user can scroll, read in context, and select text freely.
func (s *Session) BuildChapterPreview() ChapterPreview {
	var prev ChapterPreview
	if s.ChapEval == nil || s.Snapshot == nil || s.Store == nil {
		return prev
	}
	mergeAt := map[int]ChapterSuggestion{}
	splitAt := map[int]ChapterSuggestion{}
	repriseAt := map[int]ChapterSuggestion{}
	seamFrom := map[int]ChapterSuggestion{}
	seamTo := map[int]ChapterSuggestion{}

	for _, sg := range s.ChapEval.Suggestions {
		if !s.ChapPreviewIDs[sg.ID] {
			continue
		}
		prev.CheckedCount++
		switch sg.Kind {
		case "merge_para":
			mergeAt[sg.ParaPos] = sg
			prev.StructuralCount++
		case "split_para":
			splitAt[sg.ParaPos] = sg
			prev.StructuralCount++
		case "redundancy":
			repriseAt[sg.ParaPos] = sg
			repriseAt[sg.OtherPos] = sg
		case "transition":
			seamFrom[sg.ParaPos] = sg
			seamTo[sg.OtherPos] = sg
		}
	}

	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	// Map block index -> prose paragraph position (0-based).
	blkToPara := make(map[int]int, len(s.ProseBlocks))
	for p, bIdx := range s.ProseBlocks {
		blkToPara[bIdx] = p
	}

	skipPara := map[int]bool{}
	for bIdx, blk := range blocks {
		if blk.Kind == "heading" {
			prev.Blocks = append(prev.Blocks, ChapterPreviewBlock{
				Kind:    "heading",
				ParaPos: -1,
				Text:    strings.TrimSpace(blk.Raw),
			})
			continue
		}
		p, isProse := blkToPara[bIdx]
		if !isProse || p < 0 || p >= len(s.ChapEval.Rows) {
			if raw := strings.TrimSpace(blk.Raw); raw != "" {
				prev.Blocks = append(prev.Blocks, classifyPreviewRawBlock(raw))
			}
			continue
		}
		if skipPara[p] {
			continue
		}

		row := s.ChapEval.Rows[p]

		// 1. Checked MERGE chain (P_p + P_{p+1} ...).
		if _, isMerge := mergeAt[p]; isMerge && row.CanMergeNext && p+1 < len(s.ChapEval.Rows) {
			parts := []string{row.FullText}
			labels := []string{fmt.Sprintf("P%d", p+1)}
			cur := p
			for {
				if _, nextM := mergeAt[cur]; !nextM || !s.ChapEval.Rows[cur].CanMergeNext || cur+1 >= len(s.ChapEval.Rows) {
					break
				}
				cur++
				skipPara[cur] = true
				parts = append(parts, s.ChapEval.Rows[cur].FullText)
				labels = append(labels, fmt.Sprintf("P%d", cur+1))
			}
			blkPrev := ChapterPreviewBlock{
				Kind:         "merged",
				ParaPos:      p,
				Label:        strings.Join(labels, " + "),
				Badge:        fmt.Sprintf("−¶ break removed (%s merged)", strings.Join(labels, " + ")),
				Text:         strings.Join(parts, " "),
				MergedParts:  parts,
				MergedLabels: labels,
			}
			if rep, ok := repriseAt[p]; ok {
				other := rep.OtherPos
				if other == p {
					other = rep.ParaPos
				}
				blkPrev.RepriseBadge = fmt.Sprintf("REPRISE ↔ P%d", other+1)
				blkPrev.RepriseTerms = rep.SharedTerms
			}
			prev.Blocks = append(prev.Blocks, blkPrev)
			if sm, ok := seamFrom[cur]; ok {
				prev.Blocks = append(prev.Blocks, ChapterPreviewBlock{
					Kind:    "seam_divider",
					ParaPos: cur,
					Badge:   fmt.Sprintf("SEAM P%d → P%d: %s", sm.ParaPos+1, sm.OtherPos+1, sm.Rationale),
				})
			}
			continue
		}

		// 2. Checked SPLIT (breaks P_p after SplitAfter into part 1 + green divider + new block).
		if sp, isSplit := splitAt[p]; isSplit && sp.SplitAfter >= 0 && sp.SplitAfter < len(row.Sentences)-1 {
			leftText := strings.Join(row.Sentences[:sp.SplitAfter+1], " ")
			rightText := strings.Join(row.Sentences[sp.SplitAfter+1:], " ")
			prev.Blocks = append(prev.Blocks,
				ChapterPreviewBlock{
					Kind:    "split_head",
					ParaPos: p,
					Label:   fmt.Sprintf("P%d (part 1 · S1–S%d)", p+1, sp.SplitAfter+1),
					Text:    leftText,
				},
				ChapterPreviewBlock{
					Kind:    "split_divider",
					ParaPos: p,
					Badge:   fmt.Sprintf("+¶ new paragraph break inserted after S%d", sp.SplitAfter+1),
				},
				ChapterPreviewBlock{
					Kind:    "split_added",
					ParaPos: p,
					Label:   fmt.Sprintf("P%d (new paragraph · S%d–S%d)", p+1, sp.SplitAfter+2, len(row.Sentences)),
					Badge:   "+¶ split addition",
					Text:    rightText,
				},
			)
			if sm, ok := seamFrom[p]; ok {
				prev.Blocks = append(prev.Blocks, ChapterPreviewBlock{
					Kind:    "seam_divider",
					ParaPos: p,
					Badge:   fmt.Sprintf("SEAM P%d → P%d: %s", sm.ParaPos+1, sm.OtherPos+1, sm.Rationale),
				})
			}
			continue
		}

		// 3. Normal paragraph (possibly annotated for a checked Reprise or Seam).
		blkPrev := ChapterPreviewBlock{
			Kind:    "normal",
			ParaPos: p,
			Label:   fmt.Sprintf("P%d", p+1),
			Text:    row.FullText,
		}
		if rep, ok := repriseAt[p]; ok {
			other := rep.OtherPos
			if other == p {
				other = rep.ParaPos
			}
			blkPrev.RepriseBadge = fmt.Sprintf("REPRISE ↔ P%d", other+1)
			blkPrev.RepriseTerms = rep.SharedTerms
		}
		if _, ok := seamFrom[p]; ok && len(row.Sentences) > 0 {
			blkPrev.SeamHighlight = "tail"
			blkPrev.TailSentence = row.Sentences[len(row.Sentences)-1]
		} else if _, ok := seamTo[p]; ok && len(row.Sentences) > 0 {
			blkPrev.SeamHighlight = "head"
			blkPrev.HeadSentence = row.Sentences[0]
		}
		prev.Blocks = append(prev.Blocks, blkPrev)

		if sm, ok := seamFrom[p]; ok {
			prev.Blocks = append(prev.Blocks, ChapterPreviewBlock{
				Kind:    "seam_divider",
				ParaPos: p,
				Badge:   fmt.Sprintf("SEAM P%d → P%d: %s", sm.ParaPos+1, sm.OtherPos+1, sm.Rationale),
			})
		}
	}
	return prev
}

// ApplyCheckedChapterSuggestions applies all checked structural suggestions
// (merge_para and split_para) in descending paragraph order as a single undoable
// restructure_chapter commit.
func (s *Session) ApplyCheckedChapterSuggestions() {
	if s.ChapEval == nil || len(s.ChapPreviewIDs) == 0 {
		return
	}
	var ops []ChapterSuggestion
	for _, sg := range s.ChapEval.Suggestions {
		if s.ChapPreviewIDs[sg.ID] && (sg.Kind == "merge_para" || sg.Kind == "split_para") {
			ops = append(ops, sg)
		}
	}
	if len(ops) == 0 {
		return
	}
	// Apply from highest ParaPos down so earlier block indices remain valid.
	sort.Slice(ops, func(i, j int) bool {
		return ops[i].ParaPos > ops[j].ParaPos
	})
	specs := s.currentChapterSpecs()
	applied := 0
	for _, op := range ops {
		if op.ParaPos < 0 || op.ParaPos >= len(s.ProseBlocks) {
			continue
		}
		idxA := s.ProseBlocks[op.ParaPos]
		switch op.Kind {
		case "merge_para":
			if op.ParaPos+1 >= len(s.ProseBlocks) {
				continue
			}
			idxB := s.ProseBlocks[op.ParaPos+1]
			if idxB != idxA+1 || idxB >= len(specs) {
				continue
			}
			merged := specs[idxA]
			merged.Sentences = append(append([]string(nil), specs[idxA].Sentences...), specs[idxB].Sentences...)
			merged.Raw = strings.Join(merged.Sentences, " ")
			merged.Separator = specs[idxB].Separator
			next := make([]ChapterBlockSpec, 0, len(specs)-1)
			next = append(next, specs[:idxA]...)
			next = append(next, merged)
			next = append(next, specs[idxB+1:]...)
			specs = next
			applied++
		case "split_para":
			if idxA >= len(specs) {
				continue
			}
			orig := specs[idxA]
			if op.SplitAfter < 0 || op.SplitAfter >= len(orig.Sentences)-1 {
				continue
			}
			left := orig
			left.Sentences = append([]string(nil), orig.Sentences[:op.SplitAfter+1]...)
			left.Raw = strings.Join(left.Sentences, " ")
			left.Separator = "\n\n"
			right := ChapterBlockSpec{
				ID:        fmt.Sprintf("%s_b%d_%d", orig.ID, s.Store.ChapterRev+1, applied+1),
				Kind:      "prose",
				Heading:   orig.Heading,
				Sentences: append([]string(nil), orig.Sentences[op.SplitAfter+1:]...),
				Separator: orig.Separator,
			}
			right.Raw = strings.Join(right.Sentences, " ")
			next := make([]ChapterBlockSpec, 0, len(specs)+1)
			next = append(next, specs[:idxA]...)
			next = append(next, left, right)
			next = append(next, specs[idxA+1:]...)
			specs = next
			applied++
		}
	}
	if applied > 0 {
		s.commitChapterSpecs(specs, s.ParaPos, fmt.Sprintf("Applied %d checked chapter edit(s)", applied))
	}
}

// classifyPreviewRawBlock parses Markdown bullet lists, numbered lists, and
// block quotes inside raw chapter blocks so Full-Chapter Preview renders them
// cleanly while keeping snapshot block classification untouched.
func classifyPreviewRawBlock(raw string) ChapterPreviewBlock {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var clean []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return ChapterPreviewBlock{Kind: "raw", ParaPos: -1, Text: raw}
	}

	// Block quote (every non-empty line starts with ">").
	allQuote := true
	var qLines []string
	for _, ln := range clean {
		if !strings.HasPrefix(ln, ">") {
			allQuote = false
			break
		}
		qLines = append(qLines, strings.TrimSpace(strings.TrimPrefix(ln, ">")))
	}
	if allQuote {
		return ChapterPreviewBlock{
			Kind:    "blockquote",
			ParaPos: -1,
			Text:    strings.Join(qLines, "\n"),
		}
	}

	// Bullet list (lines start with "* " or "- ").
	allBullet := true
	var bItems []string
	for _, ln := range clean {
		switch {
		case strings.HasPrefix(ln, "* "):
			bItems = append(bItems, strings.TrimSpace(ln[2:]))
		case strings.HasPrefix(ln, "- "):
			bItems = append(bItems, strings.TrimSpace(ln[2:]))
		default:
			allBullet = false
		}
		if !allBullet {
			break
		}
	}
	if allBullet && len(bItems) > 0 {
		return ChapterPreviewBlock{
			Kind:      "bullet_list",
			ParaPos:   -1,
			ListItems: bItems,
		}
	}

	// Numbered list (lines match "1. ", "2. ", ...).
	allNum := true
	for _, ln := range clean {
		if !isNumberedList(ln) {
			allNum = false
			break
		}
	}
	if allNum {
		return ChapterPreviewBlock{
			Kind:      "numbered_list",
			ParaPos:   -1,
			ListItems: clean,
		}
	}

	return ChapterPreviewBlock{Kind: "raw", ParaPos: -1, Text: raw}
}
