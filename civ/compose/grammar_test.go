package main

import (
	"strings"
	"testing"

	"po/civ/sys/cadence"
	"po/civ/sys/corenlp"
	"po/civ/sys/lexicon"
	"po/civ/sys/ngram"
)

func TestCheckGrammarRules(t *testing.T) {
	lex := &lexicon.Bundle{}

	// 1. Clean prose scores 100.
	clean := CheckGrammar("Families build a steady livelihood across hard seasons.", nil, lex)
	if clean.Score != 100 || len(clean.Issues) != 0 {
		t.Fatalf("expected clean grammar score=100, got %.1f issues=%+v", clean.Score, clean.Issues)
	}

	// 2. Phonetic a/an mismatches (including silent-h "honest" and consonant-y "union").
	art := CheckGrammar("He waited a hour for an union and a apple.", nil, lex)
	aAnHits := 0
	for _, iss := range art.Issues {
		if iss.Kind == "a_an" {
			aAnHits++
		}
	}
	if aAnHits != 3 {
		t.Fatalf("expected 3 a/an issues, got %d: %+v", aAnHits, art.Issues)
	}

	// 3. Duplicate adjacent words.
	dup := CheckGrammar("The the bridge stands firm.", nil, lex)
	foundDup := false
	for _, iss := range dup.Issues {
		if iss.Kind == "duplicate" && iss.FixFrom == "The the" && iss.FixTo == "The" {
			foundDup = true
		}
	}
	if !foundDup {
		t.Fatalf("expected duplicate word fix, got %+v", dup.Issues)
	}

	// 4. Auxiliary + irregular past instead of past participle ("has went" -> "has gone").
	aux := CheckGrammar("She has went to the river and did saw it.", nil, lex)
	auxHits := 0
	for _, iss := range aux.Issues {
		if iss.Kind == "aux_form" {
			auxHits++
		}
	}
	if auxHits != 2 {
		t.Fatalf("expected 2 aux_form issues, got %d: %+v", auxHits, aux.Issues)
	}

	// 5. Comparative "more ... then" -> "than" and "between you and I" -> "between you and me".
	comp := CheckGrammar("Between you and I, truth matters more then pride.", nil, lex)
	hasPron, hasComp := false, false
	for _, iss := range comp.Issues {
		if iss.Kind == "pron_case" {
			hasPron = true
		}
		if iss.Kind == "comparative" {
			hasComp = true
		}
	}
	if !hasPron || !hasComp {
		t.Fatalf("expected pron_case and comparative findings, got %+v", comp.Issues)
	}

	// 6. Unmatched quotes & lowercase opener.
	punct := CheckGrammar(`the bridge "stands firm.`, nil, lex)
	hasCap, hasQuote := false, false
	for _, iss := range punct.Issues {
		if iss.Kind == "cap" {
			hasCap = true
		}
		if iss.Kind == "punct" && strings.Contains(iss.Message, "quotation") {
			hasQuote = true
		}
	}
	if !hasCap || !hasQuote {
		t.Fatalf("expected cap and unmatched quote issues, got %+v", punct.Issues)
	}

	// 7. Subject-verb agreement via dependency tree ("Builders is" / "He are").
	tr := &corenlp.Tree{
		Text: "He are steady.",
		Toks: []corenlp.Tok{
			{},
			{Index: 1, Word: "He", Orig: "He", Lemma: "he", POS: "PRP"},
			{Index: 2, Word: "are", Orig: "are", Lemma: "be", POS: "VBP"},
			{Index: 3, Word: "steady", Orig: "steady", Lemma: "steady", POS: "JJ"},
			{Index: 4, Word: ".", Orig: ".", Lemma: ".", POS: "."},
		},
		Head: []int{0, 3, 3, 0, 3},
		Rel:  []string{"", "nsubj", "cop", "root", "punct"},
		Kids: [][]int{{}, nil, nil, {1, 2, 4}, nil},
		Root: 3,
	}
	agr := CheckGrammar(tr.Text, tr, lex)
	foundAgr := false
	for _, iss := range agr.Issues {
		if iss.Kind == "agreement" && iss.FixTo == "He is" {
			foundAgr = true
		}
	}
	if !foundAgr {
		t.Fatalf("expected subject-verb agreement issue with fix 'He is', got %+v", agr.Issues)
	}
}

func TestNgramDetailReportsWordsAndBigrams(t *testing.T) {
	m := ngram.NewEmpty()
	d := m.Detail("Builders keep clear order.")
	if len(d.Words) < 4 {
		t.Fatalf("expected >=4 word stats, got %+v", d.Words)
	}
	if len(d.WeakBigrams) < 3 {
		t.Fatalf("expected >=3 bigram stats, got %+v", d.WeakBigrams)
	}
}

func TestAuditFixesCadenceMudCMUMutationGrammarAndSpelling(t *testing.T) {
	lex := &lexicon.Bundle{
		Concreteness: map[string]float64{
			"horse": 4.9, "hour": 3.5, "birth": 3.6, "stone": 4.9, "bridge": 4.8,
			"preservation": 2.1, "institution": 2.3, "authority": 2.2,
		},
		CMU: map[string][]string{
			"on":    {"1"},
			"over":  {"1", "0"},
			"horse": {"1"},
		},
	}

	// 1. Concrete prose "within an hour of birth" must NOT be flagged as prepositional mud.
	mClean := cadence.ScoreSentence("A young horse can stand and walk within an hour of birth.", lex)
	if mClean.MudCount != 0 || len(mClean.MudSpans) != 0 {
		t.Fatalf("expected 0 prepositional mud on concrete idiom, got count=%d spans=%v", mClean.MudCount, mClean.MudSpans)
	}

	// 2. Genuine abstract/Latinate chain IS flagged with exact span.
	mMud := cadence.ScoreSentence("The council argued for the preservation of the institution of authority.", lex)
	if mMud.MudCount < 2 || len(mMud.MudSpans) == 0 {
		t.Fatalf("expected abstract prepositional mud >= 2 with spans, got count=%d spans=%v", mMud.MudCount, mMud.MudSpans)
	}

	// 3. Scoring mid-sentence "on" must NOT mutate lex.CMU["on"] for later sentence-final stress!
	_ = cadence.ScoreSentence("The horse stands on firm stone.", lex)
	if len(lex.CMU["on"]) != 1 || lex.CMU["on"][0] != "1" {
		t.Fatalf("lex.CMU['on'] was mutated in place: %v", lex.CMU["on"])
	}
	mEnd := cadence.ScoreSentence("The work goes on.", lex)
	if !mEnd.EndStress {
		t.Fatalf("expected 'The work goes on.' to preserve EndStress=true after earlier mid-sentence 'on'")
	}

	// 4. Grammar audit: multi-sentence quotes, period "an historical", conjunction "For he and I",
	// collective/irregular plural nouns ("People are"), and "more then than now" must NOT false-positive.
	for _, sent := range []string{
		`“The first sentence begins a longer quote.`,
		`Second sentence closes the quote.”`,
		`It was an historical turning point.`,
		`For he and I kept the watch.`,
		`People are steady when customs hold.`,
		`He worked more then than now.`,
		`The better the mason, the stronger the wall.`,
	} {
		rep := CheckGrammar(sent, nil, lex)
		if len(rep.Issues) != 0 {
			t.Fatalf("false positive grammar flag on %q: %+v", sent, rep.Issues)
		}
	}

	// 5. Spelling audit: curly apostrophe contractions & possessives ("it’s", "horses’") stay clean.
	sc := lexicon.NewSpellChecker(lex)
	sp := sc.CheckSentence("It’s clear that the horses’ steadier pace endures.")
	if len(sp.Issues) != 0 {
		t.Fatalf("false positive spelling flag on curly apostrophes/suffixes: %+v", sp.Issues)
	}
}
