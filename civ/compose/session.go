package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"po/civ/sys/cadence"
	"po/civ/sys/corenlp"
	"po/civ/sys/lexicon"
	"po/civ/sys/linear"
	"po/civ/sys/nn"
	"po/civ/sys/prof"
)

// ViewMode selects which visual graph layout is shown in the GUI.
type ViewMode int

const (
	ViewLattice   ViewMode = iota // (1) Horizontal token/phrase lattice (default)
	ViewDiagram                   // (2) Dependency syntax diagram with drawn edges
	ViewHybrid                    // (3) Compact dependency diagram + horizontal word lattice
	ViewParagraph                 // (4) Paragraph / multi-sentence evaluation, structural suggestions & live editor
	ViewChapter                   // (5) Whole-chapter evaluation, heatmap, redundancy & paragraph split/merge/reorder
)

// Session is the headless UI controller for civ/compose, managing chapter
// snapshots, paragraph/sentence navigation, backward->forward->loop passes,
// hover preview + dwell logging, set-phrase locking, manual rewrites, local NN
// retraining, and deterministic chapter rebuilding.
type Session struct {
	Engine      *Engine
	Chapters    []string
	Chapter     string
	Snapshot    *ChapterSnapshot
	Store       *DecisionStore
	ProseBlocks []int // indices into Snapshot.Blocks where Kind == "prose"

	ParaPos int // index into ProseBlocks
	SentIdx int // index into active block's Sentences
	PassNum int
	Dir     PassDirection
	View    ViewMode

	Goals []BackwardGoal
	Seams []SeamIssue
	Plan  *SentencePlan

	// Hover preview state (updates live sentence + paragraph preview).
	HoverKind     string // "", "struct", "word", "phrase"
	HoverStructID string
	HoverSlotIdx  int
	HoverOptID    string
	HoverText     string
	HoverSummary  string
	HoverStarted  time.Time
	HoverFeedback *SentenceFeedback

	// Live feedback for in-progress Manual Rewrite edits before Ctrl+Enter.
	DraftFeedback *SentenceFeedback

	// Paragraph / Multi-Sentence Mode (ViewParagraph) state:
	// - ParaSelLo..ParaSelHi selects a contiguous sentence span (defaults to full paragraph)
	// - ParaEval holds the 5-dimension paragraph evaluation (Flow, Rhythm, Economy, Grounding, Mechanics)
	// - ParaOptions holds deterministic structural/logical rewrites scoped to ParaSelLo..ParaSelHi
	// - ParaDraft / ParaDraftEval power the live-scored multi-sentence direct text editor
	ParaSelLo         int
	ParaSelHi         int
	ParaEval          *ParagraphFeedback
	ParaOptions       []ParagraphOption
	ParaHoverOptID    string
	ParaHoverEval     *ParagraphFeedback
	ParaDraft         string
	ParaDraftFocus    bool
	ParaDraftEval     *ParagraphFeedback
	ParaDraftDirty    bool
	ParaDraftScopeLo  int
	ParaDraftScopeHi  int

	// Chapter Mode (ViewChapter) state:
	ChapEval        *ChapterFeedback
	ChapSplitParaID string          // block ID currently showing inline split-point buttons (or "")
	ChapHoverNote   string          // non-layout-shifting status note
	ChapPreviewIDs  map[string]bool // checked editorial suggestion IDs shown in Full-Chapter Preview

	// Multi-word phrase selection, sense toggles, search, and weight steering.
	SelLo             int // -1 when no phrase span is selected
	SelHi             int
	PhraseOptions     []PhraseOption
	ActiveSenses      []lexicon.SenseInfo
	DisabledSenses    map[int]bool
	LocalBoosts       []string
	LocalDeweights    []string
	Expand2Hop        bool
	ShowWeightChooser bool
	PhraseSearchDraft string
	PhraseSearchFocus bool
	WeightDraft       string
	WeightFocus       bool
	CustomPhraseDraft string
	CustomPhraseFocus bool

	// Diagram focused slot (for ViewDiagram clicking/inspecting word options).
	DiagramSlot int

	// Manual rewrite & global set-phrase editor buffers.
	RewriteDraft string
	RewriteFocus bool
	LockDraft    string
	LockFocus    bool

	// Unified Right-Pane Details state: hosts Spelling, Grammar, Linear, N-gram,
	// Structure, Definitions, Diagnostics, and Seams as nested, switchable tabs
	// that open uniformly in the right pane and close together or per-tab.
	DetailActive   string   // "", "spelling", "grammar", "linear", "ngram", "structure", "definitions", "diagnostics", "seams"
	DetailTabs     []string // open switchable detail tabs in order
	DetailExpanded bool     // true = expand Details panel over full right pane

	// Inline WordNet + OED dictionary lookup state (rendered in the "definitions" detail tab).
	DefOpen        bool
	DefQuery       string
	DefDraft       string
	DefFocus       bool
	DefTab         string // "both" (default), "wordnet", "oed"
	DefShowQuotes  bool
	DefShowAllOED  bool
	DefFollowHover bool
	DefChips       []string // quick-jump chips (e.g., words of a looked-up phrase)
	DefWN          lexicon.WordNetDefinition
	DefOED         lexicon.OEDDefinition

	// Guided AI Regeneration (Grok Responses API + local score_prose tool) state:
	RegenBgDraft    string
	RegenBgFocus    bool
	RegenModelDraft string
	RegenModelFocus bool
	RegenRunning    bool
	RegenSeq        int
	RegenCancel     context.CancelFunc
	RegenStatus     string
	RegenError      string
	RegenScopeMode  string // "sentence" or "paragraph"
	RegenScopeBlock string
	RegenScopeLo    int
	RegenScopeHi    int
	RegenCands      []RegenCandidate
	RegenMeta       string
	RegenHoverID    string

	StatusMsg     string
	LastTrainInfo string
}

// NewSession opens a compose session for the requested chapter (or first chapter).
func NewSession(eng *Engine, chapter string) (*Session, error) {
	chaps, err := ListChapters(eng.Root)
	if err != nil {
		return nil, err
	}
	if len(chaps) == 0 {
		return nil, fmt.Errorf("no chapters found under %s/civ/chapters", eng.Root)
	}
	if chapter == "" {
		chapter = chaps[0]
	}
	s := &Session{
		Engine:          eng,
		Chapters:        chaps,
		PassNum:         0,
		Dir:             PassBackward,
		View:            ViewLattice,
		SelLo:           -1,
		SelHi:           -1,
		DisabledSenses:  map[int]bool{},
		DefTab:          "both",
		RegenModelDraft: eng.GenCfg.Model,
	}
	if err := s.LoadChapter(chapter); err != nil {
		return nil, err
	}
	return s, nil
}

// LoadChapter snapshots (or reloads) a chapter locally and enters Pass 0 (Backward).
func (s *Session) LoadChapter(chapter string) error {
	defer prof.SpanDetail("session.load_chapter", chapter)()
	snap, snapPath, err := EnsureSnapshot(s.Engine.Root, s.Engine.StateDir, chapter, false)
	if err != nil {
		return err
	}
	ds, err := OpenDecisionStore(s.Engine.StateDir, snap.Chapter, snap)
	if err != nil {
		return err
	}
	nCached := s.Engine.PreloadChapterCoreNLP(snap.Chapter)

	s.Chapter = snap.Chapter
	s.Snapshot = snap
	s.Store = ds
	s.syncProseBlocks()
	s.ParaPos, s.SentIdx, s.Dir, s.PassNum = s.initialPosition()
	s.StatusMsg = fmt.Sprintf("Loaded %s · P%d S%d (%s) (snapshot %s · %d cached CoreNLP parses)",
		snap.Chapter, s.ParaPos+1, s.SentIdx+1, s.Dir, filepath.Base(snapPath), nCached)
	s.refreshParagraph()
	if s.View == ViewChapter {
		s.RefreshChapterEval()
	}
	return nil
}

// syncProseBlocks recomputes ProseBlocks indices against EffectiveBlocks(Snapshot).
func (s *Session) syncProseBlocks() {
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	var prose []int
	for i, blk := range blocks {
		if blk.Kind == "prose" && len(s.Store.BlockSentences(blk)) > 0 {
			prose = append(prose, i)
		}
	}
	s.ProseBlocks = prose
	if s.ParaPos >= len(prose) {
		s.ParaPos = max(0, len(prose)-1)
	}
}

// isSentenceAccepted reports whether a sentence has been committed/accepted
// (accepted, kept as is, pinned as landing anchor, or settled). Open and
// freshly rewritten-but-unaccepted sentences return false.
func isSentenceAccepted(st *SentenceState) bool {
	if st == nil {
		return false
	}
	switch st.Status {
	case "accepted", "kept", "anchored", "settled":
		return true
	default:
		return false
	}
}

// initialPosition selects the startup paragraph, sentence, and pass:
// the first non-accepted paragraph, and within it the first non-accepted
// sentence in the paragraph's active pass order (Backward Pass end->start by
// default, or Forward Pass start->end if the paragraph was already in a
// forward pass with its landing sentence anchored).
func (s *Session) initialPosition() (paraPos, sentIdx int, dir PassDirection, passNum int) {
	if len(s.ProseBlocks) == 0 {
		return 0, 0, PassBackward, 0
	}

	// 1. Prefer the first non-accepted paragraph that still has a non-accepted sentence.
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	chosen := -1
	for i, blkIdx := range s.ProseBlocks {
		blk := blocks[blkIdx]
		if s.IsParagraphDone(blk.ID) {
			continue
		}
		for _, ss := range s.Store.BlockSentences(blk) {
			if !isSentenceAccepted(s.Store.States[ss.ID]) {
				chosen = i
				break
			}
		}
		if chosen >= 0 {
			break
		}
	}
	// 2. Fallback: first paragraph not yet sealed with AcceptParagraph (even if all sentences are accepted).
	if chosen < 0 {
		for i, blkIdx := range s.ProseBlocks {
			blk := blocks[blkIdx]
			if !s.IsParagraphDone(blk.ID) {
				chosen = i
				break
			}
		}
	}
	// 3. Final fallback: all paragraphs are accepted; open on the first paragraph.
	if chosen < 0 {
		chosen = 0
	}

	blk := blocks[s.ProseBlocks[chosen]]
	blkSents := s.Store.BlockSentences(blk)
	n := len(blkSents)
	if n == 0 {
		return chosen, 0, PassBackward, 0
	}

	// Detect if the user was already working this paragraph in Forward Pass.
	dir = PassBackward
	passNum = 0
	lastDir := ""
	for i := len(s.Store.Nodes) - 1; i >= 0; i-- {
		nd := s.Store.Nodes[i]
		if nd.BlockID == blk.ID && nd.Action != "hover" && nd.Direction != "" {
			lastDir = nd.Direction
			break
		}
	}
	landingAccepted := isSentenceAccepted(s.Store.States[blkSents[n-1].ID])
	if lastDir == string(PassForward) && landingAccepted {
		dir = PassForward
		passNum = 1
	}

	if dir == PassForward {
		for i := 0; i < n; i++ {
			if !isSentenceAccepted(s.Store.States[blkSents[i].ID]) {
				return chosen, i, dir, passNum
			}
		}
		return chosen, 0, dir, passNum
	}

	// Backward pass (default): walk from landing sentence toward S1 and stop at
	// the first non-accepted sentence.
	for i := n - 1; i >= 0; i-- {
		if !isSentenceAccepted(s.Store.States[blkSents[i].ID]) {
			return chosen, i, PassBackward, 0
		}
	}
	// All sentences in this unsealed paragraph are accepted; land on S1 in Forward pass.
	return chosen, 0, PassForward, 1
}

// ActiveBlock returns the currently selected prose DocBlock.
func (s *Session) ActiveBlock() *DocBlock {
	if s.Snapshot == nil || s.ParaPos < 0 || s.ParaPos >= len(s.ProseBlocks) {
		return nil
	}
	blocks := s.Store.EffectiveBlocks(s.Snapshot)
	idx := s.ProseBlocks[s.ParaPos]
	if idx < 0 || idx >= len(blocks) {
		return nil
	}
	return &blocks[idx]
}

// ActiveBlockSentences returns the active sentence list for the current paragraph
// (honoring Paragraph Mode merge/split/reorder/direct edits when present).
func (s *Session) ActiveBlockSentences() []SnapSentence {
	blk := s.ActiveBlock()
	if blk == nil {
		return nil
	}
	return s.Store.BlockSentences(*blk)
}

// ActiveSentence returns the snapshot sentence and current materialized state.
func (s *Session) ActiveSentence() (*SnapSentence, *SentenceState) {
	sents := s.ActiveBlockSentences()
	if len(sents) == 0 || s.SentIdx < 0 || s.SentIdx >= len(sents) {
		return nil, nil
	}
	ss := sents[s.SentIdx]
	st := s.Store.States[ss.ID]
	return &ss, st
}

// ParagraphTexts returns the current working text of every sentence in the active paragraph.
func (s *Session) ParagraphTexts() ([]string, []string, []*corenlp.Tree) {
	sents := s.ActiveBlockSentences()
	if len(sents) == 0 {
		return nil, nil, nil
	}
	ids := make([]string, len(sents))
	texts := make([]string, len(sents))
	trees := make([]*corenlp.Tree, len(sents))
	for i, ss := range sents {
		ids[i] = ss.ID
		t := ss.Text
		if st, ok := s.Store.States[ss.ID]; ok && st.CurrentText != "" {
			t = st.CurrentText
		}
		texts[i] = t
		trees[i] = s.Engine.ParseSentence(t)
	}
	return ids, texts, trees
}

func (s *Session) refreshParagraph() {
	defer prof.Span("session.refresh_paragraph")()
	s.clearHoverNoLog()
	blk := s.ActiveBlock()
	blkSents := s.ActiveBlockSentences()
	if blk == nil || len(blkSents) == 0 {
		s.Plan = nil
		s.Goals = nil
		s.Seams = nil
		s.ParaEval = nil
		s.ParaOptions = nil
		return
	}
	if s.SentIdx < 0 {
		s.SentIdx = 0
	}
	if s.SentIdx >= len(blkSents) {
		s.SentIdx = len(blkSents) - 1
	}
	ids, texts, trees := s.ParagraphTexts()
	s.Goals = ComputeBackwardGoals(texts, trees, s.Engine.Embed)
	s.Seams = AnalyzeParagraphSeams(ids, texts, trees, s.Goals, s.Engine.Lex, s.Engine.Embed)

	ss, st := s.ActiveSentence()
	goal := BackwardGoal{SentIdx: s.SentIdx}
	if s.SentIdx < len(s.Goals) {
		goal = s.Goals[s.SentIdx]
	}
	s.Plan = s.Engine.BuildSentencePlan(
		blk.ID, ss.ID, s.SentIdx, st, texts, trees, goal, s.Store.Glossary, s.Store.Weights, s.Dir,
	)
	s.RewriteDraft = s.Plan.ActiveText
	s.DraftFeedback = nil
	s.DiagramSlot = firstEditableSlot(s.Plan)
	s.SelLo, s.SelHi = -1, -1
	s.PhraseOptions = nil
	s.ActiveSenses = nil
	s.LocalBoosts = nil
	s.LocalDeweights = nil
	s.Expand2Hop = false
	s.PhraseSearchDraft = ""
	s.CustomPhraseDraft = ""

	// Keep Paragraph Mode evaluation & options fresh when active (or clamp span cleanly).
	s.refreshParagraphMode(ids, texts, trees)
}

func firstEditableSlot(p *SentencePlan) int {
	if p == nil {
		return 0
	}
	for i, sl := range p.Slots {
		if !sl.Locked && len(sl.Options) > 0 {
			return i
		}
	}
	return 0
}

// SetPass switches between Backward Pass (end->start goals), Forward Pass
// (start->end solving toward goals), and Loop Pass (exception-driven seams).
func (s *Session) SetPass(dir PassDirection) {
	blk := s.ActiveBlock()
	blkSents := s.ActiveBlockSentences()
	s.Dir = dir
	switch dir {
	case PassBackward:
		s.PassNum = 0
		if blk != nil && len(blkSents) > 0 {
			s.SentIdx = len(blkSents) - 1
		}
		s.StatusMsg = "Backward Pass: anchor the landing sentence & lock set phrases, then solve forward."
	case PassForward:
		if s.PassNum == 0 {
			s.PassNum = 1
		}
		s.SentIdx = 0
		s.StatusMsg = fmt.Sprintf("Forward Pass (pass %d): solving start -> end toward backward goals.", s.PassNum)
	case PassLoop:
		if s.PassNum < 2 {
			s.PassNum = 2
		} else {
			s.PassNum++
		}
		s.refreshParagraph()
		// Settle clean accepted sentences and jump straight to the first flagged seam.
		flagged := map[int]bool{}
		for _, sm := range s.Seams {
			flagged[sm.SentIdx] = true
		}
		if blk != nil {
			settled := 0
			for i, ss := range s.ActiveBlockSentences() {
				st := s.Store.States[ss.ID]
				if !flagged[i] && st != nil && (st.Status == "accepted" || st.Status == "kept" || st.Status == "rewritten" || st.Status == "anchored") {
					_, _ = s.Store.Append(DecisionNode{
						BlockID:   blk.ID,
						SentID:    ss.ID,
						Pass:      s.PassNum,
						Direction: string(PassLoop),
						Action:    "settle",
						Text:      st.CurrentText,
						StructID:  st.StructID,
						WordSwaps: st.WordSwaps,
						Locks:     st.Locks,
					})
					settled++
				}
			}
			if len(s.Seams) > 0 {
				s.SentIdx = s.Seams[0].SentIdx
				s.StatusMsg = fmt.Sprintf("Loop Pass %d: %d seam(s) flagged (%d clean settled). Jumped to S%d.", s.PassNum, len(s.Seams), settled, s.SentIdx+1)
			} else {
				s.StatusMsg = fmt.Sprintf("Loop Pass %d: paragraph seams are clean! Ready for next paragraph.", s.PassNum)
			}
		}
	}
	s.refreshParagraph()
}

// NextSentence moves in the direction of the current pass (backward moves
// end->start, forward moves start->end, loop jumps between flagged seams).
func (s *Session) NextSentence() {
	blkSents := s.ActiveBlockSentences()
	if len(blkSents) == 0 {
		return
	}
	switch s.Dir {
	case PassBackward:
		if s.SentIdx > 0 {
			s.SentIdx--
			s.refreshParagraph()
		} else {
			// Finished backward pass on this paragraph -> automatically transition to Forward Pass!
			s.SetPass(PassForward)
		}
	case PassLoop:
		if len(s.Seams) > 0 {
			for _, sm := range s.Seams {
				if sm.SentIdx > s.SentIdx {
					s.SentIdx = sm.SentIdx
					s.refreshParagraph()
					return
				}
			}
			s.SentIdx = s.Seams[0].SentIdx
			s.refreshParagraph()
			return
		}
		s.NextParagraph()
	default: // PassForward
		if s.SentIdx+1 < len(blkSents) {
			s.SentIdx++
			s.refreshParagraph()
		} else {
			// Reached end of paragraph -> run Looping Seam check automatically!
			s.SetPass(PassLoop)
		}
	}
}

// PrevSentence steps to the previous sentence within the active paragraph.
func (s *Session) PrevSentence() {
	blkSents := s.ActiveBlockSentences()
	if len(blkSents) == 0 {
		return
	}
	if s.Dir == PassBackward {
		if s.SentIdx+1 < len(blkSents) {
			s.SentIdx++
			s.refreshParagraph()
		}
		return
	}
	if s.SentIdx > 0 {
		s.SentIdx--
		s.refreshParagraph()
	} else if s.ParaPos > 0 {
		s.ParaPos--
		if prevSents := s.ActiveBlockSentences(); len(prevSents) > 0 {
			s.SentIdx = len(prevSents) - 1
		}
		s.refreshParagraph()
	}
}

// NextParagraph advances to the next prose paragraph and starts Pass 0 (Backward).
func (s *Session) NextParagraph() {
	if s.ParaPos+1 < len(s.ProseBlocks) {
		s.ParaPos++
		s.Dir = PassBackward
		s.PassNum = 0
		if sents := s.ActiveBlockSentences(); len(sents) > 0 {
			s.SentIdx = len(sents) - 1
		}
		s.resetParaSelection()
		s.refreshParagraph()
		s.StatusMsg = fmt.Sprintf("Paragraph %d/%d · Backward Pass started on landing sentence.", s.ParaPos+1, len(s.ProseBlocks))
	}
}

// PrevParagraph moves to the previous prose paragraph.
func (s *Session) PrevParagraph() {
	if s.ParaPos > 0 {
		s.ParaPos--
		s.SentIdx = 0
		s.resetParaSelection()
		s.refreshParagraph()
	}
}

// JumpParagraph selects a prose paragraph by index.
func (s *Session) JumpParagraph(paraPos int) {
	if paraPos < 0 || paraPos >= len(s.ProseBlocks) {
		return
	}
	s.ParaPos = paraPos
	if s.Dir == PassBackward {
		if sents := s.ActiveBlockSentences(); len(sents) > 0 {
			s.SentIdx = len(sents) - 1
		}
	} else {
		s.SentIdx = 0
	}
	s.resetParaSelection()
	s.refreshParagraph()
}

// JumpSentence selects a sentence within the active paragraph.
func (s *Session) JumpSentence(idx int) {
	sents := s.ActiveBlockSentences()
	if idx < 0 || idx >= len(sents) {
		return
	}
	s.SentIdx = idx
	s.refreshParagraph()
}

// HoverStructure updates the live preview to show the hovered structural option.
func (s *Session) HoverStructure(structID string) {
	if s.Plan == nil {
		return
	}
	if s.HoverKind == "struct" && s.HoverStructID == structID {
		return
	}
	s.flushHoverLog()
	for _, st := range s.Plan.Structures {
		if st.ID == structID {
			s.HoverKind = "struct"
			s.HoverStructID = structID
			s.HoverText = st.Text
			s.HoverSummary = fmt.Sprintf("Preview [%s] · Struct %.0f · Lin %.0f · Period %.0f · Handoff %.0f%% · Score %.1f",
				st.Label, st.StructScore.Score, st.Metrics.Score, st.Ngram.PeriodFit, st.TailNext*100, st.Combined)
			s.HoverStarted = time.Now()
			fb := s.evaluatePreviewFeedback(st.Text, st.Tree, true)
			s.HoverFeedback = &fb
			return
		}
	}
}

// HoverWord updates the live preview to show the completed sentence with that word option.
func (s *Session) HoverWord(slotIdx int, optID string) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	if s.HoverKind == "word" && s.HoverSlotIdx == slotIdx && s.HoverOptID == optID {
		return
	}
	s.flushHoverLog()
	slot := s.Plan.Slots[slotIdx]
	for _, opt := range slot.Options {
		if opt.ID == optID {
			s.HoverKind = "word"
			s.HoverSlotIdx = slotIdx
			s.HoverOptID = optID
			s.HoverText = opt.CompletedText
			glossHint := ""
			if opt.Gloss != "" {
				glossHint = " — " + truncShort(opt.Gloss, 60)
			}
			s.HoverSummary = fmt.Sprintf("Preview [%s -> %s (%s)] · ΔSnap %+.1f · ΔPeriod %+.1f · Sim %.2f · Score %.1f%s",
				slot.OrigText, opt.Surface, opt.Relation, opt.DeltaSnap, opt.DeltaNgram, opt.SemSim, opt.Combined, glossHint)
			s.HoverStarted = time.Now()
			fb := s.evaluatePreviewFeedback(opt.CompletedText, nil, true)
			s.HoverFeedback = &fb
			if s.DefOpen && s.DefFollowHover {
				s.DefineWord(opt.Surface, opt.Lemma, slot.POS)
			}
			return
		}
	}
}

// ClearHover restores the active sentence preview and logs dwell if >= 250ms.
func (s *Session) ClearHover() {
	s.flushHoverLog()
	s.clearHoverNoLog()
}

func (s *Session) clearHoverNoLog() {
	s.HoverKind = ""
	s.HoverStructID = ""
	s.HoverOptID = ""
	s.HoverText = ""
	s.HoverSummary = ""
	s.HoverStarted = time.Time{}
	s.HoverFeedback = nil
}

func (s *Session) flushHoverLog() {
	if s.HoverKind == "" || s.HoverStarted.IsZero() || s.Plan == nil {
		return
	}
	ms := time.Since(s.HoverStarted).Milliseconds()
	if ms < 250 {
		return // filter out accidental mouse pass-through
	}
	candID := s.HoverStructID
	if s.HoverKind == "word" || s.HoverKind == "phrase" {
		candID = s.HoverOptID
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:     s.Plan.BlockID,
		SentID:      s.Plan.SentID,
		Pass:        s.PassNum,
		Direction:   string(s.Dir),
		Action:      "hover",
		Text:        s.HoverText,
		HoveredCand: candID,
		HoveredMs:   ms,
	})
}

// HoverPhrase updates the live preview to show the completed sentence with a
// reconsidered multi-word phrase option.
func (s *Session) HoverPhrase(optID string) {
	if s.Plan == nil {
		return
	}
	if s.HoverKind == "phrase" && s.HoverOptID == optID {
		return
	}
	s.flushHoverLog()
	for _, opt := range s.PhraseOptions {
		if opt.ID == optID {
			s.HoverKind = "phrase"
			s.HoverOptID = optID
			s.HoverText = opt.CompletedText
			glossHint := ""
			if opt.Gloss != "" && opt.Gloss != "paired lexical rephrasing" && opt.Gloss != "idiomatic rephrasing" {
				glossHint = " — " + truncShort(opt.Gloss, 60)
			}
			s.HoverSummary = fmt.Sprintf("Phrase [%q -> %q (%s)] · ΔLin %+.1f · ΔSnap %+.1f · ΔPeriod %+.1f · Sim %.2f · Score %.1f%s",
				opt.OrigPhrase, opt.Phrase, opt.Relation, opt.DeltaLinear, opt.DeltaSnap, opt.DeltaNgram, opt.SemSim, opt.Combined, glossHint)
			s.HoverStarted = time.Now()
			fb := s.evaluatePreviewFeedback(opt.CompletedText, nil, true)
			s.HoverFeedback = &fb
			if s.DefOpen && s.DefFollowHover {
				s.DefineWord(opt.Phrase, "", "")
			}
			return
		}
	}
}

// HasSelection reports whether one or more contiguous slots are selected.
func (s *Session) HasSelection() bool {
	return s.Plan != nil && s.SelLo >= 0 && s.SelHi >= s.SelLo && s.SelHi < len(s.Plan.Slots)
}

// SelectedPhraseText returns the surface text of the currently selected slot span.
func (s *Session) SelectedPhraseText() string {
	if !s.HasSelection() {
		return ""
	}
	parts := make([]string, 0, s.SelHi-s.SelLo+1)
	for i := s.SelLo; i <= s.SelHi; i++ {
		parts = append(parts, s.Plan.Slots[i].Text)
	}
	return corenlp.Tidy(strings.Join(parts, " "))
}

// SlotCheckState returns the phrase checkbox state for slotIdx:
// 0 = unchecked, 1 = half-gray check (single-word anchor), 2 = full range check.
func (s *Session) SlotCheckState(slotIdx int) int {
	if !s.HasSelection() || slotIdx < s.SelLo || slotIdx > s.SelHi {
		return 0
	}
	if s.SelLo == s.SelHi {
		return 1
	}
	return 2
}

// SelectSingleSlot selects only slotIdx as a single-word half-gray anchor (no
// multi-word range extension). Clicking the same already-anchored single word
// clears the selection cleanly; clicking any other word moves the single-word
// selection to that word.
func (s *Session) SelectSingleSlot(slotIdx int) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	if s.HasSelection() && s.SelLo == slotIdx && s.SelHi == slotIdx {
		s.ClearSelection()
		return
	}
	s.SelLo, s.SelHi = slotIdx, slotIdx
	s.reconsiderSelectedPhrase()
}

// SelectSlotHeader toggles or extends the contiguous phrase selection via a
// slot's integrated checkbox:
//   - None selected -> half-gray single-word anchor at slotIdx.
//   - Same single word clicked again -> clears selection cleanly.
//   - Another box checked -> selects the full range to that slot.
//   - Endpoint of a multi-word range clicked -> shrinks range by one word.
//   - Interior of a multi-word range clicked -> clears selection cleanly.
func (s *Session) SelectSlotHeader(slotIdx int) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	switch {
	case !s.HasSelection():
		s.SelLo, s.SelHi = slotIdx, slotIdx
	case s.SelLo == slotIdx && s.SelHi == slotIdx:
		s.ClearSelection()
		return
	case slotIdx < s.SelLo:
		s.SelLo = slotIdx
	case slotIdx > s.SelHi:
		s.SelHi = slotIdx
	case slotIdx == s.SelLo:
		s.SelLo++
	case slotIdx == s.SelHi:
		s.SelHi--
	default:
		// Clicking inside an existing multi-word span clears cleanly so a word never gets stuck.
		s.ClearSelection()
		return
	}
	s.reconsiderSelectedPhrase()
}

// ExtendSelectionLeft grows the selected phrase span one slot to the left.
func (s *Session) ExtendSelectionLeft() {
	if !s.HasSelection() || s.SelLo <= 0 {
		return
	}
	s.SelLo--
	s.reconsiderSelectedPhrase()
}

// ExtendSelectionRight grows the selected phrase span one slot to the right.
func (s *Session) ExtendSelectionRight() {
	if !s.HasSelection() || s.SelHi+1 >= len(s.Plan.Slots) {
		return
	}
	s.SelHi++
	s.reconsiderSelectedPhrase()
}

// ClearSelection clears the active phrase span selection.
func (s *Session) ClearSelection() {
	s.ClearHover()
	s.SelLo, s.SelHi = -1, -1
	s.PhraseOptions = nil
	s.ActiveSenses = nil
	s.LocalBoosts = nil
	s.LocalDeweights = nil
	s.Expand2Hop = false
	s.ShowWeightChooser = false
	s.PhraseSearchDraft = ""
	s.WeightDraft = ""
	s.CustomPhraseDraft = ""
}

func (s *Session) currentPhraseOpts() lexicon.PhraseOpts {
	boosts := append([]string(nil), s.Store.Weights.Boost...)
	boosts = append(boosts, s.LocalBoosts...)
	deweights := append([]string(nil), s.Store.Weights.Deweight...)
	deweights = append(deweights, s.LocalDeweights...)
	return lexicon.PhraseOpts{
		DisabledSenses: s.DisabledSenses,
		BoostTerms:     boosts,
		DeweightTerms:  deweights,
		Expand2Hop:     s.Expand2Hop,
		SearchQuery:    s.PhraseSearchDraft,
	}
}

func (s *Session) collectSelectedSenses() []lexicon.SenseInfo {
	if !s.HasSelection() || s.Engine == nil || s.Engine.Lex == nil {
		return nil
	}
	var out []lexicon.SenseInfo
	seenWord := map[string]bool{}
	for i := s.SelLo; i <= s.SelHi; i++ {
		sl := s.Plan.Slots[i]
		if sl.Locked || sl.POS == "" {
			continue
		}
		lem := strings.ToLower(sl.Lemma)
		if lem == "" {
			lem = strings.ToLower(sl.Text)
		}
		if seenWord[lem] {
			continue
		}
		seenWord[lem] = true
		senses := s.Engine.Lex.Senses(lem, sl.POS, 4)
		out = append(out, senses...)
	}
	return out
}

func (s *Session) reconsiderSelectedPhrase() {
	if !s.HasSelection() {
		s.PhraseOptions = nil
		s.ActiveSenses = nil
		return
	}
	_, _, trees := s.ParagraphTexts()
	var prevTree, nextTree *corenlp.Tree
	if s.SentIdx > 0 && s.SentIdx-1 < len(trees) {
		prevTree = trees[s.SentIdx-1]
	}
	if s.SentIdx+1 < len(trees) {
		nextTree = trees[s.SentIdx+1]
	}
	s.ActiveSenses = s.collectSelectedSenses()
	s.PhraseOptions = s.Engine.ReconsiderPhrase(s.Plan, s.SelLo, s.SelHi, prevTree, nextTree, s.Dir, s.currentPhraseOpts(), s.Store.Weights.Etym)
	ph := s.SelectedPhraseText()
	s.CustomPhraseDraft = ph
	s.StatusMsg = fmt.Sprintf("Selected phrase %q (%d slots) · %d option(s).", ph, s.SelHi-s.SelLo+1, len(s.PhraseOptions))
}

// ToggleSense enables or disables a WordNet synset sense offset for the active
// phrase and immediately recomputes phrase alternatives.
func (s *Session) ToggleSense(offset int) {
	if s.DisabledSenses == nil {
		s.DisabledSenses = map[int]bool{}
	}
	if s.DisabledSenses[offset] {
		delete(s.DisabledSenses, offset)
	} else {
		s.DisabledSenses[offset] = true
	}
	if s.Plan != nil {
		_, _ = s.Store.Append(DecisionNode{
			BlockID:   s.Plan.BlockID,
			SentID:    s.Plan.SentID,
			Pass:      s.PassNum,
			Direction: string(s.Dir),
			Action:    "toggle_sense",
			Note:      fmt.Sprintf("offset=%d disabled=%v", offset, s.DisabledSenses[offset]),
		})
	}
	s.reconsiderSelectedPhrase()
}

// ToggleExpand2Hop switches 2-hop WordNet, derivational (+), and 1850-1950
// corpus wildcard expansion on/off for the active phrase.
func (s *Session) ToggleExpand2Hop() {
	s.Expand2Hop = !s.Expand2Hop
	s.reconsiderSelectedPhrase()
}

// ApplyPhraseSearch runs wildcard ("steady *", "* living"), concept/gloss, or
// inline "+boost -avoid" search on the currently selected phrase.
func (s *Session) ApplyPhraseSearch(query string) {
	s.PhraseSearchDraft = strings.TrimSpace(query)
	s.reconsiderSelectedPhrase()
}

// AddLocalBoost steers phrase ranking toward term for the active phrase.
func (s *Session) AddLocalBoost(term string) {
	term = strings.TrimSpace(strings.ToLower(term))
	if term == "" {
		return
	}
	s.LocalDeweights = removeFold(s.LocalDeweights, term)
	if !containsFold(s.LocalBoosts, term) {
		s.LocalBoosts = append(s.LocalBoosts, term)
	}
	s.WeightDraft = ""
	if s.Plan != nil {
		_, _ = s.Store.Append(DecisionNode{
			BlockID:   s.Plan.BlockID,
			SentID:    s.Plan.SentID,
			Pass:      s.PassNum,
			Direction: string(s.Dir),
			Action:    "boost",
			Note:      term,
		})
	}
	s.reconsiderSelectedPhrase()
}

// RemoveLocalBoost removes a local boost term.
func (s *Session) RemoveLocalBoost(term string) {
	s.LocalBoosts = removeFold(s.LocalBoosts, term)
	s.reconsiderSelectedPhrase()
}

// AddLocalDeweight suppresses term (and its WordNet synset / semantic neighbors)
// for the active phrase and logs it as a hard negative for NN training.
func (s *Session) AddLocalDeweight(term string) {
	term = strings.TrimSpace(strings.ToLower(term))
	if term == "" {
		return
	}
	s.LocalBoosts = removeFold(s.LocalBoosts, term)
	if !containsFold(s.LocalDeweights, term) {
		s.LocalDeweights = append(s.LocalDeweights, term)
	}
	s.WeightDraft = ""
	if s.Plan != nil {
		_, _ = s.Store.Append(DecisionNode{
			BlockID:   s.Plan.BlockID,
			SentID:    s.Plan.SentID,
			Pass:      s.PassNum,
			Direction: string(s.Dir),
			Action:    "deweight",
			Note:      term,
		})
	}
	s.reconsiderSelectedPhrase()
}

// RemoveLocalDeweight removes a local de-weight term.
func (s *Session) RemoveLocalDeweight(term string) {
	s.LocalDeweights = removeFold(s.LocalDeweights, term)
	s.reconsiderSelectedPhrase()
}

// AddGlobalBoost persists a book-wide boosted term in weights.json.
func (s *Session) AddGlobalBoost(term string) {
	term = strings.TrimSpace(strings.ToLower(term))
	if term == "" {
		return
	}
	_ = s.Store.AddGlobalBoost(term)
	s.WeightDraft = ""
	if s.HasSelection() {
		s.reconsiderSelectedPhrase()
	} else {
		s.refreshParagraph()
	}
}

// RemoveGlobalBoost removes a book-wide boosted term.
func (s *Session) RemoveGlobalBoost(term string) {
	_ = s.Store.RemoveGlobalBoost(term)
	if s.HasSelection() {
		s.reconsiderSelectedPhrase()
	} else {
		s.refreshParagraph()
	}
}

// AddGlobalDeweight persists a book-wide de-weighted term in weights.json and
// logs it as a hard negative for NN training.
func (s *Session) AddGlobalDeweight(term string) {
	term = strings.TrimSpace(strings.ToLower(term))
	if term == "" {
		return
	}
	_ = s.Store.AddGlobalDeweight(term)
	s.WeightDraft = ""
	if s.Plan != nil {
		_, _ = s.Store.Append(DecisionNode{
			BlockID:   s.Plan.BlockID,
			SentID:    s.Plan.SentID,
			Pass:      s.PassNum,
			Direction: string(s.Dir),
			Action:    "deweight",
			Note:      term,
		})
	}
	if s.HasSelection() {
		s.reconsiderSelectedPhrase()
	} else {
		s.refreshParagraph()
	}
}

// RemoveGlobalDeweight removes a book-wide de-weighted term.
func (s *Session) RemoveGlobalDeweight(term string) {
	_ = s.Store.RemoveGlobalDeweight(term)
	if s.HasSelection() {
		s.reconsiderSelectedPhrase()
	} else {
		s.refreshParagraph()
	}
}

// ApplyPhraseOption replaces the selected multi-word phrase with optID, logs
// the decision + candidate feature vectors for NN training, and recomposes.
func (s *Session) ApplyPhraseOption(optID string) {
	if !s.HasSelection() {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	var chosen *PhraseOption
	cands := make([]LoggedCandidate, 0, len(s.PhraseOptions)+1)
	cands = append(cands, LoggedCandidate{
		ID:       "ph_orig",
		Kind:     "phrase",
		Label:    s.SelectedPhraseText() + " (orig)",
		Text:     s.Plan.ActiveText,
		TextHash: sha256Hex(s.Plan.ActiveText),
	})
	for i := range s.PhraseOptions {
		o := &s.PhraseOptions[i]
		cands = append(cands, LoggedCandidate{
			ID:        o.ID,
			Kind:      "phrase",
			Label:     o.Phrase,
			Text:      o.CompletedText,
			TextHash:  sha256Hex(o.CompletedText),
			Heuristic: o.Heuristic,
			NNScore:   o.NNScore,
			Features:  o.Features,
		})
		if o.ID == optID {
			chosen = o
		}
	}
	if chosen == nil {
		return
	}
	tokLo := s.Plan.Slots[s.SelLo].Lo
	tokHi := s.Plan.Slots[s.SelHi].Hi
	adjustedLocks := shiftLocksAfterEdit(st.Locks, tokLo, tokHi, chosen.Phrase)
	_, _ = s.Store.Append(DecisionNode{
		BlockID:    s.Plan.BlockID,
		SentID:     s.Plan.SentID,
		Pass:       s.PassNum,
		Direction:  string(s.Dir),
		Action:     "select_phrase",
		Text:       chosen.CompletedText,
		StructID:   "as_is",
		WordSwaps:  map[int]string{},
		Locks:      adjustedLocks,
		ChosenCand: chosen.ID,
		Candidates: cands,
		Note:       fmt.Sprintf("Rephrased %q -> %q (%s)", chosen.OrigPhrase, chosen.Phrase, chosen.Relation),
	})
	s.StatusMsg = fmt.Sprintf("Rephrased %q -> %q and recomposed.", chosen.OrigPhrase, chosen.Phrase)
	s.refreshParagraph()
}

// ApplyCustomPhrase replaces the selected multi-word span with user-typed phrasing.
func (s *Session) ApplyCustomPhrase(replacement string) {
	replacement = strings.TrimSpace(replacement)
	if !s.HasSelection() || replacement == "" {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	orig := s.SelectedPhraseText()
	tokLo := s.Plan.Slots[s.SelLo].Lo
	tokHi := s.Plan.Slots[s.SelHi].Hi
	completed := SubstituteTokenSpan(s.Plan.ActiveTree, s.Plan.Slots, s.SelLo, s.SelHi, replacement)
	adjustedLocks := shiftLocksAfterEdit(st.Locks, tokLo, tokHi, replacement)
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "select_phrase",
		Text:      completed,
		StructID:  "as_is",
		WordSwaps: map[int]string{},
		Locks:     adjustedLocks,
		Note:      fmt.Sprintf("Custom phrase %q -> %q", orig, replacement),
	})
	s.StatusMsg = fmt.Sprintf("Replaced phrase %q -> %q and re-diagrammed.", orig, replacement)
	s.refreshParagraph()
}

// shiftLocksAfterEdit updates local SpanLock token offsets when tokens
// [editLo..editHi] are replaced by replacement, preserving any locks before or
// after the edited span without letting new tokens bleed into a locked phrase.
func shiftLocksAfterEdit(locks []linear.SpanLock, editLo, editHi int, replacement string) []linear.SpanLock {
	oldLen := editHi - editLo + 1
	newLen := corenlp.ParseFallback(replacement).N()
	if newLen == 0 {
		newLen = len(strings.Fields(replacement))
	}
	delta := newLen - oldLen
	out := make([]linear.SpanLock, 0, len(locks))
	for _, l := range locks {
		switch {
		case l.Hi < editLo:
			out = append(out, l)
		case l.Lo > editHi:
			shifted := l
			shifted.Lo += delta
			shifted.Hi += delta
			out = append(out, shifted)
		default:
			// Lock overlapped the edited span itself; drop it.
		}
	}
	return out
}

// LockSelectedSpan locks the entire selected multi-word span as a set phrase on this sentence.
func (s *Session) LockSelectedSpan() {
	if !s.HasSelection() {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	tokLo := s.Plan.Slots[s.SelLo].Lo
	tokHi := s.Plan.Slots[s.SelHi].Hi
	ph := s.SelectedPhraseText()
	locks := make([]linear.SpanLock, 0, len(st.Locks)+1)
	locks = append(locks, st.Locks...)
	removed := false
	for i := 0; i < len(locks); i++ {
		if (locks[i].Lo == tokLo && locks[i].Hi == tokHi) || (locks[i].Text != "" && strings.EqualFold(locks[i].Text, ph)) {
			locks = append(locks[:i], locks[i+1:]...)
			removed = true
			break
		}
	}
	action := "lock_phrase"
	if removed {
		action = "unlock_phrase"
		s.StatusMsg = fmt.Sprintf("Unlocked phrase %q.", ph)
	} else {
		locks = append(locks, linear.SpanLock{Lo: tokLo, Hi: tokHi, Text: ph, Label: "set: " + ph})
		s.StatusMsg = fmt.Sprintf("Locked %q as a set phrase for this sentence.", ph)
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    action,
		Text:      s.Plan.ActiveText,
		StructID:  st.StructID,
		WordSwaps: st.WordSwaps,
		Locks:     locks,
	})
	s.refreshParagraph()
}

// LockSelectedSpanGlobally adds the selected phrase to glossary_locks.json.
func (s *Session) LockSelectedSpanGlobally() {
	if !s.HasSelection() {
		return
	}
	s.LockGlobalPhrase(s.SelectedPhraseText())
}

// PreviewText returns the sentence currently shown in the live preview (hovered
// candidate if hovering, otherwise active recomposed sentence).
func (s *Session) PreviewText() string {
	if s.HoverText != "" {
		return s.HoverText
	}
	if s.Plan != nil {
		return s.Plan.ActiveText
	}
	return ""
}

// ToggleStructure selects a structural graph option (or deselects back to as_is)
// and recomposes all word options and bi-directional scores.
func (s *Session) ToggleStructure(structID string) {
	if s.Plan == nil {
		return
	}
	ss, st := s.ActiveSentence()
	if ss == nil || st == nil {
		return
	}
	targetID := structID
	if st.StructID == structID && structID != "as_is" {
		targetID = "as_is"
	}
	var chosen *ScoredStructure
	cands := make([]LoggedCandidate, 0, len(s.Plan.Structures))
	for i := range s.Plan.Structures {
		sc := &s.Plan.Structures[i]
		cands = append(cands, LoggedCandidate{
			ID:        sc.ID,
			Kind:      "structure",
			Label:     sc.Label,
			Text:      sc.Text,
			TextHash:  sha256Hex(sc.Text),
			Heuristic: sc.Heuristic,
			NNScore:   sc.NNScore,
			Features:  sc.Features,
		})
		if sc.ID == targetID {
			chosen = sc
		}
	}
	if chosen == nil {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:    s.Plan.BlockID,
		SentID:     s.Plan.SentID,
		Pass:       s.PassNum,
		Direction:  string(s.Dir),
		Action:     "select_structure",
		Text:       chosen.Text,
		StructID:   chosen.ID,
		WordSwaps:  map[int]string{}, // structure change resets token-index swaps cleanly
		Locks:      st.Locks,
		ChosenCand: chosen.ID,
		Candidates: cands,
	})
	s.StatusMsg = fmt.Sprintf("Structure set to %q — recomposed word lattice.", chosen.Label)
	s.refreshParagraph()
}

// ToggleWord selects or deselects a lexical alternative for slotIdx and recomposes.
func (s *Session) ToggleWord(slotIdx int, optID string) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	slot := s.Plan.Slots[slotIdx]
	if slot.Locked {
		s.StatusMsg = fmt.Sprintf("Slot %q is locked as a set phrase.", slot.Text)
		return
	}
	ss, st := s.ActiveSentence()
	if ss == nil || st == nil {
		return
	}

	swaps := make(map[int]string, len(st.WordSwaps)+1)
	for k, v := range st.WordSwaps {
		swaps[k] = v
	}

	cands := make([]LoggedCandidate, 0, len(slot.Options)+1)
	// Include keeping original word as a candidate in the decision tree.
	origCandID := fmt.Sprintf("w_%d_orig", slot.Lo)
	cands = append(cands, LoggedCandidate{
		ID:       origCandID,
		Kind:     "word",
		Label:    slot.OrigText + " (orig)",
		Text:     s.Plan.ActiveText,
		TextHash: sha256Hex(s.Plan.ActiveText),
	})
	var chosen *WordOption
	for i := range slot.Options {
		o := &slot.Options[i]
		cands = append(cands, LoggedCandidate{
			ID:        o.ID,
			Kind:      "word",
			Label:     o.Surface,
			Text:      o.CompletedText,
			TextHash:  sha256Hex(o.CompletedText),
			Heuristic: o.Heuristic,
			NNScore:   o.NNScore,
			Features:  o.Features,
		})
		if o.ID == optID {
			chosen = o
		}
	}

	action := "select_word"
	chosenID := origCandID
	newText := s.Plan.ActiveText
	if optID == origCandID || (chosen != nil && swaps[slot.Lo] == chosen.Surface) {
		delete(swaps, slot.Lo)
		action = "deselect_word"
		// Re-render without this swap.
		words := make([]string, s.Plan.ActiveTree.N()+1)
		for i := 1; i <= s.Plan.ActiveTree.N(); i++ {
			w := s.Plan.ActiveTree.Toks[i].Orig
			if sw, ok := swaps[i]; ok {
				w = sw
			}
			words[i] = w
		}
		newText = renderSwapped(s.Plan.ActiveTree, words)
		s.StatusMsg = fmt.Sprintf("Restored original word %q.", slot.OrigText)
	} else if chosen != nil {
		swaps[slot.Lo] = chosen.Surface
		chosenID = chosen.ID
		newText = chosen.CompletedText
		s.StatusMsg = fmt.Sprintf("Swapped %q -> %q (%s) and recomposed.", slot.OrigText, chosen.Surface, chosen.Relation)
	} else {
		return
	}

	_, _ = s.Store.Append(DecisionNode{
		BlockID:    s.Plan.BlockID,
		SentID:     s.Plan.SentID,
		Pass:       s.PassNum,
		Direction:  string(s.Dir),
		Action:     action,
		Text:       newText,
		StructID:   st.StructID,
		WordSwaps:  swaps,
		Locks:      st.Locks,
		ChosenCand: chosenID,
		Candidates: cands,
	})
	s.refreshParagraph()
}

// ToggleLockSlot locks or unlocks a token/phrase slot as a "set phrase" on this sentence.
func (s *Session) ToggleLockSlot(slotIdx int) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	slot := s.Plan.Slots[slotIdx]
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	locks := make([]linear.SpanLock, 0, len(st.Locks)+1)
	locks = append(locks, st.Locks...)
	removed := false
	for i := 0; i < len(locks); i++ {
		if (locks[i].Lo == slot.Lo && locks[i].Hi == slot.Hi) || (locks[i].Text != "" && strings.EqualFold(locks[i].Text, slot.Text)) {
			locks = append(locks[:i], locks[i+1:]...)
			removed = true
			break
		}
	}
	action := "lock_phrase"
	if removed {
		action = "unlock_phrase"
		s.StatusMsg = fmt.Sprintf("Unlocked %q.", slot.Text)
	} else {
		locks = append(locks, linear.SpanLock{Lo: slot.Lo, Hi: slot.Hi, Text: slot.Text, Label: "set: " + slot.Text})
		s.StatusMsg = fmt.Sprintf("Locked %q as a set phrase (protected from moves & swaps).", slot.Text)
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    action,
		Text:      s.Plan.ActiveText,
		StructID:  st.StructID,
		WordSwaps: st.WordSwaps,
		Locks:     locks,
	})
	s.refreshParagraph()
}

// LockGlobalPhrase adds a phrase to glossary_locks.json across the entire book.
func (s *Session) LockGlobalPhrase(phrase string) {
	phrase = strings.TrimSpace(phrase)
	if phrase == "" {
		return
	}
	if err := s.Store.AddGlobalPhrase(phrase); err != nil {
		s.StatusMsg = "Lock glossary error: " + err.Error()
		return
	}
	s.LockDraft = ""
	s.StatusMsg = fmt.Sprintf("Locked %q globally as a set phrase.", phrase)
	s.refreshParagraph()
}

// ApplyManualRewrite makes a user-typed rewrite the new base sentence,
// re-diagrams it, and regenerates fresh structural & word options from it.
func (s *Session) ApplyManualRewrite(newText string) {
	newText = strings.TrimSpace(newText)
	if s.Plan == nil || newText == "" {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "manual_rewrite",
		Text:      newText,
		StructID:  "as_is",
		WordSwaps: map[int]string{},
		Locks:     nil,
		Note:      "Manual rewrite adopted as new base",
	})
	s.StatusMsg = "Adopted manual rewrite as new base & re-diagrammed options."
	s.refreshParagraph()
}

// ToggleEtymBias toggles Anglo-Saxon (+OE) & Greek (+Grk) boosting and
// Latinate (−Lat) de-weighting across word & phrase scoring and saves weights.json.
func (s *Session) ToggleEtymBias() {
	s.Store.Weights.Etym.Enabled = !s.Store.Weights.Etym.Enabled
	_ = s.Store.SaveWeights()
	if s.Store.Weights.Etym.Enabled {
		s.StatusMsg = fmt.Sprintf("Etymology bias ON (OE +%.0f, Grk +%.0f, Lat -%.0f).",
			s.Store.Weights.Etym.AngloBoost, s.Store.Weights.Etym.GreekBoost, s.Store.Weights.Etym.LatinPenalty)
	} else {
		s.StatusMsg = "Etymology bias OFF."
	}
	if s.HasSelection() {
		s.reconsiderSelectedPhrase()
	} else {
		s.refreshParagraph()
	}
}

// IsParagraphDone reports whether the paragraph block has been sealed via AcceptParagraph.
func (s *Session) IsParagraphDone(blockID string) bool {
	if s.Store == nil {
		return false
	}
	bs, ok := s.Store.BlockStates[blockID]
	return ok && bs.Status == "completed"
}

// AcceptParagraph seals the entire active paragraph: settles every sentence in
// the block, logs a paragraph-level accept_paragraph node (including paragraph
// cadence metrics and any intentionally overridden seam warnings), and advances
// to the next paragraph's Backward Pass.
func (s *Session) AcceptParagraph() {
	blk := s.ActiveBlock()
	if blk == nil {
		return
	}
	blkSents := s.ActiveBlockSentences()
	_, texts, _ := s.ParagraphTexts()
	for i, ss := range blkSents {
		st := s.Store.States[ss.ID]
		txt := ss.Text
		var structID string
		var swaps map[int]string
		var locks []linear.SpanLock
		if st != nil {
			if st.CurrentText != "" {
				txt = st.CurrentText
			}
			structID = st.StructID
			swaps = st.WordSwaps
			locks = st.Locks
		}
		if i < len(texts) && texts[i] != "" {
			txt = texts[i]
		}
		_, _ = s.Store.Append(DecisionNode{
			BlockID:   blk.ID,
			SentID:    ss.ID,
			Pass:      s.PassNum,
			Direction: string(s.Dir),
			Action:    "settle",
			Text:      txt,
			StructID:  structID,
			WordSwaps: swaps,
			Locks:     locks,
		})
	}
	pm := cadence.ScoreParagraph(texts, s.Engine.Lex)
	seams := make([]string, 0, len(s.Seams))
	for _, sm := range s.Seams {
		seams = append(seams, fmt.Sprintf("[%s] %s", sm.Kind, sm.Message))
	}
	paraText := strings.Join(texts, " ")
	_, _ = s.Store.Append(DecisionNode{
		BlockID:         blk.ID,
		SentID:          "",
		Pass:            s.PassNum,
		Direction:       string(s.Dir),
		Action:          "accept_paragraph",
		Text:            paraText,
		ParaMetrics:     &pm,
		OverriddenSeams: seams,
		Note:            fmt.Sprintf("Paragraph %d sealed (%d sentences, %d overridden seams)", s.ParaPos+1, len(blkSents), len(seams)),
	})

	if s.ParaPos+1 < len(s.ProseBlocks) {
		prevPos := s.ParaPos + 1
		s.NextParagraph()
		s.StatusMsg = fmt.Sprintf("Completed P%d ✓ · Now on P%d/%d (Backward Pass).", prevPos, s.ParaPos+1, len(s.ProseBlocks))
	} else {
		s.refreshParagraph()
		s.StatusMsg = fmt.Sprintf("Completed final paragraph P%d/%d ✓! Ready to Rebuild Chapter.", s.ParaPos+1, len(s.ProseBlocks))
	}
}

// Accept commits the current recomposed sentence into the decision tree with
// full candidate context for NN training, then advances in pass order.
func (s *Session) Accept() {
	if s.Plan == nil {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	cands := make([]LoggedCandidate, 0, len(s.Plan.Structures))
	for _, sc := range s.Plan.Structures {
		cands = append(cands, LoggedCandidate{
			ID:        sc.ID,
			Kind:      "structure",
			Label:     sc.Label,
			Text:      sc.Text,
			TextHash:  sha256Hex(sc.Text),
			Heuristic: sc.Heuristic,
			NNScore:   sc.NNScore,
			Features:  sc.Features,
		})
	}
	action := "accept"
	if s.Dir == PassBackward && s.Plan.Goal.WantLandingPunch {
		action = "pin_anchor"
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:    s.Plan.BlockID,
		SentID:     s.Plan.SentID,
		Pass:       s.PassNum,
		Direction:  string(s.Dir),
		Action:     action,
		Text:       s.Plan.ActiveText,
		StructID:   st.StructID,
		WordSwaps:  st.WordSwaps,
		Locks:      st.Locks,
		ChosenCand: st.StructID,
		Candidates: cands,
	})
	s.StatusMsg = fmt.Sprintf("Committed (%s) for %s.", action, s.Plan.SentID)
	s.NextSentence()
}

// KeepAsIs accepts the original/base sentence unchanged and advances.
func (s *Session) KeepAsIs() {
	if s.Plan == nil {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	cands := make([]LoggedCandidate, 0, len(s.Plan.Structures))
	for _, sc := range s.Plan.Structures {
		cands = append(cands, LoggedCandidate{
			ID:        sc.ID,
			Kind:      "structure",
			Label:     sc.Label,
			Text:      sc.Text,
			TextHash:  sha256Hex(sc.Text),
			Heuristic: sc.Heuristic,
			NNScore:   sc.NNScore,
			Features:  sc.Features,
		})
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:    s.Plan.BlockID,
		SentID:     s.Plan.SentID,
		Pass:       s.PassNum,
		Direction:  string(s.Dir),
		Action:     "keep_as_is",
		Text:       st.BaseText,
		StructID:   "as_is",
		WordSwaps:  map[int]string{},
		Locks:      st.Locks,
		ChosenCand: "as_is",
		Candidates: cands,
	})
	s.StatusMsg = fmt.Sprintf("Kept %s as is.", s.Plan.SentID)
	s.NextSentence()
}

// Reject resets any pending structure/word modifications back to BaseText.
func (s *Session) Reject() {
	if s.Plan == nil {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "reject",
		Text:      st.BaseText,
		StructID:  "as_is",
		WordSwaps: map[int]string{},
		Locks:     st.Locks,
	})
	s.StatusMsg = "Reset sentence back to its base wording."
	s.refreshParagraph()
}

// TrainNN trains the local inkline-style pure-Go NN ranker from logged decisions.
func (s *Session) TrainNN() {
	stats, err := s.Engine.TrainFromDecisions()
	if err != nil {
		s.StatusMsg = "NN train: " + err.Error()
		return
	}
	s.LastTrainInfo = fmt.Sprintf("NN: %d pairs · loss %.3f->%.3f · acc %.0f%%", stats.Pairs, stats.InitialLoss, stats.FinalLoss, stats.PairAcc*100)
	s.StatusMsg = "Trained local ranker (" + s.LastTrainInfo + ") and re-ranked options."
	s.refreshParagraph()
}

// Rebuild writes the rebuilt chapter deterministically to civ/notes/compose/rebuilt/.
func (s *Session) Rebuild() {
	outPath := filepath.Join(s.Engine.StateDir, "rebuilt", s.Chapter+".md")
	res, err := RebuildChapter(s.Snapshot, s.Store, outPath)
	if err != nil {
		s.StatusMsg = "Rebuild error: " + err.Error()
		return
	}
	s.StatusMsg = fmt.Sprintf("Rebuilt %s (%d/%d changed, %d accepted) -> %s",
		res.Chapter, res.ChangedSents, res.TotalSents, res.AcceptedSents, filepath.Base(res.OutPath))
}

// ParaCadence returns live cadence metrics for the active paragraph (using
// PreviewText for the active sentence so hover previews update paragraph metrics too!).
func (s *Session) ParaCadence() cadence.ParaMetrics {
	_, texts, _ := s.ParagraphTexts()
	if s.SentIdx >= 0 && s.SentIdx < len(texts) {
		if pv := s.PreviewText(); pv != "" {
			texts[s.SentIdx] = pv
		}
	}
	return cadence.ScoreParagraph(texts, s.Engine.Lex)
}

// NNStatus returns a short badge describing the local NN ranker state.
func (s *Session) NNStatus() string {
	if s.Engine == nil || s.Engine.Ranker == nil || s.Engine.Ranker.Trained == 0 {
		return "NN: untrained (heuristic)"
	}
	mode := "ON"
	if !s.Engine.UseNN {
		mode = "OFF"
	}
	return fmt.Sprintf("NN:%s (%d pairs)", mode, s.Engine.Ranker.Trained)
}

// DefineWord pulls up inline WordNet 3.1 + local OED 2nd Edition definitions
// for word (falling back to lemma / de-inflected bases automatically). If word
// is a multi-word phrase with no direct phrase entry in either dictionary, it
// populates quick-jump chips for every constituent word and displays the first
// content word automatically.
func (s *Session) DefineWord(word, lemma, ptbPOS string) {
	q := strings.TrimSpace(strings.Trim(word, ".,;:!?\"'()[]{}«»“”‘’"))
	if q == "" {
		return
	}
	if s.DefTab == "" {
		s.DefTab = "both"
	}
	s.OpenDetail("definitions")
	s.DefShowAllOED = false

	// Build quick-jump word chips when defining a multi-word phrase; preserve
	// existing phrase chips if the user just clicked one of them.
	fields := strings.Fields(q)
	if len(fields) > 1 {
		chips := []string{q}
		seen := map[string]bool{strings.ToLower(q): true}
		for _, f := range fields {
			cf := strings.Trim(f, ".,;:!?\"'()[]{}«»“”‘’")
			if cf == "" || seen[strings.ToLower(cf)] {
				continue
			}
			seen[strings.ToLower(cf)] = true
			chips = append(chips, cf)
		}
		s.DefChips = chips
	} else if !containsFold(s.DefChips, q) {
		s.DefChips = nil
	}

	wn, oed := s.lookupBoth(q, lemma, ptbPOS)
	displayQ := q
	// If a multi-word phrase has zero hits in both WordNet and OED, jump to its
	// first content word while keeping DefChips so all constituent words are 1 click away.
	if len(fields) > 1 && len(wn.Senses) == 0 && len(oed.Articles) == 0 {
		if firstW := pickContentWord(fields); firstW != "" {
			wn, oed = s.lookupBoth(firstW, "", "")
			displayQ = firstW
		}
	}

	s.DefQuery = displayQ
	s.DefDraft = displayQ
	s.DefWN = wn
	s.DefOED = oed
	s.StatusMsg = fmt.Sprintf("Defined %q · WordNet: %d sense(s) · OED: %d article(s).",
		displayQ, len(wn.Senses), len(oed.Articles))
}

func (s *Session) lookupBoth(word, lemma, ptbPOS string) (lexicon.WordNetDefinition, lexicon.OEDDefinition) {
	var wn lexicon.WordNetDefinition
	var oed lexicon.OEDDefinition
	if s.Engine == nil {
		return wn, oed
	}
	if s.Engine.Lex != nil {
		wn = s.Engine.Lex.DefineWordNet(word, lemma, ptbPOS)
	}
	if s.Engine.OED.Ready() {
		var cands []string
		if s.Engine.Lex != nil {
			cands = s.Engine.Lex.CandidateLemmas(word, lemma)
		} else if lemma != "" {
			cands = []string{lemma}
		}
		oed = s.Engine.OED.Define(word, cands)
	}
	return wn, oed
}

// DefineSlot opens inline definitions for the token/phrase in slotIdx.
func (s *Session) DefineSlot(slotIdx int) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	sl := s.Plan.Slots[slotIdx]
	s.DefineWord(sl.Text, sl.Lemma, sl.POS)
}

// DefineWordOption opens inline definitions for one candidate word alternative.
func (s *Session) DefineWordOption(slotIdx int, optID string) {
	if s.Plan == nil || slotIdx < 0 || slotIdx >= len(s.Plan.Slots) {
		return
	}
	sl := s.Plan.Slots[slotIdx]
	for _, opt := range sl.Options {
		if opt.ID == optID {
			s.DefineWord(opt.Surface, opt.Lemma, sl.POS)
			return
		}
	}
}

// DefinePhraseOption opens inline definitions for one candidate phrase alternative.
func (s *Session) DefinePhraseOption(optID string) {
	for _, opt := range s.PhraseOptions {
		if opt.ID == optID {
			s.DefineWord(opt.Phrase, "", "")
			return
		}
	}
}

// DefineCurrent defines the currently hovered word/phrase, selected span, or
// focused diagram slot (bound to shortcut D).
func (s *Session) DefineCurrent() {
	switch {
	case s.HoverKind == "word" && s.HoverOptID != "":
		s.DefineWordOption(s.HoverSlotIdx, s.HoverOptID)
	case s.HoverKind == "phrase" && s.HoverOptID != "":
		s.DefinePhraseOption(s.HoverOptID)
	case s.HasSelection():
		if s.SelLo == s.SelHi {
			s.DefineSlot(s.SelLo)
		} else {
			s.DefineWord(s.SelectedPhraseText(), "", "")
		}
	case s.Plan != nil && s.DiagramSlot >= 0 && s.DiagramSlot < len(s.Plan.Slots):
		s.DefineSlot(s.DiagramSlot)
	default:
		s.OpenDetail("definitions")
		if s.DefTab == "" {
			s.DefTab = "both"
		}
	}
}

// ToggleDefOpen shows or hides the Definitions tab in the Unified Details pane.
func (s *Session) ToggleDefOpen() {
	if s.DetailActive == "definitions" {
		s.CloseDetailTab("definitions")
		return
	}
	if s.DefQuery != "" {
		s.OpenDetail("definitions")
		return
	}
	s.DefineCurrent()
}

// CloseDefinitions closes the Definitions tab cleanly.
func (s *Session) CloseDefinitions() {
	s.CloseDetailTab("definitions")
}

// OpenDetail opens (or focuses) kind in the unified right-pane Details panel,
// preserving any other open tabs so the user can switch freely between them.
func (s *Session) OpenDetail(kind string) {
	if kind == "" {
		return
	}
	found := false
	for _, t := range s.DetailTabs {
		if t == kind {
			found = true
			break
		}
	}
	if !found {
		s.DetailTabs = append(s.DetailTabs, kind)
	}
	s.DetailActive = kind
	s.DefOpen = s.HasDetailTab("definitions")
	if kind != "definitions" {
		s.DefFocus = false
	}
	if kind != "regenerate" {
		s.RegenBgFocus = false
		s.RegenModelFocus = false
	}
}

// ToggleDetail opens kind if not currently active, or closes that tab if active.
func (s *Session) ToggleDetail(kind string) {
	if s.DetailActive == kind {
		s.CloseDetailTab(kind)
		return
	}
	s.OpenDetail(kind)
}

// HasDetailTab reports whether kind is currently open in the Details tab strip.
func (s *Session) HasDetailTab(kind string) bool {
	for _, t := range s.DetailTabs {
		if t == kind {
			return true
		}
	}
	return false
}

// CloseDetailTab closes one tab from the unified Details panel and switches
// focus to the previous open tab (or collapses the panel if none remain).
func (s *Session) CloseDetailTab(kind string) {
	idx := -1
	for i, t := range s.DetailTabs {
		if t == kind {
			idx = i
			break
		}
	}
	if idx >= 0 {
		s.DetailTabs = append(s.DetailTabs[:idx], s.DetailTabs[idx+1:]...)
	}
	if kind == "chap_preview" {
		s.ChapPreviewIDs = nil
	}
	if s.DetailActive == kind {
		if len(s.DetailTabs) > 0 {
			nextIdx := idx - 1
			if nextIdx < 0 {
				nextIdx = 0
			}
			if nextIdx >= len(s.DetailTabs) {
				nextIdx = len(s.DetailTabs) - 1
			}
			s.DetailActive = s.DetailTabs[nextIdx]
		} else {
			s.DetailActive = ""
			s.DetailExpanded = false
		}
	}
	s.DefOpen = s.HasDetailTab("definitions")
	if s.DetailActive != "definitions" {
		s.DefFocus = false
	}
	if s.DetailActive != "regenerate" {
		s.RegenBgFocus = false
		s.RegenModelFocus = false
	}
}

// CloseAllDetails uniformly closes the entire right-pane Details panel.
func (s *Session) CloseAllDetails() {
	s.DetailTabs = nil
	s.DetailActive = ""
	s.DetailExpanded = false
	s.DefOpen = false
	s.DefFocus = false
	s.RegenBgFocus = false
	s.RegenModelFocus = false
	s.ChapPreviewIDs = nil
}

// FixGrammar applies a 1-click mechanical grammar replacement to the active
// sentence, logs a fix_grammar node, and recomposes.
func (s *Session) FixGrammar(find, repl string) {
	if s.Plan == nil || find == "" || repl == "" {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	idx := strings.Index(s.Plan.ActiveText, find)
	if idx < 0 {
		return
	}
	updated := s.Plan.ActiveText[:idx] + repl + s.Plan.ActiveText[idx+len(find):]
	if updated == s.Plan.ActiveText {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "fix_grammar",
		Text:      updated,
		StructID:  "as_is",
		WordSwaps: map[int]string{},
		Locks:     st.Locks,
		Note:      fmt.Sprintf("Grammar %q -> %q", find, repl),
	})
	s.StatusMsg = fmt.Sprintf("Fixed grammar %q → %q.", find, repl)
	s.refreshParagraph()
}

// IgnoreSpellingWord accepts word into the session spell-checker dictionary and
// immediately refreshes sentence feedback.
func (s *Session) IgnoreSpellingWord(word string) {
	if s.Engine == nil || s.Engine.Spell == nil || strings.TrimSpace(word) == "" {
		return
	}
	s.Engine.Spell.AddWords([]string{word})
	s.StatusMsg = fmt.Sprintf("Added %q to session spelling dictionary.", word)
	s.refreshParagraph()
}

// SelectWordByText finds the first unlocked slot matching word in the active
// sentence and selects it in the Word Lattice for immediate swapping.
func (s *Session) SelectWordByText(word string) bool {
	if s.Plan == nil {
		return false
	}
	want := strings.ToLower(strings.Trim(word, ".,;:!?\"'()[]{}"))
	if want == "" {
		return false
	}
	for i, sl := range s.Plan.Slots {
		if sl.Locked {
			continue
		}
		got := strings.ToLower(strings.Trim(sl.Text, ".,;:!?\"'()[]{}"))
		if got == want {
			s.SelectSingleSlot(i)
			return true
		}
	}
	return false
}

// UpdateRewriteDraft updates the Manual Rewrite editor buffer and live-scores
// Spelling, Linear, N-gram, and Structure for immediate banded gauge feedback.
func (s *Session) UpdateRewriteDraft(text string) {
	s.RewriteDraft = text
	trimmed := strings.TrimSpace(text)
	if s.Plan == nil || trimmed == "" || trimmed == strings.TrimSpace(s.Plan.ActiveText) {
		s.DraftFeedback = nil
		return
	}
	fb := s.evaluatePreviewFeedback(trimmed, nil, true)
	s.DraftFeedback = &fb
}

// ActivePreviewFeedback returns whichever live preview (hover candidate or
// in-progress Manual Rewrite draft) is currently active, plus its source tag.
func (s *Session) ActivePreviewFeedback() (*SentenceFeedback, string) {
	if s.HoverFeedback != nil {
		return s.HoverFeedback, "hover"
	}
	if s.DraftFeedback != nil {
		return s.DraftFeedback, "draft"
	}
	return nil, ""
}

func (s *Session) evaluatePreviewFeedback(text string, tree *corenlp.Tree, fastParse bool) SentenceFeedback {
	var prevTree, prev2Tree, nextTree *corenlp.Tree
	_, _, trees := s.ParagraphTexts()
	if s.SentIdx > 0 && s.SentIdx-1 < len(trees) {
		prevTree = trees[s.SentIdx-1]
	}
	if s.SentIdx > 1 && s.SentIdx-2 < len(trees) {
		prev2Tree = trees[s.SentIdx-2]
	}
	if s.SentIdx+1 < len(trees) {
		nextTree = trees[s.SentIdx+1]
	}
	var goal BackwardGoal
	if s.Plan != nil {
		goal = s.Plan.Goal
	}
	return s.Engine.EvaluateFeedback(text, tree, prevTree, prev2Tree, nextTree, goal, fastParse)
}

// FixSpelling replaces a misspelled or British-spelled word in the active
// sentence, logs a fix_spelling decision node, and recomposes.
func (s *Session) FixSpelling(badWord, replacement string) {
	if s.Plan == nil || badWord == "" || replacement == "" {
		return
	}
	_, st := s.ActiveSentence()
	if st == nil {
		return
	}
	updated, ok := replaceWholeWordOnce(s.Plan.ActiveText, badWord, replacement)
	if !ok || updated == s.Plan.ActiveText {
		return
	}
	_, _ = s.Store.Append(DecisionNode{
		BlockID:   s.Plan.BlockID,
		SentID:    s.Plan.SentID,
		Pass:      s.PassNum,
		Direction: string(s.Dir),
		Action:    "fix_spelling",
		Text:      updated,
		StructID:  "as_is",
		WordSwaps: map[int]string{},
		Locks:     st.Locks,
		Note:      fmt.Sprintf("Spelling %q -> %q", badWord, replacement),
	})
	s.StatusMsg = fmt.Sprintf("Fixed spelling %q -> %q.", badWord, replacement)
	s.refreshParagraph()
}

// FixDraftSpelling replaces a misspelled or British-spelled word inside the
// live Manual Rewrite draft buffer and re-scores it immediately.
func (s *Session) FixDraftSpelling(badWord, replacement string) {
	if badWord == "" || replacement == "" {
		return
	}
	updated, ok := replaceWholeWordOnce(s.RewriteDraft, badWord, replacement)
	if !ok {
		return
	}
	s.UpdateRewriteDraft(updated)
	s.StatusMsg = fmt.Sprintf("Fixed rewrite draft spelling %q -> %q.", badWord, replacement)
}

func replaceWholeWordOnce(text, target, repl string) (string, bool) {
	if target == "" {
		return text, false
	}
	lowText := strings.ToLower(text)
	lowTarget := strings.ToLower(target)
	start := 0
	for start < len(lowText) {
		idx := strings.Index(lowText[start:], lowTarget)
		if idx < 0 {
			return text, false
		}
		abs := start + idx
		end := abs + len(lowTarget)
		leftOK := abs == 0 || !isWordCharByte(text[abs-1])
		rightOK := end == len(text) || !isWordCharByte(text[end])
		if leftOK && rightOK {
			return text[:abs] + repl + text[end:], true
		}
		start = abs + 1
	}
	return text, false
}

func isWordCharByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func pickContentWord(words []string) string {
	stop := map[string]bool{
		"a": true, "an": true, "the": true, "of": true, "to": true, "in": true,
		"on": true, "at": true, "by": true, "for": true, "from": true, "with": true,
		"and": true, "or": true, "but": true, "as": true, "into": true, "through": true,
	}
	firstAny := ""
	for _, raw := range words {
		w := strings.Trim(raw, ".,;:!?\"'()[]{}«»“”‘’")
		if w == "" {
			continue
		}
		if firstAny == "" {
			firstAny = w
		}
		if !stop[strings.ToLower(w)] && len(w) >= 3 {
			return w
		}
	}
	return firstAny
}

func truncShort(s string, n int) string {
	s = strings.TrimSpace(s)
	if cut := strings.IndexByte(s, ';'); cut > 12 {
		s = strings.TrimSpace(s[:cut])
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var _ = nn.FeatureDim
