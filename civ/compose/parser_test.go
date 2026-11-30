package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"po/civ/sys/parser"
)

// TestParserBackendPriority checks the status badge and the parse order of
// Engine.ParseSentence: cache, then the Go parser, then the CoreNLP server
// (only when opted in), then the fallback.
func TestParserBackendPriority(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "civ", "chapters"), 0o755); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatal(err)
	}
	if eng.Parser != nil {
		t.Fatal("an untrained root must not load the Go parser")
	}
	if got := eng.ParserStatus(); got != "Parser: fallback" {
		t.Fatalf("badge = %q, want %q", got, "Parser: fallback")
	}
	// The Go pipeline is absent here, so this exercises the fallback (or, if a
	// model appears, the Go parser): either way the tree is a valid tree.
	tr := eng.ParseSentence("We come into this world naked.")
	if tr == nil || tr.N() != 7 || tr.Root == 0 {
		t.Fatalf("unexpected tree: %+v", tr)
	}
	if tr.Surface(1, tr.N()) != "We come into this world naked." {
		t.Fatalf("surface = %q", tr.Surface(1, tr.N()))
	}
	// A second call is served from the in-memory cache.
	tr2 := eng.ParseSentence("  We   come into this world naked. ")
	if tr2 != tr {
		t.Fatal("whitespace-normalized repeats should hit the tree cache")
	}
	// A trained pipeline takes over: drop a stub under ext-ref/parser? Not
	// possible without weights, so only verify the server flag's badge.
	eng.UseCoreNLPServer = true
	if got := eng.ParserStatus(); got != "Parser: CoreNLP server" {
		t.Fatalf("badge = %q, want %q", got, "Parser: CoreNLP server")
	}
	eng.UseCoreNLPServer = false
	for _, empty := range []string{"", "   ", "\n\n"} {
		if got := eng.ParseSentence(empty); got == nil || got.N() != 0 {
			t.Fatalf("empty input %q should give an empty tree", empty)
		}
	}
	// Brackets get the Penn Treebank bracket tags whichever backend answered.
	tr = eng.ParseSentence("A (short) note.")
	if !strings.Contains(tr.Toks[2].POS, "LRB") || !strings.Contains(tr.Toks[4].POS, "RRB") {
		t.Fatalf("PTB bracket tags missing: %+v", tr.Toks)
	}
}

// TestHoverAndDraftFeedbackMatchCommittedRatings ensures hovering a word option,
// hovering a phrase option, or typing a manual rewrite uses the same fast Go
// parser as committing the change so ratings do not jump on click.
func TestHoverAndDraftFeedbackMatchCommittedRatings(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	goParser, err := parser.LoadBundled(repoRoot)
	if err != nil {
		t.Skipf("bundled Go parser not available: %v", err)
	}

	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\n" +
		"When a stable household passes clear habits from generation to generation, ordinary lives endure. " +
		"The bridge holds firm against the winter flood.\n"
	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	eng.Parser = goParser

	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	// Jump to S1 (multi-clause sentence where ParseFallback and the Go parser diverge).
	sess.JumpSentence(0)

	assertSameFeedback := func(label string, hover, committed SentenceFeedback) {
		t.Helper()
		checks := []struct {
			name string
			got  BandedScore
			want BandedScore
		}{
			{"Spelling", hover.Spelling, committed.Spelling},
			{"Linear", hover.Linear, committed.Linear},
			{"N-gram", hover.Ngram, committed.Ngram},
			{"Structure", hover.Structure, committed.Structure},
		}
		for _, ck := range checks {
			if math.Abs(ck.got.Value-ck.want.Value) > 1e-6 || ck.got.BandLabel != ck.want.BandLabel {
				t.Fatalf("%s %s mismatch: hover=%.2f (%s), click=%.2f (%s)",
					label, ck.name, ck.got.Value, ck.got.BandLabel, ck.want.Value, ck.want.BandLabel)
			}
		}
	}

	// 1. Word hover vs click.
	slotIdx, optID := -1, ""
	for i, sl := range sess.Plan.Slots {
		if !sl.Locked && len(sl.Options) > 0 {
			slotIdx = i
			optID = sl.Options[0].ID
			break
		}
	}
	if slotIdx < 0 {
		t.Fatalf("expected at least one editable word slot with options")
	}
	sess.HoverWord(slotIdx, optID)
	if sess.HoverFeedback == nil {
		t.Fatalf("expected HoverFeedback after HoverWord")
	}
	wordHover := *sess.HoverFeedback
	sess.ToggleWord(slotIdx, optID)
	assertSameFeedback("HoverWord->ToggleWord", wordHover, sess.Plan.Feedback)

	// 2. Phrase hover vs click (and DeltaLinear parity).
	genSlots := []int{}
	for i, sl := range sess.Plan.Slots {
		if strings.EqualFold(sl.Text, "generation") {
			genSlots = append(genSlots, i)
		}
	}
	if len(genSlots) != 2 {
		t.Fatalf("expected two 'generation' slots, got %v", genSlots)
	}
	sess.SelectSlotHeader(genSlots[0])
	sess.SelectSlotHeader(genSlots[1])
	if len(sess.PhraseOptions) == 0 {
		t.Fatalf("expected phrase options for 'generation to generation'")
	}
	beforeLin := sess.Plan.Feedback.Linear.Value
	chosenPhrase := sess.PhraseOptions[0]
	sess.HoverPhrase(chosenPhrase.ID)
	if sess.HoverFeedback == nil {
		t.Fatalf("expected HoverFeedback after HoverPhrase")
	}
	phraseHover := *sess.HoverFeedback
	sess.ApplyPhraseOption(chosenPhrase.ID)
	assertSameFeedback("HoverPhrase->ApplyPhraseOption", phraseHover, sess.Plan.Feedback)
	gotDeltaLin := sess.Plan.Feedback.Linear.Value - beforeLin
	if math.Abs(chosenPhrase.DeltaLinear-gotDeltaLin) > 1e-6 {
		t.Fatalf("PhraseOption.DeltaLinear = %.2f, want real Linear delta %.2f", chosenPhrase.DeltaLinear, gotDeltaLin)
	}

	// 3. Manual rewrite draft vs commit.
	rewrite := "Although winter tests every beam, a plain bridge built on stone endures."
	sess.UpdateRewriteDraft(rewrite)
	if sess.DraftFeedback == nil {
		t.Fatalf("expected DraftFeedback after UpdateRewriteDraft")
	}
	draftFB := *sess.DraftFeedback
	sess.ApplyManualRewrite(rewrite)
	assertSameFeedback("UpdateRewriteDraft->ApplyManualRewrite", draftFB, sess.Plan.Feedback)
}
