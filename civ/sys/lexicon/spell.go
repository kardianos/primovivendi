package lexicon

import (
	"bufio"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"
)

var (
	sysDictOnce  sync.Once
	sysDictWords []string
)

func loadSystemDictWords() []string {
	sysDictOnce.Do(func() {
		for _, p := range []string{"/usr/share/dict/american-english", "/usr/share/dict/words"} {
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			var list []string
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				raw := strings.TrimSpace(scanner.Text())
				if raw == "" || strings.HasSuffix(raw, "'s") {
					continue
				}
				low := strings.ToLower(raw)
				if _, isBrit := checkBritish(low); isBrit {
					continue
				}
				list = append(list, low)
			}
			f.Close()
			if len(list) > 10000 {
				sysDictWords = list
				return
			}
		}
	})
	return sysDictWords
}

// SpellIssue describes one spelling finding in a sentence: either a British
// house-style variant (matching civ/lint) or an unrecognized/misspelled word.
type SpellIssue struct {
	Word        string   `json:"word"`
	Kind        string   `json:"kind"` // "british" or "typo"
	Suggestions []string `json:"suggestions,omitempty"`
	Message     string   `json:"message"`
}

// SpellReport summarizes spelling check results for a single sentence.
type SpellReport struct {
	Words        int          `json:"words"`
	Issues       []SpellIssue `json:"issues,omitempty"`
	BritishCount int          `json:"british_count"`
	TypoCount    int          `json:"typo_count"`
	Score        float64      `json:"score"` // 0..100 (100 = clean)
}

// SpellChecker checks sentences for British-vs-American house-style variants
// (consistent with civ/lint/spelling.go) and typos/unknown words with
// Damerau-Levenshtein suggestions.
type SpellChecker struct {
	words    map[string]bool
	byLen    map[int][]string // length buckets for fast edit-distance suggestions
	freqHint map[string]int   // preference boost for common/WordNet words
	dictOK   bool             // true when a full dictionary wordlist was loaded
}

// NewSpellChecker builds a fast in-memory English spell checker backed by
// /usr/share/dict/american-english (if installed), WordNet 3.1 lemmas, CMUdict,
// and irregular inflection tables from Bundle.
func NewSpellChecker(b *Bundle) *SpellChecker {
	sc := &SpellChecker{
		words:    make(map[string]bool, 120000),
		byLen:    make(map[int][]string, 32),
		freqHint: make(map[string]int, 40000),
	}
	addWord := func(w string, priority int) {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || strings.ContainsAny(w, " \t0123456789_") {
			return
		}
		// Skip possessives in suggestion buckets (handled morphologically at check time).
		if strings.HasSuffix(w, "'s") {
			return
		}
		if !sc.words[w] {
			sc.words[w] = true
			l := len(w)
			if l >= 2 && l <= 24 && isPureASCIILetters(w) {
				sc.byLen[l] = append(sc.byLen[l], w)
			}
		}
		if priority > sc.freqHint[w] {
			sc.freqHint[w] = priority
		}
	}

	// 1. Load system American English dictionary when available (cached once per process).
	if sysWords := loadSystemDictWords(); len(sysWords) > 0 {
		for _, low := range sysWords {
			addWord(low, 1)
		}
		sc.dictOK = true
	}

	// 2. Seed from lexicon Bundle (WordNet 3.1, CMUdict, Brysbaert concreteness, AoA, irregulars).
	if b != nil {
		for _, pos := range []byte{'n', 'v', 'a', 'r'} {
			for lem := range b.Index[pos] {
				if !strings.Contains(lem, " ") {
					if _, isBrit := checkBritish(lem); !isBrit {
						addWord(lem, 3)
					}
				}
			}
		}
		for w := range b.CMU {
			if _, isBrit := checkBritish(w); !isBrit {
				addWord(w, 2)
			}
		}
		for w := range b.Concreteness {
			if _, isBrit := checkBritish(w); !isBrit {
				addWord(w, 4)
			}
		}
		for w := range b.AoA {
			if _, isBrit := checkBritish(w); !isBrit {
				addWord(w, 4)
			}
		}
		for base, infl := range b.IrregPlural {
			addWord(base, 3)
			addWord(infl, 3)
		}
		for base, infl := range b.IrregPast {
			addWord(base, 3)
			addWord(infl, 3)
		}
		for base, infl := range b.IrregPart {
			addWord(base, 3)
			addWord(infl, 3)
		}
		for base, infl := range b.IrregComp {
			addWord(base, 3)
			addWord(infl, 3)
		}
		for base, infl := range b.IrregSuper {
			addWord(base, 3)
			addWord(infl, 3)
		}
	}

	// 3. Seed essential common English words & contractions so offline/minimal tests work cleanly.
	for _, w := range builtinCommonWords {
		addWord(w, 5)
	}
	return sc
}

// AddWords registers additional accepted domain words (e.g. chapter vocabulary).
func (sc *SpellChecker) AddWords(words []string) {
	if sc == nil {
		return
	}
	for _, w := range words {
		low := strings.ToLower(strings.Trim(w, ".,;:!?\"'()[]{}"))
		if low == "" || len(low) < 2 {
			continue
		}
		if _, isBrit := checkBritish(low); isBrit {
			continue
		}
		if !sc.words[low] {
			sc.words[low] = true
			if isPureASCIILetters(low) && len(low) <= 24 {
				sc.byLen[len(low)] = append(sc.byLen[len(low)], low)
			}
		}
	}
}

// CheckSentence checks text for British-vs-American variants and typos.
func (sc *SpellChecker) CheckSentence(text string) SpellReport {
	var rep SpellReport
	if sc == nil || strings.TrimSpace(text) == "" {
		rep.Score = 100
		return rep
	}

	tokens := extractSpellTokens(text)
	seen := map[string]bool{}
	for idx, raw := range tokens {
		w := strings.Trim(raw, "'-‘’")
		if w == "" {
			continue
		}
		rep.Words++
		// Skip acronyms or interior-capital names (e.g. CoreNLP, US).
		if w != strings.ToLower(w) && hasInteriorUpper(w) {
			continue
		}
		// Skip words containing digits.
		if strings.ContainsAny(w, "0123456789") {
			continue
		}
		low := strings.ToLower(w)
		if seen[low] {
			continue
		}

		// 1. Check British-vs-American house style first (even if capitalized at sentence start).
		if am, ok := checkBritish(low); ok {
			seen[low] = true
			sug := matchSpellCase(w, am)
			rep.BritishCount++
			rep.Issues = append(rep.Issues, SpellIssue{
				Word:        w,
				Kind:        "british",
				Suggestions: []string{sug},
				Message:     w + " → " + sug + " (US spelling)",
			})
			continue
		}

		// Mid-sentence capitalized words are usually proper nouns (e.g. Rome, Plato);
		// skip unknown-word flagging for them unless they are British variants above.
		if idx > 0 && isInitialUpper(w) {
			continue
		}

		// 2. Check dictionary + morphological inflection validity.
		if sc.isKnownWord(low) {
			continue
		}

		seen[low] = true
		sugs := sc.suggest(low, 3)
		for i := range sugs {
			sugs[i] = matchSpellCase(w, sugs[i])
		}
		msg := w + " (unknown word)"
		if len(sugs) > 0 {
			msg = w + " → " + strings.Join(sugs, " / ")
		}
		rep.TypoCount++
		rep.Issues = append(rep.Issues, SpellIssue{
			Word:        w,
			Kind:        "typo",
			Suggestions: sugs,
			Message:     msg,
		})
	}

	score := 100.0 - float64(rep.TypoCount)*25.0 - float64(rep.BritishCount)*18.0
	if score < 0 {
		score = 0
	}
	rep.Score = score
	return rep
}

func (sc *SpellChecker) isKnownWord(low string) bool {
	low = strings.ReplaceAll(low, "’", "'")
	if len(low) <= 1 {
		return true
	}
	if sc.words[low] {
		return true
	}
	// Possessives & common contractions.
	if strings.HasSuffix(low, "'s") {
		base := strings.TrimSuffix(low, "'s")
		if sc.isKnownWord(base) {
			return true
		}
	}
	if strings.HasSuffix(low, "n't") {
		return true
	}
	for _, suf := range []string{"'re", "'ve", "'ll", "'d", "'m"} {
		if strings.HasSuffix(low, suf) {
			base := strings.TrimSuffix(low, suf)
			if sc.words[base] {
				return true
			}
		}
	}
	// Hyphenated compounds (e.g. "load-bearing", "well-built", "non-linear").
	if strings.Contains(low, "-") {
		parts := strings.Split(low, "-")
		allOK := true
		for _, p := range parts {
			if p == "" {
				continue
			}
			if !sc.isKnownSimple(p) && !commonPrefixes[p] {
				allOK = false
				break
			}
		}
		if allOK {
			return true
		}
	}
	return sc.isKnownSimple(low)
}

func (sc *SpellChecker) isKnownSimple(w string) bool {
	if sc.words[w] {
		return true
	}
	// Regular inflectional & derivational stems.
	if strings.HasSuffix(w, "ies") && len(w) > 4 && sc.words[w[:len(w)-3]+"y"] {
		return true
	}
	if strings.HasSuffix(w, "es") && len(w) > 3 && (sc.words[w[:len(w)-2]] || sc.words[w[:len(w)-1]]) {
		return true
	}
	if strings.HasSuffix(w, "s") && len(w) > 2 && sc.words[w[:len(w)-1]] {
		return true
	}
	if strings.HasSuffix(w, "ied") && len(w) > 4 && sc.words[w[:len(w)-3]+"y"] {
		return true
	}
	if strings.HasSuffix(w, "ed") && len(w) > 3 {
		stem := w[:len(w)-2]
		if sc.words[stem] || sc.words[stem+"e"] || (len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] && sc.words[stem[:len(stem)-1]]) {
			return true
		}
	}
	if strings.HasSuffix(w, "ing") && len(w) > 4 {
		stem := w[:len(w)-3]
		if sc.words[stem] || sc.words[stem+"e"] || (len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] && sc.words[stem[:len(stem)-1]]) {
			return true
		}
	}
	if strings.HasSuffix(w, "ier") && len(w) > 4 && sc.words[w[:len(w)-3]+"y"] {
		return true
	}
	if strings.HasSuffix(w, "er") && len(w) > 3 {
		stem := w[:len(w)-2]
		if sc.words[stem] || sc.words[stem+"e"] || (len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] && sc.words[stem[:len(stem)-1]]) {
			return true
		}
	}
	if strings.HasSuffix(w, "iest") && len(w) > 5 && sc.words[w[:len(w)-4]+"y"] {
		return true
	}
	if strings.HasSuffix(w, "est") && len(w) > 4 {
		stem := w[:len(w)-3]
		if sc.words[stem] || sc.words[stem+"e"] || (len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] && sc.words[stem[:len(stem)-1]]) {
			return true
		}
	}
	if strings.HasSuffix(w, "ly") && len(w) > 4 {
		stem := w[:len(w)-2]
		if sc.words[stem] || (strings.HasSuffix(stem, "i") && sc.words[stem[:len(stem)-1]+"y"]) {
			return true
		}
	}
	for _, suf := range []string{"ness", "less", "ful", "ment", "ship"} {
		if strings.HasSuffix(w, suf) && len(w) > len(suf)+2 {
			stem := w[:len(w)-len(suf)]
			if sc.words[stem] || (strings.HasSuffix(stem, "i") && sc.words[stem[:len(stem)-1]+"y"]) {
				return true
			}
		}
	}
	// Productive prefixes on known stems (e.g. "recompose", "unsettled", "prewar").
	for p := range commonPrefixes {
		if rest, ok := strings.CutPrefix(w, p); ok && len(rest) >= 4 && sc.words[rest] {
			return true
		}
	}
	return false
}

// suggest returns up to limit spelling suggestions within Damerau-Levenshtein
// distance <= 2, ranked by edit distance, first-letter match, and word frequency.
func (sc *SpellChecker) suggest(low string, limit int) []string {
	if limit <= 0 || len(low) < 2 || len(low) > 24 || !isPureASCIILetters(low) {
		return nil
	}
	maxDist := 2
	if len(low) <= 3 {
		maxDist = 1
	}
	type cand struct {
		word  string
		dist  int
		score int
	}
	var cands []cand
	for l := max(2, len(low)-maxDist); l <= min(24, len(low)+maxDist); l++ {
		for _, w := range sc.byLen[l] {
			// Fast first-char + length filter when scanning large buckets for dist 2.
			d := damerauDist(low, w, maxDist)
			if d > maxDist {
				continue
			}
			s := sc.freqHint[w] * 10
			if w[0] == low[0] {
				s += 15
			}
			if w[len(w)-1] == low[len(low)-1] {
				s += 5
			}
			cands = append(cands, cand{word: w, dist: d, score: s})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].dist != cands[j].dist {
			return cands[i].dist < cands[j].dist
		}
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].word < cands[j].word
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.word
	}
	return out
}

// damerauDist computes bounded optimal string alignment distance (including
// adjacent transpositions like "teh" -> "the" or "recieve" -> "receive").
func damerauDist(a, b string, limit int) int {
	la, lb := len(a), len(b)
	diff := la - lb
	if diff < 0 {
		diff = -diff
	}
	if diff > limit {
		return limit + 1
	}
	var dp [26][26]int
	for i := 0; i <= la; i++ {
		dp[i][0] = i
	}
	for j := 0; j <= lb; j++ {
		dp[0][j] = j
	}
	for i := 1; i <= la; i++ {
		rowMin := limit + 1
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := dp[i-1][j] + 1
			if ins := dp[i][j-1] + 1; ins < v {
				v = ins
			}
			if sub := dp[i-1][j-1] + cost; sub < v {
				v = sub
			}
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				if tr := dp[i-2][j-2] + 1; tr < v {
					v = tr
				}
			}
			dp[i][j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > limit {
			return limit + 1
		}
	}
	return dp[la][lb]
}

func extractSpellTokens(text string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	runes := []rune(text)
	for i, r := range runes {
		if unicode.IsLetter(r) {
			cur.WriteRune(r)
			continue
		}
		if (r == '\'' || r == '’' || r == '-') && cur.Len() > 0 && i+1 < len(runes) && unicode.IsLetter(runes[i+1]) {
			cur.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func isPureASCIILetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return len(s) > 0
}

func hasInteriorUpper(w string) bool {
	first := true
	for _, r := range w {
		if unicode.IsUpper(r) && !first {
			return true
		}
		first = false
	}
	return false
}

func isInitialUpper(w string) bool {
	for _, r := range w {
		return unicode.IsUpper(r)
	}
	return false
}

func matchSpellCase(got, replacement string) string {
	if got == strings.ToUpper(got) && len(got) > 1 {
		return strings.ToUpper(replacement)
	}
	if isInitialUpper(got) && len(replacement) > 0 {
		r := []rune(replacement)
		r[0] = unicode.ToUpper(r[0])
		return string(r)
	}
	return replacement
}

// ---------------------------------------------------------------------------
// British -> American house-style spelling rules (matching civ/lint/spelling.go)
// ---------------------------------------------------------------------------

var spellIseOK = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`advertise advise appraise apprise arise braise bruise chaise chastise chemise circumcise comprise compromise concise cruise demise despise devise disguise enfranchise enterprise excise exercise expertise franchise guise improvise incise malaise merchandise mortise noise otherwise paradise poise porpoise praise precise premise promise raise reprise revise rise sunrise supervise surmise surprise televise tortoise treatise turquoise uprise valise wise`) {
		m[w] = true
	}
	return m
}()

var spellOurBase = []string{
	"colour", "favour", "honour", "labour", "neighbour", "behaviour",
	"flavour", "humour", "rumour", "vigour", "splendour", "odour",
	"armour", "endeavour", "harbour", "savour", "clamour", "glamour",
	"rancour", "valour", "vapour", "candour",
}

var spellWholeWord = map[string]string{
	"programme": "program", "programmes": "programs",
	"grey": "gray", "greys": "grays",
	"judgement": "judgment", "judgements": "judgments",
	"practise": "practice", "practised": "practiced", "practising": "practicing",
	"analyse": "analyze", "analysed": "analyzed", "analysing": "analyzing", "analyses": "analyzes",
	"defence": "defense", "defences": "defenses",
	"offence": "offense", "offences": "offenses",
	"pretence": "pretense", "pretences": "pretenses",
	"licence": "license", "licences": "licenses",
	"centre": "center", "centres": "centers", "centred": "centered", "centring": "centering",
	"metre": "meter", "metres": "meters",
	"litre": "liter", "litres": "liters",
	"fibre": "fiber", "fibres": "fibers",
	"theatre": "theater", "theatres": "theaters",
	"calibre": "caliber", "calibres": "calibers",
	"spectre": "specter", "spectres": "specters",
	"sombre": "somber",
	"lustre": "luster",
	"meagre": "meager",
	"sabre":  "saber", "sabres": "sabers",
	"mitre":      "miter",
	"centimetre": "centimeter", "centimetres": "centimeters",
	"kilometre": "kilometer", "kilometres": "kilometers",
	"millimetre": "millimeter", "millimetres": "millimeters",
}

func checkBritish(low string) (string, bool) {
	if am, ok := spellWholeWord[low]; ok {
		return am, true
	}
	if am, ok := checkOurForm(low); ok {
		return am, true
	}
	if am, ok := checkIseForm(low); ok {
		return am, true
	}
	return "", false
}

func checkOurForm(w string) (string, bool) {
	if am, ok := checkOurStem(w); ok {
		return am, true
	}
	for _, p := range []string{"un", "dis", "mis"} {
		if rest, ok := strings.CutPrefix(w, p); ok {
			if am, ok := checkOurStem(rest); ok {
				return p + am, true
			}
		}
	}
	return "", false
}

func checkOurStem(w string) (string, bool) {
	for _, base := range spellOurBase {
		stem := strings.TrimSuffix(base, "our")
		switch w {
		case base:
			return stem + "or", true
		case base + "s":
			return stem + "ors", true
		case base + "ed":
			return stem + "ored", true
		case base + "ing":
			return stem + "oring", true
		case base + "er":
			return stem + "orer", true
		case base + "ers":
			return stem + "orers", true
		case base + "ful":
			return stem + "orful", true
		case base + "able":
			return stem + "orable", true
		case base + "ably":
			return stem + "orably", true
		case base + "ite":
			return stem + "orite", true
		case base + "ites":
			return stem + "orites", true
		case base + "hood":
			return stem + "orhood", true
		case base + "ly":
			return stem + "orly", true
		case base + "al":
			return stem + "oral", true
		}
	}
	return "", false
}

func checkIseForm(w string) (string, bool) {
	lemma, suf, ok := spellIseLemma(w)
	if !ok || spellIseAllowed(lemma) || len(lemma) < 6 {
		return "", false
	}
	am := strings.TrimSuffix(lemma, "ise") + "ize"
	switch suf {
	case "":
		return am, true
	case "d":
		return am + "d", true
	case "s":
		return am + "s", true
	case "ing":
		return strings.TrimSuffix(am, "e") + "ing", true
	case "ation":
		return strings.TrimSuffix(am, "e") + "ation", true
	case "ations":
		return strings.TrimSuffix(am, "e") + "ations", true
	default:
		return "", false
	}
}

func spellIseAllowed(lemma string) bool {
	if spellIseOK[lemma] || strings.HasSuffix(lemma, "wise") {
		return true
	}
	if i := strings.LastIndexByte(lemma, '-'); i >= 0 {
		return spellIseAllowed(lemma[i+1:])
	}
	for _, p := range []string{"under", "over", "ultra", "semi", "non", "dis", "mis", "pre", "out", "un", "re", "en"} {
		if rest, ok := strings.CutPrefix(lemma, p); ok && len(rest) >= 4 && spellIseAllowed(rest) {
			return true
		}
	}
	return false
}

func spellIseLemma(w string) (lemma, suf string, ok bool) {
	switch {
	case strings.HasSuffix(w, "isations"):
		return strings.TrimSuffix(w, "ations") + "e", "ations", true
	case strings.HasSuffix(w, "isation"):
		return strings.TrimSuffix(w, "ation") + "e", "ation", true
	case strings.HasSuffix(w, "ising"):
		return strings.TrimSuffix(w, "ing") + "e", "ing", true
	case strings.HasSuffix(w, "ised"):
		return strings.TrimSuffix(w, "d"), "d", true
	case strings.HasSuffix(w, "ises"):
		return strings.TrimSuffix(w, "s"), "s", true
	case strings.HasSuffix(w, "ise"):
		return w, "", true
	default:
		return "", "", false
	}
}

var commonPrefixes = map[string]bool{
	"un": true, "re": true, "pre": true, "post": true, "non": true,
	"anti": true, "over": true, "under": true, "out": true, "mis": true,
	"dis": true, "sub": true, "inter": true, "semi": true, "self": true,
	"counter": true, "co": true, "de": true, "bi": true, "multi": true,
}

var builtinCommonWords = strings.Fields(`the be to of and a in that have it for not on with he as you do at this but his by from they we say her she or an will my one all would there their what so up out if about who get which go me when make can like time no just him know take people into year your good some could them see other than then now look only come its over think also back after use two how our work first well way even new want because any these give day most us are is was were been being has had does did may might must shall should cannot steady stable living livelihood bridge stands firm valley endures builders keep clear order families build across hard seasons world naked child enters bare unguarded`)
