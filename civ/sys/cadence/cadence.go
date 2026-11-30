// Package cadence computes sentence- and paragraph-level rhythm, connotative
// weight, punch, and close-echo metrics using lexicon.Bundle.
package cadence

import (
	"math"
	"regexp"
	"strings"

	"po/civ/sys/lexicon"
)

var (
	reWord        = regexp.MustCompile(`[A-Za-z]+(?:[-'][A-Za-z]+)*`)
	reClausePivot = regexp.MustCompile(`(?i)(?:[;:—]|,\s+(?:but|yet|while|whereas|and|or|so|nor)\b)`)
	reLatinateMud = regexp.MustCompile(`^[a-z]{5,}(?:tion|sion|ment|ity|ism|ist|ive|ize|ise|ance|ence|ical|ology|atory)$`)
)

// SentenceMetrics holds fast prosody and lexical-weight metrics for one sentence.
type SentenceMetrics struct {
	Words      int      `json:"words"`
	Syllables  int      `json:"syllables"`
	StrPct     float64  `json:"str_pct"`
	MaxWeak    int      `json:"max_weak"`
	EndStress  bool     `json:"end_stress"`
	SylPerCW   float64  `json:"syl_per_cw"`
	ConcMean   float64  `json:"conc_mean"`
	AoAMean    float64  `json:"aoa_mean"`
	PolyMean   float64  `json:"poly_mean"`
	PivotCount int      `json:"pivot_count"`
	MudCount   int      `json:"mud_count"`
	MudSpans   []string `json:"mud_spans,omitempty"`
	Rhythm     float64  `json:"rhythm"`
	Weight     float64  `json:"weight"`
	Snap       float64  `json:"snap"`
}

// ParaMetrics aggregates cadence across a paragraph's sentences.
type ParaMetrics struct {
	Sentences   int     `json:"sentences"`
	Words       int     `json:"words"`
	LenCV       float64 `json:"len_cv"`
	ShortPunch  bool    `json:"short_punch"`
	ParaEndStr  bool    `json:"para_end_str"`
	CloseEchoes int     `json:"close_echoes"`
	MeanSnap    float64 `json:"mean_snap"`
}

var prosodyWeak = map[string]bool{
	"the": true, "a": true, "an": true, "of": true, "to": true, "and": true, "or": true,
	"in": true, "for": true, "with": true, "at": true, "by": true, "from": true, "as": true,
	"that": true, "than": true, "if": true, "so": true, "is": true, "are": true, "was": true,
	"were": true, "be": true, "been": true, "being": true, "have": true, "has": true, "had": true,
	"do": true, "does": true, "did": true, "it": true, "its": true, "their": true, "our": true,
	"your": true, "his": true, "her": true, "they": true, "them": true, "we": true, "you": true,
	"he": true, "she": true, "who": true, "which": true, "will": true, "would": true, "can": true,
	"could": true, "may": true, "might": true, "shall": true, "should": true, "must": true,
	"into": true, "onto": true, "upon": true, "about": true, "toward": true, "towards": true,
	"within": true, "without": true, "through": true, "under": true, "over": true, "between": true,
	"among": true, "during": true, "before": true, "after": true, "since": true, "until": true,
	"while": true, "although": true, "though": true, "because": true,
}

var finalStressed = map[string]bool{
	"not": true, "no": true, "nor": true, "never": true, "none": true,
	"on": true, "off": true, "out": true, "up": true, "down": true, "back": true,
	"now": true, "all": true, "one": true, "own": true, "self": true,
}

var mudPreps = map[string]bool{
	"of": true, "for": true, "in": true, "with": true, "through": true, "by": true, "under": true, "within": true,
	"across": true, "toward": true, "towards": true, "regarding": true, "concerning": true, "upon": true, "into": true,
}

var mudDeterminers = map[string]bool{
	"the": true, "a": true, "an": true, "its": true, "their": true,
	"this": true, "that": true, "these": true, "those": true, "such": true,
	"our": true, "your": true, "his": true, "her": true, "any": true, "every": true,
}

// ScoreSentence computes rhythm, weight, and snap for a single sentence.
func ScoreSentence(text string, lex *lexicon.Bundle) SentenceMetrics {
	words := reWord.FindAllString(text, -1)
	if len(words) == 0 {
		return SentenceMetrics{}
	}
	var m SentenceMetrics
	m.Words = len(words)

	totalSyl := 0
	stressedSyl := 0
	weakRun := 0
	maxWeak := 0
	cw := 0
	cwSyl := 0
	concSum, concN := 0.0, 0
	aoaSum, aoaN := 0.0, 0
	polySum, polyN := 0.0, 0

	for i, raw := range words {
		lw := strings.ToLower(raw)
		isLast := i == len(words)-1
		var stresses []string
		if lex != nil {
			stresses = lex.CMU[lw]
		}
		if len(stresses) == 0 {
			syl, endStr := lex.Prosody(lw)
			stresses = make([]string, syl)
			for j := range stresses {
				stresses[j] = "0"
			}
			if syl > 0 && endStr {
				stresses[syl-1] = "1"
			} else if syl > 0 {
				stresses[0] = "1"
			}
		}
		// Demote unstressed function words mid-sentence WITHOUT mutating lex.CMU!
		demoteWeak := prosodyWeak[lw] && !(isLast && finalStressed[lw])
		for _, st := range stresses {
			totalSyl++
			if !demoteWeak && (st == "1" || st == "2") {
				stressedSyl++
				weakRun = 0
			} else {
				weakRun++
				if weakRun > maxWeak {
					maxWeak = weakRun
				}
			}
		}
		if isLast && len(stresses) > 0 {
			last := stresses[len(stresses)-1]
			m.EndStress = !demoteWeak && (last == "1" || last == "2")
		}

		if !prosodyWeak[lw] && len(lw) >= 3 {
			cw++
			cwSyl += len(stresses)
			if lex != nil {
				if c, ok := lex.Concreteness[lw]; ok {
					concSum += c
					concN++
				}
				if a, ok := lex.AoA[lw]; ok && a.AoA > 0 {
					aoaSum += a.AoA
					aoaN++
				}
				if p, ok := lex.SenseCount[lw]; ok && p > 0 {
					polySum += math.Log2(1 + float64(p))
					polyN++
				}
			}
		}
	}

	// Detect prepositional mud:
	//   1) Abstract/Latinate prepositional chains (matching civ/lint/cadence.go):
	//      2+ prepositional phrases whose heads are abstract/Latinate nominalizations
	//      (e.g. "for the preservation of the institution of authority"), while
	//      concrete idiom like "within an hour of birth" stays 0.
	//   2) Tightly stacked concrete prepositional chains: 3+ back-to-back
	//      prepositional phrases with <=2 words between prepositions (e.g.
	//      "in the corner of the room under the shelf").
	lows := make([]string, len(words))
	for i, w := range words {
		lows[i] = strings.ToLower(w)
	}
	var abstractSpans []string
	for i := 0; i < len(lows)-1; i++ {
		if !mudPreps[lows[i]] {
			continue
		}
		j := i + 1
		if j < len(lows) && mudDeterminers[lows[j]] {
			j++
		}
		if j >= len(lows) {
			continue
		}
		headIdx := -1
		if isAbstractMudHead(lows[j], lex) {
			headIdx = j
		} else if j+1 < len(lows) && !prosodyWeak[lows[j]] && isAbstractMudHead(lows[j+1], lex) {
			headIdx = j + 1
		}
		if headIdx >= 0 {
			abstractSpans = append(abstractSpans, strings.Join(words[i:headIdx+1], " "))
		}
	}
	if len(abstractSpans) >= 2 {
		m.MudCount += len(abstractSpans) - 1
		m.MudSpans = append(m.MudSpans, strings.Join(abstractSpans, " … "))
	} else {
		// Check for 3+ tightly stacked concrete prepositional phrases.
		chainStart := -1
		chainPreps := 0
		gap := 0
		flushConcrete := func(endIdx int) {
			if chainPreps >= 3 && chainStart >= 0 && endIdx >= chainStart {
				m.MudCount += chainPreps - 2
				hi := min(len(words), endIdx+3)
				m.MudSpans = append(m.MudSpans, strings.Join(words[chainStart:hi], " "))
			}
			chainStart = -1
			chainPreps = 0
			gap = 0
		}
		for i, lw := range lows {
			if lw == "and" || lw == "but" || lw == "that" || lw == "which" {
				flushConcrete(i - 1)
				continue
			}
			if mudPreps[lw] {
				if chainPreps == 0 {
					chainStart = i
				}
				chainPreps++
				gap = 0
			} else if chainPreps > 0 {
				if !mudDeterminers[lw] {
					gap++
					if gap > 2 {
						flushConcrete(i - 1)
					}
				}
			}
		}
		flushConcrete(len(lows) - 1)
	}

	m.Syllables = totalSyl
	m.MaxWeak = maxWeak
	if totalSyl > 0 {
		m.StrPct = 100.0 * float64(stressedSyl) / float64(totalSyl)
	}
	if cw > 0 {
		m.SylPerCW = float64(cwSyl) / float64(cw)
	}
	if concN > 0 {
		m.ConcMean = concSum / float64(concN)
	}
	if aoaN > 0 {
		m.AoAMean = aoaSum / float64(aoaN)
	}
	if polyN > 0 {
		m.PolyMean = polySum / float64(polyN)
	}
	m.PivotCount = len(reClausePivot.FindAllStringIndex(text, -1))

	// Rhythm score (0..100): healthy stress density, short weak runs, stressed ending.
	rhythm := 55.0 + (m.StrPct-32.0)*1.1 - float64(max(0, m.MaxWeak-3))*7.0
	if m.EndStress {
		rhythm += 12.0
	}
	if m.PivotCount > 0 {
		rhythm += 4.0
	}
	m.Rhythm = clamp(rhythm, 0, 100)

	// Weight score (0..100): concrete, early-AoA, punchy syllables per content word.
	weight := 55.0
	if concN > 0 {
		weight += (m.ConcMean - 2.7) * 18.0
	}
	if aoaN > 0 {
		weight += (8.5 - m.AoAMean) * 5.0
	}
	if cw > 0 {
		weight += (2.1 - m.SylPerCW) * 14.0
	}
	weight -= float64(m.MudCount) * 8.0
	m.Weight = clamp(weight, 0, 100)

	m.Snap = clamp(0.50*m.Rhythm+0.50*m.Weight, 0, 100)
	return m
}

// ScoreParagraph evaluates paragraph-level cadence, sentence length variation,
// setup-to-punch contrast, and close content echoes.
func ScoreParagraph(sents []string, lex *lexicon.Bundle) ParaMetrics {
	if len(sents) == 0 {
		return ParaMetrics{}
	}
	var pm ParaMetrics
	pm.Sentences = len(sents)
	lens := make([]float64, len(sents))
	sumSnap := 0.0
	var lastEndStress bool
	prevLong := false

	// Track content-word positions for close echoes within 25 words.
	lastPos := map[string]int{}
	wordPos := 0

	for i, s := range sents {
		sm := ScoreSentence(s, lex)
		lens[i] = float64(sm.Words)
		pm.Words += sm.Words
		sumSnap += sm.Snap
		lastEndStress = sm.EndStress
		if sm.Words <= 12 && sm.EndStress && (prevLong || i == len(sents)-1) {
			pm.ShortPunch = true
		}
		prevLong = sm.Words >= 15

		for _, w := range reWord.FindAllString(strings.ToLower(s), -1) {
			if len(w) >= 4 && !prosodyWeak[w] {
				if prev, ok := lastPos[w]; ok && wordPos-prev <= 25 {
					pm.CloseEchoes++
				}
				lastPos[w] = wordPos
			}
			wordPos++
		}
	}
	pm.ParaEndStr = lastEndStress
	pm.MeanSnap = sumSnap / float64(len(sents))
	if len(lens) >= 2 {
		mean := float64(pm.Words) / float64(len(lens))
		if mean > 0 {
			var sq float64
			for _, l := range lens {
				d := l - mean
				sq += d * d
			}
			pm.LenCV = math.Sqrt(sq/float64(len(lens))) / mean
		}
	}
	return pm
}

func isAbstractMudHead(w string, lex *lexicon.Bundle) bool {
	if prosodyWeak[w] || len(w) < 4 {
		return false
	}
	if reLatinateMud.MatchString(w) {
		return true
	}
	if lex == nil {
		return false
	}
	if c, ok := lex.Concreteness[w]; ok {
		if c < 2.55 {
			return true
		}
		if c >= 3.2 {
			return false
		}
	}
	if a, ok := lex.AoA[w]; ok {
		if a.Lemma != "" && a.Lemma != w {
			if c, okC := lex.Concreteness[a.Lemma]; okC {
				if c < 2.55 {
					return true
				}
				if c >= 3.2 {
					return false
				}
			}
		}
		if a.AoA >= 10.5 {
			return true
		}
	}
	return false
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
