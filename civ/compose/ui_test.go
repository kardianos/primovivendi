package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bankai-tensei/gowaku/gowakutest"
	"github.com/bankai-tensei/gowaku/input"
	"po/civ/sys/lexicon"
)

func TestGUILayoutAcrossAllThreeViewsAndPasses(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\nWe come into this world naked. The bridge stands firm; the valley endures. Good builders keep clear order.\n"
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

	// 1. Default Lattice view renders without panic and shows paragraph + lattice header.
	if dump := tt.Dump(); !strings.Contains(dump, "Word Lattice") {
		t.Fatalf("expected Word Lattice in initial view:\n%s", dump)
	}

	// 2. Switch to View 2 (Dependency Syntax Diagram).
	tt.Tap("2. Diagram")
	if dump := tt.Dump(); !strings.Contains(dump, "Dependency Syntax Diagram") {
		t.Fatalf("expected Dependency Syntax Diagram after tapping 2. Diagram:\n%s", dump)
	}

	// 3. Switch to View 3 (Hybrid: Diagram + Lattice).
	tt.Tap("3. Hybrid")
	dump := tt.Dump()
	if !strings.Contains(dump, "Syntax Dependency Diagram") || !strings.Contains(dump, "Word Lattice") {
		t.Fatalf("expected both diagram and lattice in Hybrid view:\n%s", dump)
	}

	// 4. Switch passes (Forward, Loop) and back to Lattice.
	tt.Tap("Forward (F)")
	tt.Tap("1. Lattice")
	if dump := tt.Dump(); !strings.Contains(dump, "Goal (forward)") {
		t.Fatalf("expected Forward pass goal in dump:\n%s", dump)
	}

	// 5. Select a multi-word phrase, open the separate Boost / De-weight Chooser,
	// toggle Expand 2-Hop, scroll horizontally, then change sentences.
	sess.SelectSlotHeader(0)
	sess.SelectSlotHeader(2)
	tt.Tap("▶")
	dump = tt.Dump()
	if !strings.Contains(dump, "Phrase (3 words):") || !strings.Contains(dump, "Lattice horizontal scroll") || !strings.Contains(dump, "Expand 2-Hop") {
		t.Fatalf("expected Phrase Bar, Expand 2-Hop, and horizontal scroll bar in dump:\n%s", dump)
	}
	tt.Tap("Weights +/−")
	if dump := tt.Dump(); !strings.Contains(dump, "Boost / De-weight Chooser:") || !strings.Contains(dump, "OE+/Grk+/Lat−: ON") {
		t.Fatalf("expected Boost / De-weight Chooser with etymology toggle:\n%s", dump)
	}
	tt.Tap("Accept Paragraph & Next (Shift+A)")
	if dump := tt.Dump(); !strings.Contains(dump, "✓ P1") {
		t.Fatalf("expected completed paragraph badge '✓ P1' after Accept Paragraph:\n%s", dump)
	}
	tt.Tap("Next Sent (J)")
	tt.Tap("Prev Sent (K)")
}

func TestPhraseSearchEnterAndInlineDefinitions(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\nFamilies build a stable living across hard seasons.\n"
	if err := os.WriteFile(filepath.Join(chapDir, "01_ch01.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create a deterministic synthetic local OED dictionary for this test.
	oedDir := filepath.Join(root, "oed")
	if err := os.MkdirAll(oedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	entry1 := "living, vbl. n.\n (ˈlɪvɪɳ)[f. live v. + -ing.]\n"
	entry2 := "living, vbl. n.\n 1. Means of subsistence; livelihood.\n\na1325: Prose Psalter “his lyuyng.”\n"
	dictBytes := entry1 + entry2
	// DICT base64 encoding for offset 0, len(entry1), offset len(entry1), len(entry2).
	b64 := func(v int) string {
		const alph = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
		if v == 0 {
			return "A"
		}
		var buf [16]byte
		i := len(buf)
		for v > 0 {
			i--
			buf[i] = alph[v%64]
			v /= 64
		}
		return string(buf[i:])
	}
	idxData := "living\t" + b64(0) + "\t" + b64(len(entry1)) + "\n" +
		"living\t" + b64(len(entry1)) + "\t" + b64(len(entry2)) + "\n"
	if err := os.WriteFile(filepath.Join(oedDir, "oed.dict"), []byte(dictBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oedDir, "oed.index"), []byte(idxData), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	oed, err := lexicon.OpenOED(oedDir)
	if err != nil {
		t.Fatalf("OpenOED: %v", err)
	}
	if eng.OED != nil {
		_ = eng.OED.Close()
	}
	eng.OED = oed

	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	// Select "stable living".
	lo, hi := -1, -1
	for i, sl := range sess.Plan.Slots {
		if strings.EqualFold(sl.Text, "stable") {
			lo = i
		}
		if strings.EqualFold(sl.Text, "living") {
			hi = i
		}
	}
	if lo < 0 || hi < 0 {
		t.Fatalf("could not find 'stable living' slots in %+v", sess.Plan.Slots)
	}
	sess.SelectSlotHeader(lo)
	sess.SelectSlotHeader(hi)

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})

	// 1. Pressing Enter inside the Phrase Search box executes the search.
	searchLabel := "Search phrases (steady *, * living, concept, +boost -avoid)"
	tt.Tap(searchLabel)
	tt.Type("steady -firm")
	tt.Key(input.KeyEnter, 0)
	if sess.PhraseSearchDraft != "steady -firm" {
		t.Fatalf("expected PhraseSearchDraft %q after Enter, got %q", "steady -firm", sess.PhraseSearchDraft)
	}
	if len(sess.PhraseOptions) == 0 {
		t.Fatal("expected phrase options after pressing Enter in phrase search")
	}
	for _, opt := range sess.PhraseOptions {
		if strings.Contains(strings.ToLower(opt.Phrase), "firm") {
			t.Fatalf("expected Enter-submitted '-firm' search to exclude 'firm', got %+v", opt)
		}
	}

	// 2. Click Define in Phrase Bar -> opens inline Definitions panel with WordNet + OED + phrase word chips.
	tt.Tap("Define")
	dump := tt.Dump()
	if !sess.DefOpen || !strings.Contains(dump, "Definitions") || !strings.Contains(dump, "WordNet 3.1") || !strings.Contains(dump, "OED 2nd Ed.") {
		t.Fatalf("expected inline Definitions panel with WordNet and OED:\n%s", dump)
	}

	// 3. Click the "living" chip -> shows both WordNet and OED definitions for "living".
	tt.Tap("living")
	dump = tt.Dump()
	if sess.DefQuery != "living" {
		t.Fatalf("expected DefQuery 'living', got %q", sess.DefQuery)
	}
	if !strings.Contains(dump, "financial means whereby one lives") {
		t.Fatalf("expected WordNet gloss for 'living' in inline panel:\n%s", dump)
	}
	if !strings.Contains(dump, "Means of subsistence; livelihood.") {
		t.Fatalf("expected OED definition for 'living' in inline panel:\n%s", dump)
	}
	if strings.Contains(dump, "a1325: Prose Psalter") {
		t.Fatalf("expected OED quotes hidden by default")
	}

	// 4. Toggle Quotes ON -> OED dated quotation appears inline.
	tt.Tap("Quotes: OFF")
	dump = tt.Dump()
	if !strings.Contains(dump, "a1325: Prose Psalter") {
		t.Fatalf("expected OED quote to appear after toggling Quotes ON:\n%s", dump)
	}

	// 5. Type a word in inline Define input and press Enter.
	tt.Tap("Define word")
	tt.Key(input.KeyA, input.ModControl)
	tt.Type("stable")
	tt.Key(input.KeyEnter, 0)
	if sess.DefQuery != "stable" {
		t.Fatalf("expected DefQuery 'stable' after Enter in Define word input, got %q", sess.DefQuery)
	}

	// 6. Close panel via × button.
	tt.Tap("×")
	if sess.DefOpen {
		t.Fatal("expected inline Definitions panel to close on ×")
	}
}

func TestBandedScoreboardSpellingAndStructureFeedback(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\nHonour keeps the brdge stedy in hard times.\n"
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

	// Verify all four banded feedback scores are computed on the plan.
	fb := sess.Plan.Feedback
	if fb.Spelling.Name != "Spelling" || fb.Linear.Name != "Linear" || fb.Ngram.Name != "N-gram" || fb.Structure.Name != "Structure" {
		t.Fatalf("expected all 4 banded feedback meters, got %+v", fb)
	}
	if fb.SpellRep.BritishCount != 1 || fb.SpellRep.TypoCount < 2 {
		t.Fatalf("expected 1 British ('Honour') + >=2 typos ('brdge', 'stedy'), got %+v", fb.SpellRep)
	}
	if fb.Spelling.Tier != BandLow {
		t.Fatalf("expected BandLow for 3 spelling issues, got tier=%v score=%.1f", fb.Spelling.Tier, fb.Spelling.Value)
	}
	if len(sess.Plan.Structures) == 0 || sess.Plan.Structures[0].StructScore.Score <= 0 {
		t.Fatalf("expected structural options to include StructScore, got %+v", sess.Plan.Structures)
	}

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})
	dump := tt.Dump()
	for _, want := range []string{"Spelling", "Grammar", "Linear", "N-gram", "Structure", "Fix Honour → Honor (UK→US)", "Diagnostics ("} {
		if !strings.Contains(dump, want) {
			t.Fatalf("expected %q in banded scoreboard UI dump:\n%s", want, dump)
		}
	}

	// Click 1-click British spelling fix -> "Honour" becomes "Honor" in active sentence!
	tt.Tap("Fix Honour → Honor (UK→US)")
	if !strings.HasPrefix(sess.Plan.ActiveText, "Honor ") {
		t.Fatalf("expected active sentence to fix 'Honour' -> 'Honor', got %q", sess.Plan.ActiveText)
	}
	if sess.Plan.Feedback.SpellRep.BritishCount != 0 {
		t.Fatalf("expected 0 British issues after fix, got %+v", sess.Plan.Feedback.SpellRep)
	}

	// Live Manual Rewrite draft feedback updates DraftFeedback before Ctrl+Enter.
	sess.UpdateRewriteDraft("Honor keeps the bridge steady in hard times.")
	if sess.DraftFeedback == nil {
		t.Fatal("expected live DraftFeedback for edited rewrite draft")
	}
	if sess.DraftFeedback.Spelling.Tier != BandTarget || sess.DraftFeedback.Spelling.Value != 100 {
		t.Fatalf("expected clean draft spelling score=100 (BandTarget), got %+v", sess.DraftFeedback.Spelling)
	}
}

func TestUnifiedRightPaneDetailsNestingAndGrammarFix(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\nShe has went to build a apple bridge.\n"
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

	// 1. Click Grammar score card -> opens Grammar tab in right-pane Unified Details.
	tt.Tap("Grammar score card")
	if sess.DetailActive != "grammar" {
		t.Fatalf("expected DetailActive='grammar', got %q", sess.DetailActive)
	}
	dump := tt.Dump()
	if !strings.Contains(dump, "Fix has went → has gone") || !strings.Contains(dump, "Fix a apple → an apple") {
		t.Fatalf("expected 1-click grammar fixes in Grammar detail view:\n%s", dump)
	}

	// 2. Click N-gram score card -> nests N-gram tab alongside Grammar tab.
	tt.Tap("N-gram score card")
	if sess.DetailActive != "ngram" || len(sess.DetailTabs) != 2 {
		t.Fatalf("expected nested tabs [grammar, ngram], got active=%q tabs=%v", sess.DetailActive, sess.DetailTabs)
	}
	dump = tt.Dump()
	if !strings.Contains(dump, "Rare 1850–1950 Words") || !strings.Contains(dump, "Weakest Reference-Corpus Bigrams") {
		t.Fatalf("expected N-gram detail sections:\n%s", dump)
	}

	// 3. Open Definitions while N-gram & Grammar are open -> nests Definitions in the same right pane!
	sess.DefineWord("bridge", "bridge", "NN")
	tt.Pump()
	if sess.DetailActive != "definitions" || len(sess.DetailTabs) != 3 {
		t.Fatalf("expected 3 nested tabs including definitions, got active=%q tabs=%v", sess.DetailActive, sess.DetailTabs)
	}

	// 4. Switch back to Grammar tab and apply a 1-click grammar fix!
	tt.Tap("Grammar")
	if sess.DetailActive != "grammar" {
		t.Fatalf("expected switching back to Grammar tab, got %q", sess.DetailActive)
	}
	tt.Tap("Fix a apple → an apple")
	if !strings.Contains(sess.Plan.ActiveText, "an apple") {
		t.Fatalf("expected active sentence to fix 'a apple' -> 'an apple', got %q", sess.Plan.ActiveText)
	}

	// 5. Expand full right pane (⤢), collapse (⤡), and uniformly close all via ×.
	tt.Tap("⤢")
	if !sess.DetailExpanded {
		t.Fatal("expected DetailExpanded=true after tapping ⤢")
	}
	tt.Tap("⤡")
	if sess.DetailExpanded {
		t.Fatal("expected DetailExpanded=false after tapping ⤡")
	}
	tt.Tap("×")
	if sess.DetailActive != "" || len(sess.DetailTabs) != 0 {
		t.Fatalf("expected uniform close via ×, got active=%q tabs=%v", sess.DetailActive, sess.DetailTabs)
	}
}

func TestLatticePhraseCheckboxHalfGrayRangeAndRightClickUnselect(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\nFamilies build a stable living across hard seasons.\n"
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

	// 1. Click checkbox on "build" (slot 1) -> half-gray anchor state (1).
	tt.Tap("Phrase check 1 build")
	if sess.SlotCheckState(1) != 1 || sess.SelLo != 1 || sess.SelHi != 1 {
		t.Fatalf("expected half-gray check (state=1) on slot 1, got state=%d sel=[%d..%d]", sess.SlotCheckState(1), sess.SelLo, sess.SelHi)
	}

	// 2. Right-click "build" to open inline definition, then click its checkbox again -> MUST unselect cleanly!
	tt.SecondaryTap("build")
	if !sess.DefOpen || sess.DefQuery != "build" {
		t.Fatalf("expected right-click to open definition for 'build', got open=%v q=%q", sess.DefOpen, sess.DefQuery)
	}
	tt.Tap("Phrase check 1 build")
	if sess.HasSelection() || sess.SlotCheckState(1) != 0 {
		t.Fatalf("expected slot 1 to unselect cleanly after right-click, got hasSel=%v sel=[%d..%d]", sess.HasSelection(), sess.SelLo, sess.SelHi)
	}

	// 3. Click word body of "build" (slot 1) -> half-gray anchor on slot 1;
	// then click word body of "living" (slot 4, NOT its checkbox) -> switches single-word selection to slot 4 (no range)!
	tt.Tap("build")
	if sess.SelLo != 1 || sess.SelHi != 1 || sess.SlotCheckState(1) != 1 {
		t.Fatalf("expected single-word half-gray anchor on slot 1, got [%d..%d] state=%d", sess.SelLo, sess.SelHi, sess.SlotCheckState(1))
	}
	tt.Tap("living")
	if sess.SelLo != 4 || sess.SelHi != 4 || sess.SlotCheckState(4) != 1 || sess.SlotCheckState(1) != 0 {
		t.Fatalf("expected clicking another word body to switch single selection to slot 4 (no range), got [%d..%d]", sess.SelLo, sess.SelHi)
	}

	// 4. Now check checkbox on slot 1 ("build") -> selects full range [1..4] with full checks (state=2)!
	tt.Tap("Phrase check 1 build")
	if sess.SelLo != 1 || sess.SelHi != 4 {
		t.Fatalf("expected checkbox click to select full range [1..4], got [%d..%d]", sess.SelLo, sess.SelHi)
	}
	for idx := 1; idx <= 4; idx++ {
		if sess.SlotCheckState(idx) != 2 {
			t.Fatalf("expected full check state=2 on slot %d, got %d", idx, sess.SlotCheckState(idx))
		}
	}

	// 5. Click interior checkbox (slot 2) -> clears selection cleanly!
	tt.Tap("Phrase check 2 a")
	if sess.HasSelection() {
		t.Fatalf("expected clicking interior checkbox to clear selection, got [%d..%d]", sess.SelLo, sess.SelHi)
	}
}

func TestParagraphHeightStableOnHover(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Craft a sentence right near a line-wrap boundary so hovering a longer word option would
	// otherwise wrap onto an extra line and shift the Word Lattice downward.
	md := "# Chapter One\n\nGood builders keep clear order across every stone bridge and valley road in the quiet hills while families build a stable living.\n"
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

	findLatticeY := func() float32 {
		n, ok := tt.FindFunc(func(n *gowakutest.Node) bool {
			return strings.HasPrefix(n.Label, "Word Lattice")
		})
		if !ok {
			t.Fatalf("could not find Word Lattice header in dump:\n%s", tt.Dump())
		}
		return n.Rect.Y
	}

	baseY := findLatticeY()

	// Simulate hovering a word option with a much longer replacement text and long gloss summary.
	hoveredAny := false
	for si, sl := range sess.Plan.Slots {
		if len(sl.Options) > 0 {
			// Inject an artificially long preview to force extra wrapping inside RichText and goalLine.
			sess.Plan.Slots[si].Options[0].CompletedText = sess.Plan.ActiveText + " " + strings.Repeat("extraordinary ", 12)
			sess.Plan.Slots[si].Options[0].Gloss = strings.Repeat("detailed lexical gloss explanation ", 6)
			tt.Hover(sl.Options[0].Surface)
			hoveredAny = true
			break
		}
	}
	if !hoveredAny {
		t.Fatal("expected at least one word option to hover")
	}

	hoverY := findLatticeY()
	if hoverY != baseY {
		t.Fatalf("Word Lattice Y jumped during hover: before=%.2f after=%.2f", baseY, hoverY)
	}

	tt.Unhover()
	afterY := findLatticeY()
	if afterY != baseY {
		t.Fatalf("Word Lattice Y shifted after unhover: before=%.2f after=%.2f", baseY, afterY)
	}
}
