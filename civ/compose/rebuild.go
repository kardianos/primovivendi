package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RebuildResult summarizes a deterministic chapter rebuild from its frozen
// snapshot + decision tree.
type RebuildResult struct {
	Chapter       string `json:"chapter"`
	OutPath       string `json:"out_path"`
	TotalSents    int    `json:"total_sents"`
	ChangedSents  int    `json:"changed_sents"`
	AcceptedSents int    `json:"accepted_sents"`
	Markdown      string `json:"-"`
}

// RebuildChapter deterministically projects a frozen ChapterSnapshot + its
// DecisionStore into rebuilt Markdown without modifying civ/chapters/*.md.
func RebuildChapter(snap *ChapterSnapshot, ds *DecisionStore, outPath string) (RebuildResult, error) {
	var res RebuildResult
	res.Chapter = snap.Chapter
	res.OutPath = outPath

	var sb strings.Builder
	blocks := ds.EffectiveBlocks(snap)
	chapRestructured := len(ds.BlockOrder) > 0
	origByID := map[string]DocBlock{}
	for _, ob := range snap.Blocks {
		origByID[ob.ID] = ob
	}
	for _, blk := range blocks {
		curSents := ds.BlockSentences(blk)
		if blk.Kind != "prose" || len(curSents) == 0 {
			sb.WriteString(blk.Raw)
			sb.WriteString(blk.Separator)
			continue
		}
		origBlk, hasOrig := origByID[blk.ID]
		restructured := chapRestructured || !hasOrig || len(curSents) != len(origBlk.Sentences)
		rebuiltSents := make([]string, len(curSents))
		for i, s := range curSents {
			res.TotalSents++
			txt := s.Text
			if st, ok := ds.States[s.ID]; ok {
				if st.Status == "accepted" || st.Status == "settled" || st.Status == "rewritten" || st.Status == "anchored" {
					res.AcceptedSents++
					if st.CurrentText != "" {
						txt = st.CurrentText
					}
				}
			}
			if restructured || i >= len(origBlk.Sentences) || txt != origBlk.Sentences[i].Text {
				res.ChangedSents++
			}
			rebuiltSents[i] = txt
		}
		sb.WriteString(strings.Join(rebuiltSents, " "))
		sb.WriteString(blk.Separator)
	}
	res.Markdown = sb.String()
	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return res, err
		}
		tmp := outPath + ".tmp"
		if err := os.WriteFile(tmp, []byte(res.Markdown), 0o644); err != nil {
			return res, err
		}
		if err := os.Rename(tmp, outPath); err != nil {
			return res, err
		}
	}
	return res, nil
}

// DiffSummary renders a compact human-readable diff between the frozen snapshot
// and the current decision-tree rebuild.
func DiffSummary(snap *ChapterSnapshot, ds *DecisionStore) string {
	var sb strings.Builder
	changed := 0
	if len(ds.BlockOrder) > 0 {
		origProse := 0
		for _, ob := range snap.Blocks {
			if ob.Kind == "prose" && len(ob.Sentences) > 0 {
				origProse++
			}
		}
		newProse := 0
		for _, nb := range ds.BlockOrder {
			if nb.Kind == "prose" && len(ds.BlockSentences(nb)) > 0 {
				newProse++
			}
		}
		fmt.Fprintf(&sb, "[chapter] restructured paragraphs (%d -> %d prose blocks)\n\n", origProse, newProse)
		changed++
	}
	for _, blk := range ds.EffectiveBlocks(snap) {
		curSents := ds.BlockSentences(blk)
		if bs, ok := ds.BlockStates[blk.ID]; ok && len(bs.Sentences) > 0 {
			origTexts := make([]string, len(blk.Sentences))
			for i, s := range blk.Sentences {
				origTexts[i] = s.Text
			}
			newTexts := make([]string, len(curSents))
			for i, s := range curSents {
				t := s.Text
				if st, ok := ds.States[s.ID]; ok && st.CurrentText != "" {
					t = st.CurrentText
				}
				newTexts[i] = t
			}
			origPara := strings.Join(origTexts, " ")
			newPara := strings.Join(newTexts, " ")
			if newPara != origPara {
				changed++
				fmt.Fprintf(&sb, "[%s] (paragraph edit: %d -> %d sentences)\n  - %s\n  + %s\n\n",
					blk.ID, len(origTexts), len(newTexts), origPara, newPara)
			}
			continue
		}
		for _, s := range curSents {
			st, ok := ds.States[s.ID]
			if !ok || st.CurrentText == "" || st.CurrentText == s.Text {
				continue
			}
			changed++
			fmt.Fprintf(&sb, "[%s] (%s)\n  - %s\n  + %s\n\n", s.ID, st.Status, s.Text, st.CurrentText)
		}
	}
	if changed == 0 {
		return "No sentence changes recorded yet.\n"
	}
	return sb.String()
}
