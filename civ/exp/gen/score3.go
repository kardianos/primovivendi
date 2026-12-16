package main

import (
	"fmt"
	"math"
	"strings"

	"po/civ/sys/cadence"
	"po/civ/sys/corenlp"
	"po/civ/sys/embed"
	"po/civ/sys/lexicon"
	"po/civ/sys/linear"
	"po/civ/sys/ngram"
	"po/civ/sys/parser"
)

// ThreeScore holds the three orthogonal evaluation axes for a candidate rewrite:
//   - Style:    Normal prose craft (Rule 10 linearity, cadence/end-stress, period fit, concreteness, etymology, spelling)
//   - Sense:    Semantic & lexical fidelity (bge-small cosine + WordNet concept coverage + hallucination guard)
//   - Polarity: Positive/negative logic, quantifier scope, antonym polarity, and mood (? vs .) preservation
type ThreeScore struct {
	Style    float64
	Sense    float64
	Polarity float64

	// Detailed breakdown
	Linear          float64
	EndStress       bool
	Mud             int
	PeriodFit       float64
	Rare            int
	Concreteness    float64
	EtymScore       float64
	SpellIssues     int
	SemSim          float64
	ConceptRecall   float64
	HallucinatedN   int
	HallucinatedW   []string
	PolarNotes      []string
	Composite       float64
}

var (
	explicitNegWords = map[string]bool{
		"not": true, "n't": true, "no": true, "never": true, "neither": true,
		"nor": true, "nothing": true, "none": true, "nobody": true, "nowhere": true,
		"cannot": true, "can't": true, "won't": true, "don't": true, "doesn't": true,
		"didn't": true, "isn't": true, "aren't": true, "wasn't": true, "weren't": true,
		"without": true, "hardly": true, "scarcely": true,
	}
	lexicalNegPreds = map[string]bool{
		"unable": true, "impossible": true, "untrue": true, "false": true, "wrong": true,
		"mistaken": true, "unequal": true, "helpless": true, "incapable": true, "lack": true,
		"lacks": true, "lacking": true, "fail": true, "fails": true, "deny": true,
		"reject": true, "rejects": true, "contradict": true, "contradicts": true,
		"different": true, "differ": true, "differs": true, "differently": true,
		"distinct": true, "unplowed": true, "untaught": true, "untended": true,
	}
	// Antonym pairs used to check polarity inversions relative to negation parity.
	antonymPairs = [][2]string{
		{"true", "false"},
		{"true", "untrue"},
		{"true", "wrong"},
		{"right", "wrong"},
		{"same", "different"},
		{"same", "differ"},
		{"equal", "unequal"},
		{"equal", "different"},
		{"interchangeable", "different"},
		{"interchangeable", "distinct"},
		{"agree", "contradict"},
		{"good", "bad"},
		{"always", "never"},
		{"both", "neither"},
		{"all", "none"},
	}
	senseStop = map[string]bool{
		"the": true, "and": true, "for": true, "that": true, "this": true, "with": true,
		"from": true, "into": true, "onto": true, "upon": true, "over": true, "under": true,
		"have": true, "has": true, "had": true, "been": true, "being": true, "make": true,
		"makes": true, "made": true, "take": true, "takes": true, "give": true, "gives": true,
		"come": true, "comes": true, "does": true, "done": true, "will": true, "would": true,
		"could": true, "should": true, "must": true, "they": true, "them": true, "their": true,
		"both": true, "each": true, "every": true, "some": true, "many": true, "most": true,
		"more": true, "very": true, "also": true, "only": true, "even": true, "still": true,
		"just": true, "than": true, "then": true, "when": true, "where": true, "which": true,
		"what": true, "whose": true, "whom": true, "own": true, "way": true, "one": true,
		"another": true, "other": true, "same": true, "such": true, "through": true,
	}
)

// EvaluateThreeScores scores cand against orig along 3 orthogonal axes:
// Style (prose craft), Sense (semantic & concept fidelity), and Polarity (negation/quantifier/mood truth).
func EvaluateThreeScores(
	orig, cand string,
	origTree *corenlp.Tree,
	pipe *parser.Pipeline,
	lex *lexicon.Bundle,
	spell *lexicon.SpellChecker,
	ng *ngram.Model,
	emb *embed.Engine,
) ThreeScore {
	if origTree == nil {
		if pipe != nil {
			origTree = pipe.ParseSentence(orig)
		} else {
			origTree = corenlp.ParseFallback(orig)
		}
	}
	var candTree *corenlp.Tree
	if pipe != nil {
		candTree = pipe.ParseSentence(cand)
	} else {
		candTree = corenlp.ParseFallback(cand)
	}

	// --- 1. STYLE SCORE (Normal / Prose Craft, 0..100) ---
	lm := linear.Score(candTree)
	cm := cadence.ScoreSentence(cand, lex)
	ns := ngram.Score{PeriodFit: 75}
	if ng != nil {
		ns = ng.ScoreSentence(cand)
	}
	spellErrs := 0
	if spell != nil {
		spellErrs = len(spell.CheckSentence(cand).Issues)
	}
	etymSc := 0.0
	if lex != nil {
		etymSc, _ = lex.PhraseEtymologyScore(cand, 6.0, 4.0, 7.0)
	}
	conc := treeConcreteness(candTree, lex)

	style := 0.42*lm.Score + 0.38*ns.PeriodFit + 14.0
	if cm.EndStress {
		style += 8.0
	} else if cm.Words >= 4 {
		style -= 8.0
	}
	style -= float64(cm.MudCount) * 8.0
	if cm.MaxWeak >= 4 {
		style -= float64(cm.MaxWeak-3) * 4.0
	}
	style -= float64(ns.RareWords) * 8.0
	style -= float64(spellErrs) * 14.0
	style += math.Max(-8, math.Min(8, etymSc*0.45))
	if conc > 0 {
		style += (conc - 2.9) * 5.0
	}
	style = clamp0100(style)

	// --- 2. SENSE SCORE (Semantic & WordNet Concept Fidelity, 0..100) ---
	sim := 0.85
	if emb != nil && emb.Ready() {
		v1, err1 := emb.Embed(orig)
		v2, err2 := emb.Embed(cand)
		if err1 == nil && err2 == nil && len(v1) > 0 && len(v2) > 0 {
			sim = embed.Cosine(v1, v2)
		}
	}
	recall, hallN, hallW := conceptFidelity(origTree, candTree, lex)

	// Combine embedding similarity (60%) + WordNet concept coverage (40%) minus hallucination penalty.
	sense := 0.60*(sim*100.0) + 0.40*(recall*100.0)
	sense -= float64(hallN) * 7.5
	if sim < 0.72 {
		sense -= (0.72 - sim) * 80.0
	}
	sense = clamp0100(sense)

	// --- 3. POLARITY SCORE (Negation / Quantifier / Antonym / Mood Truth, 0..100) ---
	polar, polarNotes := scorePolarity(orig, cand, origTree, candTree)

	// --- Gated Composite ---
	comp := 0.40*style + 0.30*sense + 0.30*polar
	if polar < 70 {
		comp -= (70 - polar) * 0.90 // strict gate against logical/polarity inversions
	}
	if sense < 65 {
		comp -= (65 - sense) * 0.70 // strict gate against concept drift/hallucination
	}
	if strings.EqualFold(strings.TrimSpace(orig), strings.TrimSpace(cand)) {
		comp -= 2.5
	}

	return ThreeScore{
		Style:         style,
		Sense:         sense,
		Polarity:      polar,
		Linear:        lm.Score,
		EndStress:     cm.EndStress,
		Mud:           cm.MudCount,
		PeriodFit:     ns.PeriodFit,
		Rare:          ns.RareWords,
		Concreteness:  conc,
		EtymScore:     etymSc,
		SpellIssues:   spellErrs,
		SemSim:        sim,
		ConceptRecall: recall,
		HallucinatedN: hallN,
		HallucinatedW: hallW,
		PolarNotes:    polarNotes,
		Composite:     comp,
	}
}

type polarityProfile struct {
	IsQuestion     bool
	ExplicitNegs   int
	LexicalNegs    int
	TotalNegs      int
	QuantScope     string // "", "partial_neg", "univ_neg", "univ_pos"
	HasDoubleNeg   bool
	Predicates     map[string]bool
	HasSelfContra  bool
}

func extractPolarity(text string, t *corenlp.Tree) polarityProfile {
	p := polarityProfile{
		IsQuestion: strings.HasSuffix(strings.TrimSpace(text), "?"),
		Predicates: map[string]bool{},
	}
	lt := strings.ToLower(strings.TrimSpace(text))
	// Normalize curly apostrophes for pattern checks.
	lt = strings.ReplaceAll(lt, "’", "'")

	if t != nil {
		for i := 1; i <= t.N(); i++ {
			if t.IsPunct(i) {
				continue
			}
			w := strings.ToLower(t.Toks[i].Word)
			lem := strings.ToLower(t.Toks[i].Lemma)
			if lem == "" {
				lem = w
			}
			p.Predicates[w] = true
			p.Predicates[lem] = true

			if t.Rel[i] == "neg" || explicitNegWords[w] || explicitNegWords[lem] {
				p.ExplicitNegs++
			} else if lexicalNegPreds[w] || lexicalNegPreds[lem] {
				p.LexicalNegs++
			}
		}
	}
	p.TotalNegs = p.ExplicitNegs + p.LexicalNegs

	// Quantifier + negation scope classification (crucial for claims like "not all of them can be true").
	hasNotAll := strings.Contains(lt, "not all") || strings.Contains(lt, "not every") ||
		strings.Contains(lt, "cannot all") || strings.Contains(lt, "can't all") ||
		strings.Contains(lt, "cannot both") || strings.Contains(lt, "at least one must be false")
	hasNoneUntrue := (strings.Contains(lt, "none") || strings.Contains(lt, "no creed") || strings.Contains(lt, "neither")) &&
		(strings.Contains(lt, "untrue") || strings.Contains(lt, "wrong") || strings.Contains(lt, "false") || strings.Contains(lt, "mistaken"))
	hasAllWrong := (strings.Contains(lt, "all ") || strings.Contains(lt, "every ")) &&
		(strings.Contains(lt, "are wrong") || strings.Contains(lt, "are false") || strings.Contains(lt, "are untrue") || strings.Contains(lt, "are mistaken"))
	hasNoFinalTruth := strings.Contains(lt, "no final truth") || strings.Contains(lt, "no single truth") || strings.Contains(lt, "none is wrong") || strings.Contains(lt, "none are wrong")
	hasOnlySomeRight := strings.Contains(lt, "only some") || strings.Contains(lt, "some of them can")

	if hasAllWrong && hasOnlySomeRight {
		p.HasSelfContra = true
	}
	switch {
	case hasNoneUntrue || hasNoFinalTruth:
		p.QuantScope = "univ_pos" // double negative ("none is wrong" / "none can be untrue") = everyone right / relativism!
		p.HasDoubleNeg = true
	case hasAllWrong:
		p.QuantScope = "univ_neg" // universal negation ("all are wrong") != partial negation ("not all can be true")!
	case hasNotAll:
		p.QuantScope = "partial_neg"
	}

	return p
}

func scorePolarity(orig, cand string, origTree, candTree *corenlp.Tree) (float64, []string) {
	po := extractPolarity(orig, origTree)
	pc := extractPolarity(cand, candTree)

	score := 100.0
	var notes []string

	// 1. Self-contradiction ("All creeds are wrong; only some can be right").
	if pc.HasSelfContra && !po.HasSelfContra {
		score -= 60.0
		notes = append(notes, "SELF-CONTRA")
	}

	// 2. Quantifier-negation scope flip (e.g., partial_neg "not all can be true" -> univ_pos "none can be untrue" or univ_neg "all are wrong").
	if po.QuantScope != "" && pc.QuantScope != po.QuantScope {
		switch {
		case po.QuantScope == "partial_neg" && pc.QuantScope == "univ_pos":
			score -= 70.0
			notes = append(notes, "FLIP:not-all→none-untrue")
		case po.QuantScope == "partial_neg" && pc.QuantScope == "univ_neg":
			score -= 55.0
			notes = append(notes, "FLIP:not-all→all-wrong")
		case pc.QuantScope != "":
			score -= 45.0
			notes = append(notes, fmt.Sprintf("SCOPE:%s→%s", po.QuantScope, pc.QuantScope))
		default:
			// Dropped partial_neg quantifier ("not all") — check if candidate still has negation.
			if pc.TotalNegs == 0 {
				score -= 55.0
				notes = append(notes, "DROPPED:not-all")
			} else {
				score -= 18.0
				notes = append(notes, "WEAK-SCOPE:not-all")
			}
		}
	} else if po.QuantScope == "" && pc.QuantScope != "" {
		score -= 25.0
		notes = append(notes, "ADDED-SCOPE:"+pc.QuantScope)
	}

	// 3. Double-negation flip introduced when original had none.
	if pc.HasDoubleNeg && !po.HasDoubleNeg && po.QuantScope == "" {
		score -= 35.0
		notes = append(notes, "DOUBLE-NEG")
	}

	// 4. Net negation polarity parity check (explicit + lexical negations).
	// If original is strictly negative (TotalNegs > 0) and candidate loses ALL negation -> major flip!
	if po.TotalNegs > 0 && pc.TotalNegs == 0 {
		score -= 45.0
		notes = append(notes, fmt.Sprintf("NEG-LOST(%d→0)", po.TotalNegs))
	} else if po.TotalNegs == 0 && pc.TotalNegs > 0 {
		// Original was positive, candidate introduced negation (check if negated antonym preserved meaning).
		if !antonymSwapBalancesNeg(po.Predicates, pc.Predicates) {
			score -= 32.0
			notes = append(notes, fmt.Sprintf("NEG-ADDED(0→%d)", pc.TotalNegs))
		}
	} else {
		// Both have negations: check parity mismatch when counts diverge sharply without balancing antonym.
		diff := po.TotalNegs - pc.TotalNegs
		if diff < 0 {
			diff = -diff
		}
		if diff%2 == 1 && !antonymSwapBalancesNeg(po.Predicates, pc.Predicates) && po.QuantScope == "" {
			score -= 22.0
			notes = append(notes, fmt.Sprintf("NEG-PARITY(%d→%d)", po.TotalNegs, pc.TotalNegs))
		}
	}

	// 5. Direct antonym flip when negation counts are equal (e.g., "different" -> "same", "contradict" -> "agree").
	if po.TotalNegs == pc.TotalNegs {
		for _, pair := range antonymPairs {
			a, b := pair[0], pair[1]
			if po.Predicates[a] && !po.Predicates[b] && pc.Predicates[b] && !pc.Predicates[a] {
				score -= 45.0
				notes = append(notes, fmt.Sprintf("ANTONYM:%s→%s", a, b))
				break
			}
			if po.Predicates[b] && !po.Predicates[a] && pc.Predicates[a] && !pc.Predicates[b] {
				score -= 45.0
				notes = append(notes, fmt.Sprintf("ANTONYM:%s→%s", b, a))
				break
			}
		}
	}

	// 6. Mood parity (Question "?" vs Statement ".").
	if po.IsQuestion != pc.IsQuestion {
		score -= 18.0
		if po.IsQuestion {
			notes = append(notes, "MOOD:?→.")
		} else {
			notes = append(notes, "MOOD:.→?")
		}
	}

	return clamp0100(score), notes
}

func antonymSwapBalancesNeg(origPreds, candPreds map[string]bool) bool {
	for _, pair := range antonymPairs {
		a, b := pair[0], pair[1]
		if (origPreds[a] && candPreds[b]) || (origPreds[b] && candPreds[a]) {
			return true
		}
	}
	return false
}

// conceptFidelity computes (WordNet-expanded concept recall, hallucinated noun count, hallucinated words).
func conceptFidelity(origTree, candTree *corenlp.Tree, lex *lexicon.Bundle) (float64, int, []string) {
	origLemmas := extractContentConcepts(origTree)
	candLemmas := extractContentConcepts(candTree)
	if len(origLemmas) == 0 {
		return 1.0, 0, nil
	}

	// Expand orig concepts with 1-hop WordNet synonyms/hyponyms/hypernyms.
	origExpanded := map[string]bool{}
	for lem, pos := range origLemmas {
		origExpanded[lem] = true
		if lex != nil {
			for _, alt := range lex.Alternatives(lem, lem, pos, 16) {
				if al := strings.ToLower(strings.TrimSpace(alt.Lemma)); al != "" {
					origExpanded[al] = true
				}
				if as := strings.ToLower(strings.TrimSpace(alt.Surface)); as != "" {
					origExpanded[as] = true
				}
			}
		}
	}

	// Expand candidate lemmas too so bidirectional synonym matches count.
	candExpanded := map[string]bool{}
	for lem, pos := range candLemmas {
		candExpanded[lem] = true
		if lex != nil {
			for _, alt := range lex.Alternatives(lem, lem, pos, 12) {
				if al := strings.ToLower(strings.TrimSpace(alt.Lemma)); al != "" {
					candExpanded[al] = true
				}
				if as := strings.ToLower(strings.TrimSpace(alt.Surface)); as != "" {
					candExpanded[as] = true
				}
			}
		}
	}

	matched := 0
	for lem := range origLemmas {
		if candExpanded[lem] {
			matched++
		}
	}
	recall := float64(matched) / float64(len(origLemmas))

	// Check for hallucinated concrete nouns in cand absent from orig's WordNet neighborhood.
	var hall []string
	for lem, pos := range candLemmas {
		if !strings.HasPrefix(pos, "NN") {
			continue
		}
		if origExpanded[lem] {
			continue
		}
		// Only flag clearly concrete/specific injected nouns (e.g. "space", "stockbroker", "complaint").
		if lex != nil {
			if c, ok := lex.Concreteness[lem]; ok && c >= 3.2 {
				hall = append(hall, lem)
			}
		} else {
			hall = append(hall, lem)
		}
	}
	return recall, len(hall), hall
}

func extractContentConcepts(t *corenlp.Tree) map[string]string {
	out := map[string]string{}
	if t == nil {
		return out
	}
	for i := 1; i <= t.N(); i++ {
		if t.IsPunct(i) {
			continue
		}
		pos := t.Toks[i].POS
		if !(strings.HasPrefix(pos, "NN") || strings.HasPrefix(pos, "VB") || strings.HasPrefix(pos, "JJ")) {
			continue
		}
		lem := strings.ToLower(strings.TrimSpace(t.Toks[i].Lemma))
		if lem == "" {
			lem = strings.ToLower(strings.TrimSpace(t.Toks[i].Word))
		}
		if len(lem) < 3 || senseStop[lem] || explicitNegWords[lem] {
			continue
		}
		out[lem] = pos
	}
	return out
}

func treeConcreteness(t *corenlp.Tree, lex *lexicon.Bundle) float64 {
	if t == nil || lex == nil {
		return 0
	}
	sum, n := 0.0, 0
	for i := 1; i <= t.N(); i++ {
		if t.IsPunct(i) {
			continue
		}
		w := strings.ToLower(t.Toks[i].Word)
		if c, ok := lex.Concreteness[w]; ok {
			sum += c
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func clamp0100(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
