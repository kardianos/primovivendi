package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bankai-tensei/gowaku/gowakutest"
)

func TestParagraphModeHeightStableOnHover(t *testing.T) {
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
	defer eng.Close()
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})
	tt.Tap("4. Paragraph")

	findContentY := func() float32 {
		n, ok := tt.FindFunc(func(n *gowakutest.Node) bool {
			return strings.HasPrefix(n.Label, "Paragraph Sentences")
		})
		if !ok {
			t.Fatalf("could not find Paragraph Sentences header in dump:\n%s", tt.Dump())
		}
		return n.Rect.Y
	}

	baseY := findContentY()
	if len(sess.ParaOptions) == 0 {
		t.Fatal("expected at least one structural suggestion in Paragraph Mode")
	}

	// Inject an extra-long hover preview to verify StableHeightBox + constant subtitle never bump Y.
	opt := &sess.ParaOptions[0]
	opt.Eval.Texts = append(append([]string(nil), opt.Eval.Texts...), strings.Repeat("extraordinary structural clause ", 8))
	tt.Hover(opt.Label)

	hoverY := findContentY()
	if hoverY != baseY {
		t.Fatalf("Paragraph Mode content Y jumped on suggestion hover: before=%.2f after=%.2f", baseY, hoverY)
	}

	tt.Unhover()
	afterY := findContentY()
	if afterY != baseY {
		t.Fatalf("Paragraph Mode content Y shifted after unhover: before=%.2f after=%.2f", baseY, afterY)
	}
}

func TestChapterModeEvalSplitMergeReorderUndoAndRebuild(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "## Chapter 1: Builders\n\n" +
		"### Section One\n\n" +
		"Nothing we build keeps itself alive, and every tool decays unless living hands repair and maintain the structure.\n\n" +
		"A young horse stands within an hour.\n\n" +
		"A human infant cannot lift his head.\n\n" +
		"That question has a practical answer. The answer rests on reality, and reality answers everyone alike. A field left unplowed yields no grain.\n\n" +
		"### Section Two\n\n" +
		"Nothing we build keeps itself alive, because every tool and structure decays without living hands to repair and maintain it.\n"

	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "civ", "notes", "compose")
	eng, err := NewEngine(root, stateDir, false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	sess.EnterChapterMode()
	if sess.ChapEval == nil || sess.ChapEval.TotalParas != 5 {
		t.Fatalf("expected 5 prose paragraphs in chapter eval, got %+v", sess.ChapEval)
	}

	// 1. Detects stub merge suggestion (P2 + P3) and reprise redundancy (P1 <-> P5).
	hasMergeSug := false
	for _, sg := range sess.ChapEval.Suggestions {
		if sg.Kind == "merge_para" && sg.ParaPos == 1 {
			hasMergeSug = true
		}
	}
	if !hasMergeSug {
		t.Fatalf("expected stub merge suggestion for P2+P3, got %+v", sess.ChapEval.Suggestions)
	}
	if len(sess.ChapEval.Redundancies) == 0 {
		t.Fatalf("expected redundancy reprise detection between P1 and P5")
	}

	// 2. Merge P2 + P3 -> 4 paragraphs total.
	sess.MergeParagraphWithNext(1)
	if len(sess.ProseBlocks) != 4 {
		t.Fatalf("expected 4 prose paragraphs after merge, got %d", len(sess.ProseBlocks))
	}

	// 3. Split P3 (now the 3-sentence paragraph) after S1 -> 5 paragraphs total.
	sess.SplitParagraphAfter(2, 0)
	if len(sess.ProseBlocks) != 5 {
		t.Fatalf("expected 5 prose paragraphs after split, got %d", len(sess.ProseBlocks))
	}

	// 4. Reorder P2 up to P1.
	firstBefore := sess.ChapEval.Rows[0].FullText
	secondBefore := sess.ChapEval.Rows[1].FullText
	sess.MoveParagraph(1, -1)
	if sess.ChapEval.Rows[0].FullText != secondBefore || sess.ChapEval.Rows[1].FullText != firstBefore {
		t.Fatalf("expected P1 and P2 to swap cleanly:\ngot P1=%q\ngot P2=%q", sess.ChapEval.Rows[0].FullText, sess.ChapEval.Rows[1].FullText)
	}

	// 5. Persistence across DecisionStore reload + deterministic RebuildChapter & DiffSummary.
	reopened, err := OpenDecisionStore(stateDir, sess.Chapter, sess.Snapshot)
	if err != nil {
		t.Fatalf("OpenDecisionStore: %v", err)
	}
	res, err := RebuildChapter(sess.Snapshot, reopened, filepath.Join(stateDir, "rebuilt", "01_ch01.md"))
	if err != nil {
		t.Fatalf("RebuildChapter: %v", err)
	}
	if !strings.Contains(res.Markdown, "A young horse stands within an hour. A human infant cannot lift his head.") {
		t.Fatalf("rebuilt chapter missing merged P2+P3 paragraph:\n%s", res.Markdown)
	}
	diff := DiffSummary(sess.Snapshot, reopened)
	if !strings.Contains(diff, "[chapter] restructured paragraphs") {
		t.Fatalf("expected chapter restructure header in DiffSummary, got:\n%s", diff)
	}

	// 6. Undo reverts reorder cleanly.
	sess.UndoChapterEdit()
	if sess.ChapEval.Rows[0].FullText != firstBefore {
		t.Fatalf("expected UndoChapterEdit to restore original P1, got %q", sess.ChapEval.Rows[0].FullText)
	}
}

func TestChapterModeGUILayoutAndDetailsDrawer(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "## Chapter 1\n\n" +
		"Builders keep clear order. A stable house resists winter frost.\n\n" +
		"A young horse stands within an hour.\n\n" +
		"A human infant needs steady care.\n"
	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})

	// Switch to 5. Chapter via top bar.
	tt.Tap("5. Chapter")
	dump := tt.Dump()
	if !strings.Contains(dump, "Paragraph Architecture Map") {
		t.Fatalf("expected Chapter Mode Paragraph Architecture Map:\n%s", dump)
	}

	// Open multiple Chapter detail tabs inside the unified right-pane Details drawer.
	tt.Tap("Flow")
	tt.Tap("Pacing")
	d := tt.Dump()
	if !strings.Contains(d, "Close tab") || !strings.Contains(d, "Chapter Pacing") {
		t.Fatalf("expected switchable tab bar and Chapter Pacing details:\n%s", d)
	}
	tt.Tap("Grounding")
	if d = tt.Dump(); !strings.Contains(d, "Chapter Grounding") {
		t.Fatalf("expected Chapter Grounding details:\n%s", d)
	}
	tt.Tap("Mechanics")
	if d = tt.Dump(); !strings.Contains(d, "Chapter Mechanics") {
		t.Fatalf("expected Chapter Mechanics details:\n%s", d)
	}

	// Open inline Split… UI on P1 and split after S1 via button tap.
	tt.Tap("Split…")
	if d = tt.Dump(); !strings.Contains(d, "Split after:") {
		t.Fatalf("expected inline Split after buttons:\n%s", d)
	}

	// Zoom back down to Paragraph Mode and Sentence Lattice cleanly.
	tt.Tap("4. Paragraph")
	if sess.View != ViewParagraph {
		t.Fatalf("expected ViewParagraph, got %v", sess.View)
	}
	tt.Tap("1. Lattice")
	if sess.View != ViewLattice {
		t.Fatalf("expected ViewLattice, got %v", sess.View)
	}
}

func TestChapterModeFullChapterCheckboxPreviewAndBatchApply(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Craft a chapter that triggers MERGE (P2+P3 stubs), SPLIT (P4 dense 4-sentence block >=105w),
	// and REPRISE (P1 <-> P5 overlap).
	longPara := "Builders construct durable stone foundations deep below the frost line so winter ice cannot crack the walls or shift the timber beams above the doorway. " +
		"Craftsmen frame every roof rafter plumb and square, overlapping heavy cedar shingles so autumn storms drain cleanly down the eaves without rotting the interior ceiling. " +
		"Farmers clear rocks from broad river valleys, forge iron plowshares, sow hardy winter wheat in crisp October soil, and store dry seed grain securely against vermin. " +
		"Teachers hand down reading, arithmetic, carpentry, and plain honesty so each rising generation can repair the roads, run the mills, and keep the common house standing. " +
		"Judges enforce plain contracts and known boundaries so neighbors settle disputes in open court rather than through private feuds."
	md := "## Chapter 1: Full Preview Test\n\n" +
		"### Part One\n\n" +
		"Nothing we build keeps itself alive, and every tool decays unless living hands repair and maintain the structure.\n\n" +
		"A young horse stands within an hour.\n\n" +
		"A human infant cannot lift his head.\n\n" +
		longPara + "\n\n" +
		"* Reality answers false claims with failure.\n" +
		"* Limited people cannot carry unlimited duties.\n\n" +
		"> Civilization is the technology that keeps every other technology working.\n\n" +
		"1. Align with truth\n" +
		"2. Take ownership\n\n" +
		"### Part Two\n\n" +
		"Nothing we build keeps itself alive, because every tool and structure decays without living hands to repair and maintain it.\n"

	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})
	tt.Tap("5. Chapter")

	// Find one MERGE, one SPLIT, and one REPRISE suggestion.
	var mergeSug, splitSug, repriseSug *ChapterSuggestion
	for i := range sess.ChapEval.Suggestions {
		sg := &sess.ChapEval.Suggestions[i]
		switch sg.Kind {
		case "merge_para":
			if sg.ParaPos == 1 {
				mergeSug = sg
			}
		case "split_para":
			if splitSug == nil {
				splitSug = sg
			}
		case "redundancy":
			if repriseSug == nil {
				repriseSug = sg
			}
		}
	}
	if mergeSug == nil || splitSug == nil || repriseSug == nil {
		t.Fatalf("expected merge, split, and reprise suggestions, got %+v", sess.ChapEval.Suggestions)
	}

	// 1. Check Preview checkboxes via real UI taps (NOT hover!) and verify Right-Pane Preview tab opens
	// while keeping the center Paragraph Architecture Map visible!
	tt.Tap("Preview " + repriseSug.Label)
	tt.Tap("Preview " + mergeSug.Label)
	tt.Tap("Preview " + splitSug.Label)

	if sess.DetailActive != "chap_preview" {
		t.Fatalf("expected chap_preview active in Right-Pane Details drawer, got %q", sess.DetailActive)
	}
	dump := tt.Dump()
	if !strings.Contains(dump, "Paragraph Architecture Map") {
		t.Fatalf("expected center Paragraph Architecture Map to stay visible while right-pane Preview is open:\n%s", dump)
	}
	if !strings.Contains(dump, "Full-Chapter Preview (3 checked") {
		t.Fatalf("expected Full-Chapter Preview with 3 checked suggestions in right pane:\n%s", dump)
	}
	// Verify headings, styled bullets, block quotes, numbered lists, and chip-consistent diff markers all render.
	for _, want := range []string{
		"## Chapter 1: Full Preview Test",
		"### Part Two",
		"• Reality answers false claims with failure.",
		"“ Civilization is the technology that keeps every other technology working.",
		"1. Align with truth",
		"−¶ break removed",
		"+¶ new paragraph break inserted",
		"+¶ split addition",
		"REPRISE ↔",
		"Apply Checked (2)",
	} {
		if !strings.Contains(dump, want) {
			t.Fatalf("Full-Chapter Preview missing %q:\n%s", want, dump)
		}
	}

	// 2. Apply Checked (2) commits both merge (-1 para) and split (+1 para) cleanly and closes preview.
	tt.Tap("Apply Checked (2)")
	if sess.HasChapterPreviews() {
		t.Fatal("expected previews to clear after Apply Checked")
	}
	// Verify merged P2+P3 text now exists as one paragraph and split P4 is two paragraphs.
	foundMerged := false
	for _, row := range sess.ChapEval.Rows {
		if strings.Contains(row.FullText, "A young horse stands within an hour. A human infant cannot lift his head.") {
			foundMerged = true
		}
	}
	if !foundMerged {
		t.Fatalf("expected batch-applied merge in chapter rows: %+v", sess.ChapEval.Rows)
	}

	// 3. Single Undo Chapter Edit reverts the entire batch atomically.
	sess.UndoChapterEdit()
	for _, row := range sess.ChapEval.Rows {
		if strings.Contains(row.FullText, "A young horse stands within an hour. A human infant cannot lift his head.") {
			t.Fatalf("expected UndoChapterEdit to revert batch merge cleanly")
		}
	}
}
