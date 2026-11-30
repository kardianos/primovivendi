package main

import (
	"fmt"
	"strings"
	"unicode"

	"po/civ/sys/corenlp"
	"po/civ/sys/lexicon"
)

// GrammarIssue describes one grammatical or mechanical finding on a sentence.
type GrammarIssue struct {
	Kind     string `json:"kind"`     // a_an, duplicate, aux_form, agreement, pron_case, comparative, punct, cap, fragment, splice
	Severity string `json:"severity"` // "fix" (hard error) or "watch" (soft check)
	Span     string `json:"span,omitempty"`
	FixFrom  string `json:"fix_from,omitempty"`
	FixTo    string `json:"fix_to,omitempty"`
	Message  string `json:"message"`
}

// GrammarReport summarizes pure-Go grammatical and mechanical checks for a sentence.
type GrammarReport struct {
	Issues    []GrammarIssue `json:"issues,omitempty"`
	HardCount int            `json:"hard_count"`
	SoftCount int            `json:"soft_count"`
	Score     float64        `json:"score"` // 0..100
}

// CheckGrammar runs fast, deterministic pure-Go grammar and mechanics checks
// using the sentence text, its dependency/POS tree, and lexicon resources
// (CMUdict pronunciations + irregular inflection tables).
func CheckGrammar(text string, tree *corenlp.Tree, lex *lexicon.Bundle) GrammarReport {
	var rep GrammarReport
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		rep.Score = 100
		return rep
	}

	add := func(iss GrammarIssue) {
		if iss.Severity == "fix" {
			rep.HardCount++
		} else {
			iss.Severity = "watch"
			rep.SoftCount++
		}
		rep.Issues = append(rep.Issues, iss)
	}

	// 1. Text-level mechanics: unmatched delimiters, doubled punctuation, opener case, terminal punct.
	checkPunctAndCase(trimmed, add)

	if tree == nil || tree.N() == 0 {
		tree = corenlp.ParseFallback(trimmed)
	}

	// 2. Duplicate adjacent words ("the the", "to to").
	checkDuplicateWords(tree, add)

	// 3. Phonetic article agreement ("a" vs "an") using CMUdict + phonetic rules.
	checkArticleAgreement(tree, lex, add)

	// 4. Auxiliary + wrong irregular past/participle ("has went", "was took", "did went", "to went").
	checkAuxAndInfinitiveForms(tree, lex, add)

	// 5. Comparative "more/less/better ... then" -> "than".
	checkComparativeThen(tree, add)

	// 6. Pronoun case ("between you and I", "for we", sentence-initial "him walked").
	checkPronounCase(tree, add)

	// 7. Subject-verb agreement (including existential "there is/are") via UD tree.
	checkSubjectVerbAgreement(tree, add)

	// 8. Sentence completeness (missing finite verb) & comma splices.
	checkClauseMechanics(tree, add)

	score := 100.0 - float64(rep.HardCount)*22.0 - float64(rep.SoftCount)*10.0
	if score < 0 {
		score = 0
	}
	rep.Score = score
	return rep
}

func checkPunctAndCase(s string, add func(GrammarIssue)) {
	// Check opening capitalization (skip leading quotes/brackets).
	firstWordStart := -1
	for i, r := range s {
		if unicode.IsSpace(r) || strings.ContainsRune(`"'“”‘’([—–`, r) {
			continue
		}
		if unicode.IsLetter(r) {
			if unicode.IsLower(r) {
				firstWordStart = i
			}
		}
		break
	}
	if firstWordStart >= 0 {
		rest := s[firstWordStart:]
		end := strings.IndexFunc(rest, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' && r != '-' })
		w := rest
		if end > 0 {
			w = rest[:end]
		}
		if w != "" {
			r := []rune(w)
			capW := string(unicode.ToUpper(r[0])) + string(r[1:])
			add(GrammarIssue{
				Kind:     "cap",
				Severity: "watch",
				Span:     w,
				FixFrom:  w,
				FixTo:    capW,
				Message:  fmt.Sprintf("sentence starts lowercase: %q → %q", w, capW),
			})
		}
	}

	// Check terminal punctuation.
	runes := []rune(s)
	last := runes[len(runes)-1]
	if !strings.ContainsRune(`.?!:;"”’')`, last) {
		add(GrammarIssue{
			Kind:     "punct",
			Severity: "watch",
			Message:  "missing terminal punctuation (. ? !)",
		})
	}

	// Check doubled punctuation (excluding ellipsis "...").
	for _, pair := range []struct{ bad, good string }{
		{",,", ","}, {";;", ";"}, {"::", ":"}, {"??", "?"}, {"!!", "!"},
	} {
		if strings.Contains(s, pair.bad) {
			add(GrammarIssue{
				Kind:     "punct",
				Severity: "fix",
				Span:     pair.bad,
				FixFrom:  pair.bad,
				FixTo:    pair.good,
				Message:  fmt.Sprintf("doubled punctuation %q → %q", pair.bad, pair.good),
			})
		}
	}
	if idx := strings.Index(s, ".."); idx >= 0 {
		// Allow genuine ellipsis "..."
		if !(idx+2 < len(s) && s[idx+2] == '.') && !(idx > 0 && s[idx-1] == '.') {
			add(GrammarIssue{
				Kind:     "punct",
				Severity: "fix",
				Span:     "..",
				FixFrom:  "..",
				FixTo:    ".",
				Message:  `doubled period ".." → "."`,
			})
		}
	}

	// Check balanced parentheses and double quotes.
	parenDepth := 0
	for _, r := range runes {
		if r == '(' {
			parenDepth++
		} else if r == ')' {
			parenDepth--
			if parenDepth < 0 {
				break
			}
		}
	}
	if parenDepth != 0 {
		add(GrammarIssue{
			Kind:     "punct",
			Severity: "fix",
			Message:  "unmatched parentheses ( )",
		})
	}
	// Check balanced double quotes, allowing clean multi-sentence quotations
	// (a single opening quote at sentence start or a single closing quote at sentence end).
	if qCnt := strings.Count(s, `"`); qCnt%2 != 0 {
		multiSentEdge := qCnt == 1 && (strings.HasPrefix(s, `"`) || strings.HasSuffix(s, `"`))
		if !multiSentEdge {
			add(GrammarIssue{
				Kind:     "punct",
				Severity: "fix",
				Message:  `unmatched quotation mark (")`,
			})
		}
	}
	openCurly, closeCurly := strings.Count(s, "“"), strings.Count(s, "”")
	if openCurly != closeCurly {
		multiSentOpen := openCurly == closeCurly+1 && strings.HasPrefix(s, "“")
		multiSentClose := closeCurly == openCurly+1 && strings.HasSuffix(s, "”")
		if !multiSentOpen && !multiSentClose {
			add(GrammarIssue{
				Kind:     "punct",
				Severity: "fix",
				Message:  "unmatched curly quotation marks (“ ”)",
			})
		}
	}
}

func checkDuplicateWords(t *corenlp.Tree, add func(GrammarIssue)) {
	// Genuine English valid repeats like "had had" or "that that" are skipped.
	allowedRepeat := map[string]bool{"had": true, "that": true}
	for i := 1; i < t.N(); i++ {
		if t.IsPunct(i) || t.IsPunct(i+1) {
			continue
		}
		w1 := tokSurface(t, i)
		w2 := tokSurface(t, i+1)
		l1, l2 := strings.ToLower(w1), strings.ToLower(w2)
		if l1 == "" || l1 != l2 || allowedRepeat[l1] {
			continue
		}
		if !isAlphaWord(l1) {
			continue
		}
		pair := w1 + " " + w2
		add(GrammarIssue{
			Kind:     "duplicate",
			Severity: "fix",
			Span:     pair,
			FixFrom:  pair,
			FixTo:    w1,
			Message:  fmt.Sprintf("duplicate word %q → %q", pair, w1),
		})
	}
}

func checkArticleAgreement(t *corenlp.Tree, lex *lexicon.Bundle, add func(GrammarIssue)) {
	for i := 1; i < t.N(); i++ {
		w := tokSurface(t, i)
		lw := strings.ToLower(w)
		if lw != "a" && lw != "an" {
			continue
		}
		next := tokSurface(t, i+1)
		if t.IsPunct(i+1) || !isAlphaWord(next) {
			continue
		}
		// Skip acronyms/abbreviations where letter name drives pronunciation unless obvious.
		if len(next) >= 2 && next == strings.ToUpper(next) {
			continue
		}
		wantAn := startsWithVowelSound(next, lex)
		// Allow traditional 1850-1950 "an historic(al)" / "an habitual" / "an heroic" / "an humble".
		if lw == "an" && periodAnHWords[strings.ToLower(strings.Trim(next, "'-"))] {
			continue
		}
		if lw == "a" && wantAn {
			repl := matchGrammarCase(w, "an")
			add(GrammarIssue{
				Kind:     "a_an",
				Severity: "fix",
				Span:     w + " " + next,
				FixFrom:  w + " " + next,
				FixTo:    repl + " " + next,
				Message:  fmt.Sprintf("article mismatch: %q → %q", w+" "+next, repl+" "+next),
			})
		} else if lw == "an" && !wantAn {
			repl := matchGrammarCase(w, "a")
			add(GrammarIssue{
				Kind:     "a_an",
				Severity: "fix",
				Span:     w + " " + next,
				FixFrom:  w + " " + next,
				FixTo:    repl + " " + next,
				Message:  fmt.Sprintf("article mismatch: %q → %q", w+" "+next, repl+" "+next),
			})
		}
	}
}

var (
	silentHWords = map[string]bool{
		"hour": true, "hours": true, "hourly": true, "honest": true, "honestly": true,
		"honesty": true, "honor": true, "honors": true, "honored": true, "honorable": true,
		"honour": true, "heir": true, "heirs": true, "heiress": true, "heirloom": true,
		"herb": true, "herbs": true, "herbal": true, "homage": true,
	}
	periodAnHWords = map[string]bool{
		"historic": true, "historical": true, "historian": true, "historians": true,
		"habitual": true, "heroic": true, "humble": true, "hotel": true,
	}
	consonantSoundU = []string{
		"uni", "use", "usu", "uti", "ubiq", "ukel", "uran", "eu", "ew", "once", "one", "ouija",
	}
)

func startsWithVowelSound(word string, lex *lexicon.Bundle) bool {
	low := strings.ToLower(strings.Trim(word, "'-"))
	if low == "" {
		return false
	}
	if silentHWords[low] {
		return true
	}
	for _, pref := range consonantSoundU {
		if strings.HasPrefix(low, pref) {
			if pref == "uni" && (strings.HasPrefix(low, "unimp") || strings.HasPrefix(low, "unint") || strings.HasPrefix(low, "uninf") || strings.HasPrefix(low, "uninv")) {
				return true
			}
			if pref == "one" && low != "one" && !strings.HasPrefix(low, "one-") && low != "ones" {
				continue
			}
			return false
		}
	}
	// Note: CMUdict in lex stores only vowel stress digits, not initial consonant
	// phonemes, so use our curated phonetic prefix rules + vowel letter check.
	_ = lex
	return strings.ContainsRune("aeiou", rune(low[0]))
}

// irregularPastToPart maps irregular simple-past forms that differ from their
// past participle (e.g. "went" -> base "go", part "gone") to catch errors like
// "has went", "was took", "did went", "to went".
type irregForms struct {
	base string
	part string
}

var distinctIrregPast = map[string]irregForms{
	"went":   {base: "go", part: "gone"},
	"saw":    {base: "see", part: "seen"},
	"did":    {base: "do", part: "done"},
	"took":   {base: "take", part: "taken"},
	"gave":   {base: "give", part: "given"},
	"wrote":  {base: "write", part: "written"},
	"spoke":  {base: "speak", part: "spoken"},
	"broke":  {base: "break", part: "broken"},
	"chose":  {base: "choose", part: "chosen"},
	"drove":  {base: "drive", part: "driven"},
	"fell":   {base: "fall", part: "fallen"},
	"flew":   {base: "fly", part: "flown"},
	"forgot": {base: "forget", part: "forgotten"},
	"forgave": {base: "forgive", part: "forgiven"},
	"froze":  {base: "freeze", part: "frozen"},
	"grew":   {base: "grow", part: "grown"},
	"knew":   {base: "know", part: "known"},
	"rode":   {base: "ride", part: "ridden"},
	"rose":   {base: "rise", part: "risen"},
	"shook":  {base: "shake", part: "shaken"},
	"stole":  {base: "steal", part: "stolen"},
	"swore":  {base: "swear", part: "sworn"},
	"threw":  {base: "throw", part: "thrown"},
	"wore":   {base: "wear", part: "worn"},
	"began":  {base: "begin", part: "begun"},
	"drank":  {base: "drink", part: "drunk"},
	"rang":   {base: "ring", part: "rung"},
	"sang":   {base: "sing", part: "sung"},
	"sank":   {base: "sink", part: "sunk"},
	"sprang": {base: "spring", part: "sprung"},
	"swam":   {base: "swim", part: "swum"},
	"ate":    {base: "eat", part: "eaten"},
	"bit":    {base: "bite", part: "bitten"},
	"blew":   {base: "blow", part: "blown"},
	"drew":   {base: "draw", part: "drawn"},
	"hid":    {base: "hide", part: "hidden"},
	"mistook": {base: "mistake", part: "mistaken"},
	"undertook": {base: "undertake", part: "undertaken"},
	"forbade": {base: "forbid", part: "forbidden"},
}

func checkAuxAndInfinitiveForms(t *corenlp.Tree, lex *lexicon.Bundle, add func(GrammarIssue)) {
	haveAux := map[string]bool{"have": true, "has": true, "had": true}
	beAux := map[string]bool{"am": true, "is": true, "are": true, "was": true, "were": true, "be": true, "been": true, "being": true}
	doMod := map[string]bool{"do": true, "does": true, "did": true, "will": true, "would": true, "shall": true, "should": true, "can": true, "could": true, "may": true, "might": true, "must": true}

	for i := 1; i < t.N(); i++ {
		if t.IsPunct(i) || t.IsPunct(i+1) {
			continue
		}
		w1 := tokSurface(t, i)
		w2 := tokSurface(t, i+1)
		l1, l2 := strings.ToLower(w1), strings.ToLower(w2)
		ir, isPast := distinctIrregPast[l2]
		if !isPast {
			// Also check Bundle irregulars dynamically if present.
			if lex != nil {
				for base, past := range lex.IrregPast {
					if past == l2 {
						if part, ok := lex.IrregPart[base]; ok && part != past {
							ir = irregForms{base: base, part: part}
							isPast = true
							break
						}
					}
				}
			}
		}
		if !isPast {
			continue
		}
		// Avoid false positives when w2 is used as a noun ("a saw", "the rose").
		if (l2 == "saw" || l2 == "rose" || l2 == "bit" || l2 == "fell" || l2 == "wore") && strings.HasPrefix(t.Toks[i+1].POS, "NN") {
			continue
		}
		if haveAux[l1] || beAux[l1] {
			repl := matchGrammarCase(w2, ir.part)
			add(GrammarIssue{
				Kind:     "aux_form",
				Severity: "fix",
				Span:     w1 + " " + w2,
				FixFrom:  w1 + " " + w2,
				FixTo:    w1 + " " + repl,
				Message:  fmt.Sprintf("past participle needed after %q: %q → %q", w1, w1+" "+w2, w1+" "+repl),
			})
		} else if doMod[l1] || l1 == "to" {
			repl := matchGrammarCase(w2, ir.base)
			add(GrammarIssue{
				Kind:     "aux_form",
				Severity: "fix",
				Span:     w1 + " " + w2,
				FixFrom:  w1 + " " + w2,
				FixTo:    w1 + " " + repl,
				Message:  fmt.Sprintf("base verb needed after %q: %q → %q", w1, w1+" "+w2, w1+" "+repl),
			})
		}
	}
}

func checkComparativeThen(t *corenlp.Tree, add func(GrammarIssue)) {
	compWords := map[string]bool{
		"more": true, "less": true, "rather": true, "other": true,
		"better": true, "worse": true, "greater": true, "smaller": true,
		"larger": true, "higher": true, "lower": true, "longer": true,
		"shorter": true, "stronger": true, "weaker": true, "older": true,
		"younger": true, "faster": true, "slower": true, "closer": true,
		"farther": true, "further": true, "deeper": true, "wider": true,
	}
	for i := 2; i <= t.N(); i++ {
		w := tokSurface(t, i)
		if !strings.EqualFold(w, "then") {
			continue
		}
		// Skip temporal "then" directly before "than" ("more then than now").
		if i < t.N() && strings.EqualFold(tokSurface(t, i+1), "than") {
			continue
		}
		// Look back 1..3 tokens for an immediate comparative without intervening punctuation/clause break.
		for j := i - 1; j >= max(1, i-3); j-- {
			if t.IsPunct(j) {
				break
			}
			lj := strings.ToLower(tokSurface(t, j))
			if lj == "and" || lj == "but" || lj == "if" || lj == "when" || lj == "until" {
				break
			}
			if compWords[lj] || t.Toks[j].POS == "JJR" || t.Toks[j].POS == "RBR" {
				prevW := tokSurface(t, i-1)
				repl := matchGrammarCase(w, "than")
				add(GrammarIssue{
					Kind:     "comparative",
					Severity: "watch",
					Span:     prevW + " " + w,
					FixFrom:  prevW + " " + w,
					FixTo:    prevW + " " + repl,
					Message:  fmt.Sprintf("comparative uses \"than\": %q → %q", prevW+" "+w, prevW+" "+repl),
				})
				break
			}
		}
	}
}

func checkPronounCase(t *corenlp.Tree, add func(GrammarIssue)) {
	prepObj := map[string]bool{
		"between": true, "among": true, "for": true, "with": true, "from": true,
		"against": true, "toward": true, "towards": true, "without": true, "beside": true,
	}
	subjToObj := map[string]string{
		"i": "me", "he": "him", "she": "her", "we": "us", "they": "them",
	}
	objToSubj := map[string]string{
		"him": "he", "her": "she", "them": "they", "me": "I", "us": "we",
	}

	// "between you and I" -> "between you and me" (skip conjunction "for" meaning "because").
	for i := 1; i+3 <= t.N(); i++ {
		l1 := strings.ToLower(tokSurface(t, i))
		if l1 == "for" && (i == 1 || t.Rel[i] == "cc" || t.Rel[i] == "mark" || tokSurface(t, i-1) == "," || tokSurface(t, i-1) == ";") {
			continue
		}
		l3 := strings.ToLower(tokSurface(t, i+2))
		l4 := strings.ToLower(tokSurface(t, i+3))
		if prepObj[l1] && (l3 == "and" || l3 == "or") {
			if obj, ok := subjToObj[l4]; ok {
				span := tokSurface(t, i) + " " + tokSurface(t, i+1) + " " + tokSurface(t, i+2) + " " + tokSurface(t, i+3)
				fix := tokSurface(t, i) + " " + tokSurface(t, i+1) + " " + tokSurface(t, i+2) + " " + matchGrammarCase(tokSurface(t, i+3), obj)
				add(GrammarIssue{
					Kind:     "pron_case",
					Severity: "watch",
					Span:     span,
					FixFrom:  span,
					FixTo:    fix,
					Message:  fmt.Sprintf("object pronoun after %q: %q → %q", tokSurface(t, i), span, fix),
				})
			}
		}
	}

	// Direct object pronoun used as finite clause subject ("Him walked", "Them are").
	// Requires a real UD parse tree (heuristic fallback lacks reliable nsubj tags).
	if t.Fallback {
		return
	}
	for i := 1; i < t.N(); i++ {
		if t.Rel[i] != "nsubj" && t.Rel[i] != "nsubj:pass" {
			continue
		}
		w := tokSurface(t, i)
		lw := strings.ToLower(w)
		if subj, ok := objToSubj[lw]; ok && t.Toks[i].POS == "PRP" {
			// Skip possessive "her" ("Her book is...").
			if lw == "her" && i < t.N() && strings.HasPrefix(t.Toks[i+1].POS, "NN") {
				continue
			}
			repl := matchGrammarCase(w, subj)
			add(GrammarIssue{
				Kind:     "pron_case",
				Severity: "watch",
				Span:     w,
				FixFrom:  w,
				FixTo:    repl,
				Message:  fmt.Sprintf("subject pronoun needed: %q → %q", w, repl),
			})
		}
	}
}

func checkSubjectVerbAgreement(t *corenlp.Tree, add func(GrammarIssue)) {
	// Existential "there is <plural>" / "there are <singular>" check.
	for i := 1; i+2 <= t.N(); i++ {
		l1 := strings.ToLower(tokSurface(t, i))
		l2 := strings.ToLower(tokSurface(t, i+1))
		if l1 != "there" || (l2 != "is" && l2 != "was" && l2 != "are" && l2 != "were") {
			continue
		}
		// Find the noun head following "there is/are" (skip determiners/numbers/adjectives).
		for j := i + 2; j <= min(t.N(), i+5); j++ {
			pos := t.Toks[j].POS
			if pos == "DT" || pos == "JJ" || pos == "JJR" || pos == "JJS" || pos == "RB" || pos == "CD" {
				continue
			}
			if (l2 == "is" || l2 == "was") && pos == "NNS" && !hasDeterminer(t, i+2, j-1, "a", "an", "one", "each", "every", "no") {
				repl := "are"
				if l2 == "was" {
					repl = "were"
				}
				add(GrammarIssue{
					Kind:     "agreement",
					Severity: "watch",
					Span:     tokSurface(t, i) + " " + tokSurface(t, i+1),
					FixFrom:  tokSurface(t, i) + " " + tokSurface(t, i+1),
					FixTo:    tokSurface(t, i) + " " + repl,
					Message:  fmt.Sprintf("plural noun %q after %q — consider %q", tokSurface(t, j), tokSurface(t, i)+" "+tokSurface(t, i+1), tokSurface(t, i)+" "+repl),
				})
			}
			break
		}
	}

	// UD nsubj -> finite verb agreement check (skip on heuristic fallback trees
	// whose POS/dependency tags do not cover open-class verbs reliably).
	if t.Fallback {
		return
	}
	for subj := 1; subj <= t.N(); subj++ {
		if t.Rel[subj] != "nsubj" && t.Rel[subj] != "nsubj:pass" {
			continue
		}
		v := t.Head[subj]
		if v <= 0 || v > t.N() {
			continue
		}
		// If the verb has a modal ("can", "will", "must") or auxiliary governing it, check the finite aux instead.
		finite := v
		for _, k := range t.Kids[v] {
			if (t.Rel[k] == "aux" || t.Rel[k] == "aux:pass" || t.Rel[k] == "cop") && k < finite {
				finite = k
			}
		}
		fPOS := t.Toks[finite].POS
		fWord := strings.ToLower(tokSurface(t, finite))
		if fPOS == "MD" || fPOS == "VBD" && fWord != "was" && fWord != "were" {
			continue // modals and regular past tense don't inflect for number
		}

		// Determine subject number cleanly; skip ambiguous cases (rel pronouns, "who/that/which", mass/collective nouns).
		sWord := strings.ToLower(tokSurface(t, subj))
		sPOS := t.Toks[subj].POS
		if sWord == "who" || sWord == "that" || sWord == "which" || sWord == "what" || sWord == "none" || sWord == "all" || sWord == "some" || sWord == "most" || sWord == "half" {
			continue
		}
		// Coordinated subject ("A and B") is plural.
		isCoordAnd := false
		for _, k := range t.Kids[subj] {
			if t.Rel[k] == "conj" {
				for _, cc := range t.Kids[k] {
					if t.Rel[cc] == "cc" && strings.EqualFold(tokSurface(t, cc), "and") {
						isCoordAnd = true
					}
				}
			}
		}

		subjNum := "" // "sg" or "pl"
		switch {
		case isCoordAnd:
			subjNum = "pl"
		case sPOS == "NNS" || sPOS == "NNPS" || irregPluralNouns[sWord]:
			subjNum = "pl"
		case collectiveNouns[sWord]:
			continue // collective nouns can legitimately take singular or plural verbs
		case sWord == "they" || sWord == "we" || sWord == "you" || sWord == "these" || sWord == "those":
			subjNum = "pl"
		case sWord == "he" || sWord == "she" || sWord == "it" || sWord == "this":
			subjNum = "sg"
		case sPOS == "NN" && !strings.HasSuffix(sWord, "s"):
			subjNum = "sg"
		default:
			continue
		}

		// Flag clear mismatches only (high precision!).
		if subjNum == "pl" && (fPOS == "VBZ" || fWord == "is" || fWord == "was" || fWord == "has" || fWord == "does") {
			fix := ""
			switch fWord {
			case "is":
				fix = "are"
			case "was":
				fix = "were"
			case "has":
				fix = "have"
			case "does":
				fix = "do"
			}
			iss := GrammarIssue{
				Kind:     "agreement",
				Severity: "watch",
				Span:     tokSurface(t, subj) + " … " + tokSurface(t, finite),
				Message:  fmt.Sprintf("possible subject–verb agreement: plural %q with singular %q", tokSurface(t, subj), tokSurface(t, finite)),
			}
			if fix != "" && finite == subj+1 {
				iss.FixFrom = tokSurface(t, subj) + " " + tokSurface(t, finite)
				iss.FixTo = tokSurface(t, subj) + " " + matchGrammarCase(tokSurface(t, finite), fix)
			}
			add(iss)
		} else if subjNum == "sg" && (fWord == "are" || fWord == "were" || fWord == "have" || fWord == "do") {
			// Skip counterfactual "if ... were".
			if fWord == "were" && hasWordBefore(t, subj, "if") {
				continue
			}
			// Skip base infinitive after modal/do/to.
			if (fWord == "have" || fWord == "do") && finite > 1 && (t.Toks[finite-1].POS == "MD" || strings.EqualFold(tokSurface(t, finite-1), "to")) {
				continue
			}
			fix := ""
			switch fWord {
			case "are":
				fix = "is"
			case "were":
				fix = "was"
			case "have":
				fix = "has"
			case "do":
				fix = "does"
			}
			iss := GrammarIssue{
				Kind:     "agreement",
				Severity: "watch",
				Span:     tokSurface(t, subj) + " … " + tokSurface(t, finite),
				Message:  fmt.Sprintf("possible subject–verb agreement: singular %q with plural %q", tokSurface(t, subj), tokSurface(t, finite)),
			}
			if fix != "" && finite == subj+1 {
				iss.FixFrom = tokSurface(t, subj) + " " + tokSurface(t, finite)
				iss.FixTo = tokSurface(t, subj) + " " + matchGrammarCase(tokSurface(t, finite), fix)
			}
			add(iss)
		}
	}
}

func checkClauseMechanics(t *corenlp.Tree, add func(GrammarIssue)) {
	// Fragment and comma-splice detection require genuine POS and dependency tags
	// (ParseFallback only knows a tiny closed verb list and would mis-tag regular verbs).
	if t == nil || t.Fallback {
		return
	}
	// 1. Missing finite verb (fragment) when sentence has >= 5 words.
	if t.Words() >= 5 {
		hasFinite := false
		for i := 1; i <= t.N(); i++ {
			pos := t.Toks[i].POS
			if pos == "VBZ" || pos == "VBP" || pos == "VBD" || pos == "MD" || t.Rel[i] == "cop" {
				hasFinite = true
				break
			}
			// Imperative opener (VB as root or token 1).
			if pos == "VB" && (i == t.Root || i == 1) {
				hasFinite = true
				break
			}
		}
		// Skip idiomatic correlative comparatives ("The better the mason, the stronger the wall.").
		if !hasFinite && !isCorrelativeComparative(t) {
			add(GrammarIssue{
				Kind:     "fragment",
				Severity: "watch",
				Message:  "possible sentence fragment (no finite verb detected)",
			})
		}
	}

	// 2. Comma splice: parataxis clause joined directly after a comma with its own subject & finite verb.
	for i := 1; i <= t.N(); i++ {
		if t.Rel[i] != "parataxis" {
			continue
		}
		lo := t.Lo[i]
		if lo <= 2 || tokSurface(t, lo-1) != "," {
			continue
		}
		hasSubj := false
		for _, k := range t.Kids[i] {
			if corenlp.SubjRels[t.Rel[k]] {
				hasSubj = true
				break
			}
		}
		pos := t.Toks[i].POS
		if hasSubj && (pos == "VBZ" || pos == "VBP" || pos == "VBD") {
			add(GrammarIssue{
				Kind:     "splice",
				Severity: "watch",
				Span:     tokSurface(t, i),
				Message:  fmt.Sprintf("possible comma splice before %q (consider semicolon, period, or conjunction)", tokSurface(t, lo)),
			})
		}
	}
}

var (
	irregPluralNouns = map[string]bool{
		"people": true, "men": true, "women": true, "children": true, "feet": true,
		"teeth": true, "mice": true, "geese": true, "oxen": true, "police": true,
		"cattle": true, "folk": true, "clergy": true, "data": true, "criteria": true,
		"phenomena": true, "brethren": true,
	}
	collectiveNouns = map[string]bool{
		"family": true, "crowd": true, "staff": true, "majority": true, "minority": true,
		"number": true, "couple": true, "pair": true, "group": true, "team": true,
		"public": true, "militia": true, "series": true, "species": true, "fish": true,
		"sheep": true, "deer": true, "media": true, "jury": true, "council": true,
	}
)

func isCorrelativeComparative(t *corenlp.Tree) bool {
	if t == nil || t.N() < 5 || !strings.EqualFold(tokSurface(t, 1), "the") {
		return false
	}
	if t.Toks[2].POS != "JJR" && t.Toks[2].POS != "RBR" && !strings.EqualFold(tokSurface(t, 2), "more") && !strings.EqualFold(tokSurface(t, 2), "less") {
		return false
	}
	for i := 3; i < t.N()-1; i++ {
		if tokSurface(t, i) == "," && strings.EqualFold(tokSurface(t, i+1), "the") {
			return true
		}
	}
	return false
}

func tokSurface(t *corenlp.Tree, i int) string {
	if t == nil || i < 1 || i > t.N() {
		return ""
	}
	if t.Toks[i].Orig != "" {
		return t.Toks[i].Orig
	}
	return t.Toks[i].Word
}

func isAlphaWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

func hasDeterminer(t *corenlp.Tree, lo, hi int, words ...string) bool {
	for i := lo; i <= hi && i <= t.N(); i++ {
		lw := strings.ToLower(tokSurface(t, i))
		for _, w := range words {
			if lw == w {
				return true
			}
		}
	}
	return false
}

func hasWordBefore(t *corenlp.Tree, before int, target string) bool {
	for i := 1; i < before && i <= t.N(); i++ {
		if strings.EqualFold(tokSurface(t, i), target) {
			return true
		}
	}
	return false
}

func matchGrammarCase(got, repl string) string {
	if got == "" || repl == "" {
		return repl
	}
	if got == strings.ToUpper(got) && len(got) > 1 {
		return strings.ToUpper(repl)
	}
	rGot := []rune(got)
	if unicode.IsUpper(rGot[0]) {
		rRep := []rune(repl)
		rRep[0] = unicode.ToUpper(rRep[0])
		return string(rRep)
	}
	return repl
}
