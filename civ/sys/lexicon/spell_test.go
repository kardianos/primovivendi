package lexicon

import (
	"strings"
	"testing"
)

func TestSpellCheckerBritishAndTypos(t *testing.T) {
	sc := NewSpellChecker(nil)

	// 1. Clean American prose scores 100.
	clean := sc.CheckSentence("Families build a steady livelihood across hard seasons.")
	if clean.Score != 100 || len(clean.Issues) != 0 {
		t.Fatalf("expected clean sentence score=100, got score=%.1f issues=%+v", clean.Score, clean.Issues)
	}

	// 2. British variants are caught with exact American replacements (case-preserved).
	brit := sc.CheckSentence("Honour and civilisation demand clear judgement.")
	if brit.BritishCount != 3 || len(brit.Issues) != 3 {
		t.Fatalf("expected 3 British spelling issues, got %+v", brit)
	}
	if brit.Issues[0].Suggestions[0] != "Honor" || brit.Issues[1].Suggestions[0] != "civilization" || brit.Issues[2].Suggestions[0] != "judgment" {
		t.Fatalf("unexpected US suggestions: %+v", brit.Issues)
	}

	// 3. Allowed -ise words (premise, exercise, otherwise) must NOT be flagged.
	okIse := sc.CheckSentence("The premise holds; otherwise exercise care.")
	if okIse.BritishCount != 0 {
		t.Fatalf("allowed -ise words should not be flagged: %+v", okIse.Issues)
	}

	// 4. Genuine typos are flagged with Damerau-Levenshtein suggestions.
	typo := sc.CheckSentence("The brdge stands stedy in teh valley.")
	if typo.TypoCount < 3 {
		t.Fatalf("expected >=3 typos, got %+v", typo)
	}
	foundSteady := false
	for _, iss := range typo.Issues {
		if iss.Word == "stedy" && len(iss.Suggestions) > 0 && strings.EqualFold(iss.Suggestions[0], "steady") {
			foundSteady = true
		}
	}
	if !foundSteady {
		t.Fatalf("expected 'steady' suggestion for 'stedy', got %+v", typo.Issues)
	}
	if typo.Score >= 60 {
		t.Fatalf("expected low score (<60) for 3 typos, got %.1f", typo.Score)
	}
}
