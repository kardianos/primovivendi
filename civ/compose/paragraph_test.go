package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bankai-tensei/gowaku/gowakutest"
)

func TestParagraphModeP6EvaluationSuggestionsMergeUndoAndRebuild(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\n" +
		"How do we get from that infant to an airliner, a stocked grocery store, and a court of law, and build it anew in every age?\n\n" +
		"That question has a practical answer. The answer rests on reality, and reality answers both atheists and people of faith in the same way. A field left unplowed yields no grain, and a child left untaught never learns to build, whatever anyone believes.\n\n" +
		"That shared reality does not make all beliefs equal. It divides religious and secular beliefs alike into two groups.\n"
	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	stateDir := filepath.Join(root, "civ", "notes", "compose")
	eng, err := NewEngine(root, stateDir, false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	// Jump to P2 (the Ch1 P6 paragraph) and enter Paragraph Mode.
	sess.JumpParagraph(1)
	sess.EnterParagraphMode()

	if sess.ParaEval == nil {
		t.Fatal("expected ParaEval to be populated in Paragraph Mode")
	}
	if len(sess.ParaEval.Texts) != 3 {
		t.Fatalf("expected 3 sentences in P6, got %d", len(sess.ParaEval.Texts))
	}

	// 1. Cross-sentence echo detector catches both "answer" (x3) and "reality" (x2).
	hasAnswerEcho, hasRealityEcho := false, false
	for _, ec := range sess.ParaEval.Echoes {
		if ec.Lemma == "answer" && ec.Count >= 3 {
			hasAnswerEcho = true
		}
		if ec.Lemma == "reality" && ec.Count >= 2 {
			hasRealityEcho = true
		}
	}
	if !hasAnswerEcho || !hasRealityEcho {
		t.Fatalf("expected answer(x3) and reality(x2) echoes on P6, got %+v", sess.ParaEval.Echoes)
	}

	// 2. Deterministic structural options include anaphoric merge (S1+S2), split, reorder, and trim setup.
	var mergeOptID string
	kinds := map[string]bool{}
	for _, opt := range sess.ParaOptions {
		kinds[opt.Kind] = true
		if opt.Kind == "merge" && strings.Contains(strings.ToLower(opt.Label), "answer") && mergeOptID == "" {
			mergeOptID = opt.ID
		}
	}
	if mergeOptID == "" {
		t.Fatalf("expected anaphoric merge option collapsing 'answer' on S1+S2, got options: %+v", sess.ParaOptions)
	}
	if !kinds["split"] || !kinds["reorder"] || !kinds["prune"] {
		t.Fatalf("expected split, reorder, and prune options in P6, got kinds=%v", kinds)
	}

	// 3. Hovering a structural option produces live preview feedback.
	sess.HoverParaOption(mergeOptID)
	prevFB, tag := sess.ActiveParaFeedback()
	if tag != "preview" || prevFB == nil || len(prevFB.Texts) != 2 {
		t.Fatalf("expected hover preview with 2 merged sentences, got tag=%q fb=%+v", tag, prevFB)
	}
	sess.ClearParaHover()

	// 4. Applying the merge shrinks P6 from 3 -> 2 sentences and persists across reload & RebuildChapter.
	sess.ApplyParaOption(mergeOptID)
	if got := len(sess.ActiveBlockSentences()); got != 2 {
		t.Fatalf("expected 2 sentences after merge, got %d", got)
	}

	reopened, err := OpenDecisionStore(stateDir, sess.Chapter, sess.Snapshot)
	if err != nil {
		t.Fatalf("OpenDecisionStore: %v", err)
	}
	blk := sess.Snapshot.Blocks[sess.ProseBlocks[1]]
	if got := len(reopened.BlockSentences(blk)); got != 2 {
		t.Fatalf("expected 2 sentences after reloading DecisionStore from JSONL, got %d", got)
	}

	outPath := filepath.Join(stateDir, "rebuilt", "01_ch01.md")
	res, err := RebuildChapter(sess.Snapshot, reopened, outPath)
	if err != nil {
		t.Fatalf("RebuildChapter: %v", err)
	}
	if !strings.Contains(res.Markdown, "practical answer that rests on reality") {
		t.Fatalf("rebuilt chapter missing merged P6 sentence:\n%s", res.Markdown)
	}
	diff := DiffSummary(sess.Snapshot, reopened)
	if !strings.Contains(diff, "paragraph edit: 3 -> 2 sentences") {
		t.Fatalf("expected paragraph edit summary in DiffSummary, got:\n%s", diff)
	}

	// 5. Undo reverts cleanly back to 3 sentences.
	sess.UndoParagraphEdit()
	if got := len(sess.ActiveBlockSentences()); got != 3 {
		t.Fatalf("expected 3 sentences after UndoParagraphEdit, got %d", got)
	}

	// 6. Direct multi-sentence editor live-scores draft and commits restructured sentences.
	sess.SelectParaSentence(0)
	sess.ToggleParaSentenceCheckbox(1) // select S1-S2
	if sess.ParaSelLo != 0 || sess.ParaSelHi != 1 {
		t.Fatalf("expected S1-S2 range selected, got %d..%d", sess.ParaSelLo, sess.ParaSelHi)
	}
	sess.UpdateParaDraft("That question has one practical answer rooted in reality, which meets atheist and believer alike.")
	if !sess.ParaDraftDirty || sess.ParaDraftEval == nil || len(sess.ParaDraftEval.Texts) != 2 {
		t.Fatalf("expected live draft eval with 2 total sentences, got dirty=%v eval=%+v", sess.ParaDraftDirty, sess.ParaDraftEval)
	}
	sess.ApplyParaDraft()
	if got := len(sess.ActiveBlockSentences()); got != 2 {
		t.Fatalf("expected 2 sentences after ApplyParaDraft, got %d", got)
	}
}

func TestParagraphModeGUILayoutAndDetailsDrawer(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\n" +
		"That question has a practical answer. The answer rests on reality, and reality answers both atheists and people of faith in the same way. A field left unplowed yields no grain, and a child left untaught never learns to build, whatever anyone believes.\n"
	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})

	// Switch to 4. Paragraph via top-bar button.
	tt.Tap("4. Paragraph")
	dump := tt.Dump()
	if !strings.Contains(dump, "Paragraph Sentences") || !strings.Contains(dump, "Direct Multi-Sentence Editor") {
		t.Fatalf("expected Paragraph Mode UI elements:\n%s", dump)
	}
	if !strings.Contains(dump, "Structural & Logical Alternatives") {
		t.Fatalf("expected Structural & Logical Alternatives section:\n%s", dump)
	}

	// Open multiple Paragraph detail tabs via live UI taps inside the unified right-pane Details drawer.
	tt.Tap("Flow")
	tt.Tap("Rhythm")
	d := tt.Dump()
	if !strings.Contains(d, "Close tab") || !strings.Contains(d, "Rhythm Arc") {
		t.Fatalf("expected switchable tab bar and Rhythm Arc details:\n%s", d)
	}
	tt.Tap("Grounding")
	if d = tt.Dump(); !strings.Contains(d, "Concrete / Abstract Arc") {
		t.Fatalf("expected Concrete / Abstract Arc details:\n%s", d)
	}
	tt.Tap("Mechanics")
	if d = tt.Dump(); !strings.Contains(d, "Mechanics Rollup") {
		t.Fatalf("expected Mechanics Rollup details:\n%s", d)
	}

	// Zoom back down to Sentence Lattice via the top-bar button.
	tt.Tap("1. Lattice")
	if sess.View != ViewLattice {
		t.Fatalf("expected 1. Lattice to return to ViewLattice, got view=%v", sess.View)
	}
}
