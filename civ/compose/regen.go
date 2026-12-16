package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"po/civ/sys/corenlp"
)

const (
	defaultGrokEndpoint = "https://api.x.ai/v1/responses"
	defaultGrokModel    = "grok-4.7"
)

// GenConfig controls the Guided Regenerate API client.
// By default it targets xAI's Responses API (/v1/responses) with prompt caching,
// stateful tool-call chaining (previous_response_id), and the local score_prose
// tool so Grok can inspect compose's real mechanical scores and self-edit before
// presenting candidates. Pointing Endpoint at a /chat/completions URL switches
// automatically to standard OpenAI-compatible Chat Completions tool calling.
type GenConfig struct {
	Endpoint        string
	Model           string
	APIKey          string
	APIKeySource    string
	ReasoningEffort string // "low", "medium", "high" (sent on Grok reasoning models)
	SelfEdit        bool
	MaxRounds       int
	NumAngles       int
	HTTPClient      *http.Client
}

// DefaultGenConfig builds generator defaults from environment variables and
// optional local gitignored key files (civ/.xaikey or .xaikey).
func DefaultGenConfig(root string) GenConfig {
	endpoint := strings.TrimSpace(os.Getenv("CIV_GEN_URL"))
	if endpoint == "" {
		endpoint = defaultGrokEndpoint
	}
	model := strings.TrimSpace(os.Getenv("CIV_GEN_MODEL"))
	if model == "" {
		model = defaultGrokModel
	}
	effort := strings.TrimSpace(os.Getenv("CIV_GEN_EFFORT"))
	if effort == "" {
		effort = "low"
	}
	key, src := resolveGenAPIKey(root, endpoint)
	return GenConfig{
		Endpoint:        endpoint,
		Model:           model,
		APIKey:          key,
		APIKeySource:    src,
		ReasoningEffort: effort,
		SelfEdit:        true,
		MaxRounds:       2,
		NumAngles:       3,
	}
}

func resolveGenAPIKey(root, endpoint string) (string, string) {
	if v := strings.TrimSpace(os.Getenv("XAI_API_KEY")); v != "" {
		return v, "XAI_API_KEY"
	}
	if v := strings.TrimSpace(os.Getenv("GROK_API_KEY")); v != "" {
		return v, "GROK_API_KEY"
	}
	if root != "" {
		for _, rel := range []string{filepath.Join("civ", ".xaikey"), ".xaikey"} {
			p := filepath.Join(root, rel)
			if b, err := os.ReadFile(p); err == nil {
				for _, line := range strings.Split(string(b), "\n") {
					line = strings.TrimSpace(line)
					if line != "" && !strings.HasPrefix(line, "#") {
						return line, rel
					}
				}
			}
		}
	}
	if !strings.Contains(strings.ToLower(endpoint), "api.x.ai") {
		if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
			return v, "OPENAI_API_KEY"
		}
	}
	return "", ""
}

func isLocalEndpoint(endpoint string) bool {
	low := strings.ToLower(strings.TrimSpace(endpoint))
	return strings.HasPrefix(low, "http://127.0.0.1") ||
		strings.HasPrefix(low, "http://localhost") ||
		strings.HasPrefix(low, "http://[::1]")
}

// VoiceExample is a recent author edit pair from decisions/*.jsonl used for
// zero-training in-context voice calibration.
type VoiceExample struct {
	Before string
	After  string
}

// RegenRequest is an immutable snapshot of compose session context captured on
// the UI thread before launching background generation.
type RegenRequest struct {
	Chapter      string
	BlockID      string
	ParaPos      int
	Mode         string // "sentence" or "paragraph"
	ScopeLabel   string
	ScopeLo      int
	ScopeHi      int
	TargetText   string
	ParaTexts    []string
	PrevParas    []string
	NextPara     string
	Heading      string
	Background   string
	Locks        []string
	Boosts       []string
	Deweights    []string
	EtymBiasOn   bool
	GoalSummary  string
	Goal         BackwardGoal
	RecentEdits  []VoiceExample
	PrevParaTail *corenlp.Tree
	NextParaHead *corenlp.Tree
	BaseScore    float64
}

// RegenCandidate is one AI-generated, locally scored rewrite option.
type RegenCandidate struct {
	ID            string             `json:"id"`
	Label         string             `json:"label"`
	Text          string             `json:"text"`
	Rationale     string             `json:"rationale,omitempty"`
	OverallScore  float64            `json:"overall_score"`
	ScoreDelta    float64            `json:"score_delta"`
	StyleIssues   []string           `json:"style_issues,omitempty"`
	DiagSummary   string             `json:"diag_summary,omitempty"`
	SentFeedback  *SentenceFeedback  `json:"-"`
	ParaFeedback  *ParagraphFeedback `json:"-"`
	NewSentences  []string           `json:"new_sentences,omitempty"`
	SelfEdited    bool               `json:"self_edited"`
}

// RegenResult summarizes a completed regeneration run.
type RegenResult struct {
	Candidates   []RegenCandidate
	Model        string
	Endpoint     string
	ToolRounds   int
	ToolCalls    int
	SelfEdited   bool
	InputTokens  int
	CachedTokens int
	OutputTokens int
	ResponseID   string
	Elapsed      time.Duration
}

// RegenProgress reports intermediate status during a multi-step generation run.
type RegenProgress struct {
	Message    string
	ToolRounds int
	ToolCalls  int
}

// CheckHouseStyle checks candidate prose against civ/notes/06_editing_guide.md
// house rules, active de-weighted words, and locked phrases.
func CheckHouseStyle(text string, req RegenRequest) (issues []string, penalty float64) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return []string{"empty candidate"}, 100
	}
	low := strings.ToLower(trimmed)

	// Typography rules: no em-dash, no double-hyphen dash, no exclamation mark.
	if strings.Contains(trimmed, "—") || strings.Contains(trimmed, "--") {
		issues = append(issues, "house style: contains em-dash (replace with colon, semicolon, comma, or period)")
		penalty += 8
	}
	if strings.Contains(trimmed, "!") {
		issues = append(issues, "house style: contains exclamation mark (use calm declarative punctuation)")
		penalty += 6
	}

	// Rule 3: colloquial pleonasms.
	for _, bad := range []string{"exact same", "every single"} {
		if strings.Contains(low, bad) {
			issues = append(issues, fmt.Sprintf("Rule 3: avoid %q", bad))
			penalty += 5
		}
	}

	// Rule 6: hyperbolic scope tag.
	if containsWholePhrase(low, "on earth") && !strings.Contains(low, "earth's surface") {
		issues = append(issues, `Rule 6: avoid hyperbolic "on earth"`)
		penalty += 4
	}

	// Rule 8: rhetorical question + fragment ("? Because" / "? No." / "? Never.").
	for _, bad := range []string{"? because", "? no.", "? never."} {
		if strings.Contains(low, bad) {
			issues = append(issues, fmt.Sprintf("Rule 8: avoid question-fragment transition (%q)", bad))
			penalty += 7
		}
	}

	// Rule 5: imperative reader-directing openers at sentence starts.
	sents := SplitSentences(trimmed)
	impOpeners := []string{
		"look at ", "look closely ", "look back ", "notice how ", "notice that ",
		"notice what ", "watch what ", "observe how ", "observe that ",
		"examine ", "consider ", "imagine ", "picture ", "step back ",
	}
	for i, s := range sents {
		sl := strings.ToLower(strings.TrimSpace(s))
		for _, op := range impOpeners {
			if strings.HasPrefix(sl, op) {
				issues = append(issues, fmt.Sprintf("Rule 5 (S%d): imperative reader-directing opener %q", i+1, strings.TrimSpace(op)))
				penalty += 5
				break
			}
		}
	}

	// Modern AI/HR/academic clichés + Rule 2/7 figurative terms.
	cliches := []string{
		"navigate", "foster", "nuanced", "landscape", "individuals", "moreover",
		"furthermore", "essentially", "ultimately", "framework", "paradigm",
		"delve", "tapestry", "holistic", "inclusive", "diverse", "systemic",
		"stakeholders", "leverage", "utilize", "implement", "facilitate",
		"underscores", "interconnected", "multifaceted", "equitable",
		"real-world", "load-bearing", "skin in the game", "blind spot",
	}
	var hitCliches []string
	for _, cl := range cliches {
		if containsWholePhrase(low, cl) {
			hitCliches = append(hitCliches, cl)
		}
	}
	if len(hitCliches) > 0 {
		issues = append(issues, "modern cliché/register drift: "+strings.Join(hitCliches, ", "))
		penalty += math.Min(16, float64(len(hitCliches))*4.5)
	}

	// Active de-weighted words/phrases from compose weights.
	var hitDeweights []string
	for _, dw := range req.Deweights {
		dwl := strings.ToLower(strings.TrimSpace(dw))
		if dwl != "" && containsWholePhrase(low, dwl) {
			hitDeweights = append(hitDeweights, dw)
		}
	}
	if len(hitDeweights) > 0 {
		issues = append(issues, "uses author de-weighted term(s): "+strings.Join(hitDeweights, ", "))
		penalty += math.Min(12, float64(len(hitDeweights))*4.0)
	}

	// Verify locked phrases that appeared in original target text are preserved.
	origLow := strings.ToLower(req.TargetText)
	for _, lk := range req.Locks {
		lkl := strings.ToLower(strings.TrimSpace(lk))
		if lkl != "" && containsWholePhrase(origLow, lkl) && !containsWholePhrase(low, lkl) {
			issues = append(issues, fmt.Sprintf("missing locked set phrase %q", lk))
			penalty += 10
		}
	}

	if penalty > 45 {
		penalty = 45
	}
	return issues, penalty
}

func containsWholePhrase(lowText, lowPhrase string) bool {
	if lowPhrase == "" || lowText == "" {
		return false
	}
	start := 0
	for start < len(lowText) {
		idx := strings.Index(lowText[start:], lowPhrase)
		if idx < 0 {
			return false
		}
		abs := start + idx
		end := abs + len(lowPhrase)
		leftOK := abs == 0 || !isWordCharByte(lowText[abs-1])
		rightOK := end == len(lowText) || !isWordCharByte(lowText[end])
		if leftOK && rightOK {
			return true
		}
		start = abs + 1
	}
	return false
}

// sentenceOverallScore collapses a 5-dimension SentenceFeedback into a single 0..100 score.
func sentenceOverallScore(fb SentenceFeedback) float64 {
	v := 0.20*fb.Spelling.Value +
		0.20*fb.Grammar.Value +
		0.25*fb.Linear.Value +
		0.15*fb.Ngram.Value +
		0.20*fb.Structure.Value
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// ScoreRegenCandidate evaluates one AI-generated candidate using compose's exact
// local sentence or paragraph evaluators plus house-style checks.
func (e *Engine) ScoreRegenCandidate(req RegenRequest, id, label, text, rationale string, selfEdited bool) RegenCandidate {
	cleanText := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	styleIssues, stylePen := CheckHouseStyle(cleanText, req)
	cand := RegenCandidate{
		ID:          id,
		Label:       strings.TrimSpace(label),
		Text:        cleanText,
		Rationale:   strings.TrimSpace(rationale),
		StyleIssues: styleIssues,
		SelfEdited:  selfEdited,
	}
	if cand.Label == "" {
		cand.Label = "Option " + id
	}

	if req.Mode == "sentence" {
		var prevTree, prev2Tree, nextTree *corenlp.Tree
		if req.ScopeLo > 0 && req.ScopeLo-1 < len(req.ParaTexts) {
			prevTree = e.ParseSentenceFast(req.ParaTexts[req.ScopeLo-1])
		}
		if req.ScopeLo > 1 && req.ScopeLo-2 < len(req.ParaTexts) {
			prev2Tree = e.ParseSentenceFast(req.ParaTexts[req.ScopeLo-2])
		}
		if req.ScopeLo+1 < len(req.ParaTexts) {
			nextTree = e.ParseSentenceFast(req.ParaTexts[req.ScopeLo+1])
		}
		fb := e.EvaluateFeedback(cleanText, nil, prevTree, prev2Tree, nextTree, req.Goal, true)
		cand.SentFeedback = &fb
		overall := sentenceOverallScore(fb) - stylePen
		if overall < 0 {
			overall = 0
		}
		cand.OverallScore = math.Round(overall*10) / 10
		cand.ScoreDelta = math.Round((cand.OverallScore-req.BaseScore)*10) / 10
		cand.DiagSummary = fmt.Sprintf("Spell %.0f · Gram %.0f · Lin %.0f · Ng %.0f · Struct %.0f",
			fb.Spelling.Value, fb.Grammar.Value, fb.Linear.Value, fb.Ngram.Value, fb.Structure.Value)
		return cand
	}

	// Paragraph mode (single sentence, contiguous range, or full paragraph).
	newSpan := SplitSentences(cleanText)
	if len(newSpan) == 0 && cleanText != "" {
		newSpan = []string{cleanText}
	}
	lo, hi := req.ScopeLo, req.ScopeHi
	if len(req.ParaTexts) == 0 {
		cand.NewSentences = newSpan
	} else {
		if lo < 0 || hi < lo || hi >= len(req.ParaTexts) {
			lo, hi = 0, len(req.ParaTexts)-1
		}
		cand.NewSentences = replaceSpan(req.ParaTexts, lo, hi, newSpan)
	}
	pf := e.EvaluateParagraph(nil, cand.NewSentences, nil, nil, req.PrevParaTail, req.NextParaHead, true)
	cand.ParaFeedback = &pf
	overall := pf.OverallScore - stylePen
	if overall < 0 {
		overall = 0
	}
	cand.OverallScore = math.Round(overall*10) / 10
	cand.ScoreDelta = math.Round((cand.OverallScore-req.BaseScore)*10) / 10
	cand.DiagSummary = fmt.Sprintf("Flow %.0f · Rhy %.0f · Eco %.0f · Grd %.0f · Mech %.0f (%d sents, %dw)",
		pf.Flow.Value, pf.Rhythm.Value, pf.Economy.Value, pf.Grounding.Value, pf.Mechanics.Value, len(pf.Texts), pf.TotalWords)
	return cand
}

type toolScoreItem struct {
	Label       string   `json:"label"`
	Overall     float64  `json:"overall"`
	Delta       float64  `json:"delta_vs_current"`
	Scores      string   `json:"scores"`
	Issues      []string `json:"issues"`
	SentenceLog []string `json:"sentences,omitempty"`
}

func formatToolScoreReport(cands []RegenCandidate) string {
	out := make([]toolScoreItem, 0, len(cands))
	for _, c := range cands {
		var issues []string
		issues = append(issues, c.StyleIssues...)
		var sentLog []string
		if c.SentFeedback != nil {
			fb := c.SentFeedback
			issues = append(issues, fb.Spelling.Notes...)
			issues = append(issues, fb.Grammar.Notes...)
			issues = append(issues, fb.Linear.Notes...)
			issues = append(issues, fb.Ngram.Notes...)
			issues = append(issues, fb.Structure.Notes...)
		}
		if c.ParaFeedback != nil {
			pf := c.ParaFeedback
			issues = append(issues, pf.MechanicsNotes...)
			for _, ec := range pf.Echoes {
				var locs []string
				for _, si := range ec.SentIdxs {
					locs = append(locs, fmt.Sprintf("S%d", si+1))
				}
				issues = append(issues, fmt.Sprintf("echo %q ×%d (%s)", ec.Lemma, ec.Count, strings.Join(locs, ",")))
			}
			for _, lnk := range pf.Links {
				if lnk.Weak || lnk.TreadWater {
					issues = append(issues, fmt.Sprintf("seam S%d→S%d: %s", lnk.FromIdx+1, lnk.ToIdx+1, lnk.Note))
				}
			}
			if pf.PrevNote != "" && pf.PrevHandoff < 0.08 {
				issues = append(issues, "weak transition from previous paragraph: "+pf.PrevNote)
			}
			for _, n := range pf.Rhythm.Notes {
				issues = append(issues, "rhythm: "+n)
			}
			for _, n := range pf.Grounding.Notes {
				issues = append(issues, "grounding: "+n)
			}
			for _, ss := range pf.Sentences {
				endLbl := "stressed-end"
				if !ss.EndStress && ss.Words >= 4 {
					endLbl = "soft-end"
				}
				sentLog = append(sentLog, fmt.Sprintf("S%d (%dw, Lin %.0f, %s, %s): %s",
					ss.Index+1, ss.Words, ss.LinearScore, ss.Spine, endLbl, truncUI(ss.Text, 80)))
			}
		}
		if len(issues) == 0 {
			issues = []string{"none (clean)"}
		}
		out = append(out, toolScoreItem{
			Label:       c.Label,
			Overall:     c.OverallScore,
			Delta:       c.ScoreDelta,
			Scores:      c.DiagSummary,
			Issues:      issues,
			SentenceLog: sentLog,
		})
	}
	b, _ := json.Marshal(map[string]any{
		"results": out,
		"guidance": "Revise candidates to fix genuine mechanical, seam, echo, and house-style flaws while preserving clear human thought and the author's intent. Do not make prose robotic just to chase points.",
	})
	return string(b)
}

// buildSystemInstructions returns the static house-style and tool-use prompt
// kept identical across requests in a chapter to maximize xAI Prompt Caching hits.
func buildSystemInstructions(numAngles int, selfEdit bool) string {
	if numAngles <= 0 {
		numAngles = 3
	}
	var sb strings.Builder
	sb.WriteString(`You are a senior book editor working on a serious analytical treatise on civilization, reality, human nature, and institutions.

HOUSE STYLE & CONSTRAINTS (STRICT):
1. Register: Calm, plain, concrete 1860s–1950s analytical and engineering prose. Direct declarative statements; zero journalistic slang, zero academic/HR/AI clichés (avoid: navigate, foster, nuanced, landscape, individuals, framework, paradigm, holistic, inclusive, diverse, systemic, leverage, utilize, implement, facilitate, underscores, interconnected, multifaceted, equitable, real-world, load-bearing).
2. Literal dictionary meanings only: use concrete physical examples explicitly as literal illustrations, never cute figurative slang.
3. Punctuation: NEVER use em-dashes (—) or double hyphens (--). NEVER use exclamation marks (!). Use colons, semicolons, commas, or periods.
4. No imperative reader-directing openers (never open with "Look at...", "Notice...", "Consider...", "Imagine...", "Picture...").
5. No rhetorical question-fragment transitions ("Why? Because...", "...? No."). Complete questions are fine when natural and followed by complete sentences.
6. Rule 10 Linear Sentences:
   - Put the subject and main verb early.
   - One clear claim per sentence; avoid nested subordinate clauses and heavy prepositional chains.
   - Start from what the reader already has (given) and land on the new point (new) with a stressed ending word.
   - Avoid close repetition (echoes) of content words across adjacent sentences unless intentional parallel structure.
7. Respect intellectual seriousness: take religious and philosophical claims at their word without ideological hedging, lecturing, or diluting mutually incompatible views.
8. Preserve any locked set phrases verbatim if they appear in the target span. Favor plain Anglo-Saxon and Greek words over heavy Latinate abstractions when equally exact.
`)
	if selfEdit {
		sb.WriteString(fmt.Sprintf(`
WORKFLOW WITH score_prose TOOL:
- Draft %d genuinely distinct structural angles for the target span that satisfy the author's Background/Intent note and flow naturally from the preceding paragraph.
- Call the score_prose tool with your draft candidates to receive exact local scores (Spelling, Grammar, Rule 10 Linear, 1850-1950 N-gram period fit, Cadence/Structure, Paragraph Flow/Rhythm/Economy/Grounding/Mechanics, echoes, seams, and house-style flags).
- Review the returned diagnostics and self-edit your candidates to fix genuine mechanical, echo, seam, and house-style defects without flattening the argument or making the prose stiff.
- After self-editing (at most 1–2 tool checks), return your final %d candidates as STRICT JSON (no markdown fences, no commentary outside JSON):
{"candidates":[{"label":"short 2-4 word angle","rationale":"one short sentence on why this angle works","text":"exact replacement prose for the target span"}]}
`, numAngles, numAngles))
	} else {
		sb.WriteString(fmt.Sprintf(`
OUTPUT FORMAT:
Return %d genuinely distinct structural angles for the target span as STRICT JSON (no markdown fences, no commentary outside JSON):
{"candidates":[{"label":"short 2-4 word angle","rationale":"one short sentence on why this angle works","text":"exact replacement prose for the target span"}]}
`, numAngles))
	}
	return sb.String()
}

func buildUserPrompt(req RegenRequest, numAngles int) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("CHAPTER: %s", req.Chapter))
	if req.Heading != "" {
		sb.WriteString(fmt.Sprintf(" | SECTION: %s", req.Heading))
	}
	sb.WriteString(fmt.Sprintf("\nTARGET SCOPE: P%d · %s (%s mode)\n", req.ParaPos+1, req.ScopeLabel, req.Mode))

	if len(req.RecentEdits) > 0 {
		sb.WriteString("\nAUTHOR VOICE CALIBRATION (recent accepted edits in this chapter — match this plainness and cadence):\n")
		for _, ex := range req.RecentEdits {
			sb.WriteString(fmt.Sprintf("- Before: %s\n  After:  %s\n", ex.Before, ex.After))
		}
	}

	if len(req.PrevParas) > 0 {
		sb.WriteString("\nPRECEDING PARAGRAPH(S) (already edited by author — maintain continuity and handoff):\n")
		for i, p := range req.PrevParas {
			sb.WriteString(fmt.Sprintf("[Prev -%d] %s\n", len(req.PrevParas)-i, p))
		}
	}

	if len(req.ParaTexts) > 0 {
		sb.WriteString("\nCURRENT PARAGRAPH (the span inside <<TARGET>>...<</TARGET>> is what your replacement text will replace):\n")
		lo, hi := req.ScopeLo, req.ScopeHi
		if lo < 0 || hi < lo || hi >= len(req.ParaTexts) {
			lo, hi = 0, len(req.ParaTexts)-1
		}
		var parts []string
		if lo > 0 {
			parts = append(parts, strings.Join(req.ParaTexts[:lo], " "))
		}
		parts = append(parts, "<<TARGET>>"+strings.Join(req.ParaTexts[lo:hi+1], " ")+"<</TARGET>>")
		if hi+1 < len(req.ParaTexts) {
			parts = append(parts, strings.Join(req.ParaTexts[hi+1:], " "))
		}
		sb.WriteString(strings.Join(parts, " ") + "\n")
	}

	if req.NextPara != "" {
		sb.WriteString("\nFOLLOWING PARAGRAPH / HEADING:\n" + req.NextPara + "\n")
	}

	if req.GoalSummary != "" {
		sb.WriteString("\nBACKWARD-PASS GOAL: " + req.GoalSummary + "\n")
	}
	if len(req.Locks) > 0 {
		sb.WriteString("LOCKED PHRASES (keep verbatim if used): " + strings.Join(req.Locks, ", ") + "\n")
	}
	if len(req.Boosts) > 0 {
		sb.WriteString("AUTHOR BOOSTED TERMS: " + strings.Join(req.Boosts, ", ") + "\n")
	}
	if len(req.Deweights) > 0 {
		sb.WriteString("AUTHOR DE-WEIGHTED TERMS (avoid): " + strings.Join(req.Deweights, ", ") + "\n")
	}

	sb.WriteString("\nCURRENT TARGET TEXT:\n" + req.TargetText + "\n")
	if strings.TrimSpace(req.Background) != "" {
		sb.WriteString("\nAUTHOR BACKGROUND / INTENT FOR REGENERATION:\n" + strings.TrimSpace(req.Background) + "\n")
	} else {
		sb.WriteString("\nAUTHOR INTENT: Tighten and clarify the target span while preserving its exact logical claims and fitting smoothly into the paragraph.\n")
	}
	sb.WriteString(fmt.Sprintf("\nProvide %d distinct replacement options for ONLY the <<TARGET>> span (do not repeat surrounding sentences outside <<TARGET>>).", numAngles))
	return sb.String()
}

func scoreProseToolSchemaResponses() map[string]any {
	return map[string]any{
		"type":        "function",
		"name":        "score_prose",
		"description": "Score 1 to 4 candidate rewrites for the target span using compose's local Spelling, Grammar, Rule 10 Linear, 1850-1950 N-gram, Cadence, Paragraph Seam/Echo, and House Style analyzers. Returns exact scores and concrete per-sentence diagnostics so you can self-edit before presenting final options.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"candidates": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"label": map[string]any{
								"type":        "string",
								"description": "Short 2-4 word angle label",
							},
							"text": map[string]any{
								"type":        "string",
								"description": "Complete replacement prose for the target span only",
							},
						},
						"required": []string{"label", "text"},
					},
				},
			},
			"required": []string{"candidates"},
		},
	}
}

func scoreProseToolSchemaChat() map[string]any {
	r := scoreProseToolSchemaResponses()
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        r["name"],
			"description": r["description"],
			"parameters":  r["parameters"],
		},
	}
}

// RunRegeneration executes guided regeneration against the configured API
// (xAI Responses API by default, or Chat Completions if Endpoint ends with
// /chat/completions), exposes score_prose as a local tool for self-editing,
// and returns candidates scored and ranked by compose's local engine.
func (e *Engine) RunRegeneration(
	ctx context.Context,
	cfg GenConfig,
	req RegenRequest,
	onProgress func(RegenProgress),
) (*RegenResult, error) {
	t0 := time.Now()
	if strings.TrimSpace(cfg.Endpoint) == "" {
		cfg.Endpoint = defaultGrokEndpoint
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = defaultGrokModel
	}
	if cfg.NumAngles <= 0 {
		cfg.NumAngles = 3
	}
	if cfg.MaxRounds <= 0 {
		cfg.MaxRounds = 2
	}
	if cfg.APIKey == "" && !isLocalEndpoint(cfg.Endpoint) {
		return nil, errors.New("no Grok API key found: set XAI_API_KEY (or put key in civ/.xaikey)")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 240 * time.Second}
	}

	emit := func(msg string, rounds, calls int) {
		if onProgress != nil {
			onProgress(RegenProgress{Message: msg, ToolRounds: rounds, ToolCalls: calls})
		}
	}

	if strings.HasSuffix(strings.TrimRight(cfg.Endpoint, "/"), "/chat/completions") {
		return e.runRegenChatCompletions(ctx, client, cfg, req, emit, t0)
	}
	return e.runRegenResponsesAPI(ctx, client, cfg, req, emit, t0)
}

// --- xAI / OpenAI Responses API (/v1/responses) ---

type responsesAPIResp struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
	OutputText string              `json:"output_text,omitempty"`
	Output     []responsesOutItem  `json:"output"`
	Usage      *responsesAPIUsage  `json:"usage,omitempty"`
}

type responsesOutItem struct {
	Type      string `json:"type"` // "message", "function_call", "reasoning"
	ID        string `json:"id,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Role      string `json:"role,omitempty"`
	Content   []struct {
		Type string `json:"type"` // "output_text", "text"
		Text string `json:"text"`
	} `json:"content,omitempty"`
}

type responsesAPIUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details,omitempty"`
}

func (r *responsesAPIResp) extractText() string {
	if strings.TrimSpace(r.OutputText) != "" {
		return r.OutputText
	}
	var parts []string
	for _, item := range r.Output {
		if item.Type == "message" {
			for _, c := range item.Content {
				if strings.TrimSpace(c.Text) != "" {
					parts = append(parts, c.Text)
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

func (e *Engine) runRegenResponsesAPI(
	ctx context.Context,
	client *http.Client,
	cfg GenConfig,
	req RegenRequest,
	emit func(string, int, int),
	t0 time.Time,
) (*RegenResult, error) {
	instructions := buildSystemInstructions(cfg.NumAngles, cfg.SelfEdit)
	userPrompt := buildUserPrompt(req, cfg.NumAngles)
	cacheKey := "civ-compose-" + req.Chapter

	res := &RegenResult{
		Model:    cfg.Model,
		Endpoint: cfg.Endpoint,
	}

	callAPI := func(payload map[string]any) (*responsesAPIResp, error) {
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if cfg.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}
		httpReq.Header.Set("x-grok-conv-id", cacheKey)

		httpResp, err := client.Do(httpReq)
		if err != nil {
			return nil, err
		}
		defer httpResp.Body.Close()
		raw, err := io.ReadAll(httpResp.Body)
		if err != nil {
			return nil, err
		}
		if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
			return nil, fmt.Errorf("API %d: %s", httpResp.StatusCode, truncUI(strings.TrimSpace(string(raw)), 280))
		}
		var parsed responsesAPIResp
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("decode responses API JSON: %w", err)
		}
		if parsed.Error != nil && parsed.Error.Message != "" {
			return nil, fmt.Errorf("API error: %s", parsed.Error.Message)
		}
		if parsed.Usage != nil {
			res.InputTokens += parsed.Usage.InputTokens
			res.OutputTokens += parsed.Usage.OutputTokens
			if parsed.Usage.InputTokensDetails != nil {
				res.CachedTokens += parsed.Usage.InputTokensDetails.CachedTokens
			}
		}
		if parsed.ID != "" {
			res.ResponseID = parsed.ID
		}
		return &parsed, nil
	}

	addReasoning := func(p map[string]any) {
		eff := strings.TrimSpace(cfg.ReasoningEffort)
		if eff != "" && !strings.Contains(strings.ToLower(cfg.Model), "non-reasoning") && strings.Contains(strings.ToLower(cfg.Endpoint), "api.x.ai") {
			p["reasoning"] = map[string]any{"effort": eff}
		}
	}

	payload := map[string]any{
		"model":            cfg.Model,
		"instructions":     instructions,
		"input":            []map[string]any{{"role": "user", "content": userPrompt}},
		"prompt_cache_key": cacheKey,
		"store":            true,
	}
	addReasoning(payload)
	if cfg.SelfEdit {
		payload["tools"] = []map[string]any{scoreProseToolSchemaResponses()}
		payload["tool_choice"] = "auto"
	}

	emit(fmt.Sprintf("Calling %s (drafting %d angles)…", cfg.Model, cfg.NumAngles), 0, 0)
	resp, err := callAPI(payload)
	if err != nil {
		return nil, err
	}

	var lastToolScored []RegenCandidate
	usedTool := false

	// Native tool-calling loop via previous_response_id.
	for round := 0; cfg.SelfEdit && round < cfg.MaxRounds; round++ {
		var fnCalls []responsesOutItem
		for _, item := range resp.Output {
			if item.Type == "function_call" {
				fnCalls = append(fnCalls, item)
			}
		}
		if len(fnCalls) == 0 {
			break
		}
		usedTool = true
		res.ToolRounds++

		var outputs []map[string]any
		bestScore := 0.0
		for _, fc := range fnCalls {
			res.ToolCalls++
			outJSON, scored := e.executeScoreProseTool(req, fc.Name, fc.Arguments)
			if len(scored) > 0 {
				lastToolScored = scored
				for _, sc := range scored {
					if sc.OverallScore > bestScore {
						bestScore = sc.OverallScore
					}
				}
			}
			outputs = append(outputs, map[string]any{
				"type":    "function_call_output",
				"call_id": fc.CallID,
				"output":  outJSON,
			})
		}

		emit(fmt.Sprintf("Round %d scored locally (best %.0f/100) — %s self-editing…", res.ToolRounds, bestScore, cfg.Model), res.ToolRounds, res.ToolCalls)

		nextPayload := map[string]any{
			"model":                cfg.Model,
			"previous_response_id": resp.ID,
			"input":                outputs,
			"prompt_cache_key":     cacheKey,
			"store":                true,
		}
		addReasoning(nextPayload)
		if round+1 < cfg.MaxRounds {
			nextPayload["tools"] = []map[string]any{scoreProseToolSchemaResponses()}
			nextPayload["tool_choice"] = "auto"
		} else {
			nextPayload["tools"] = []map[string]any{scoreProseToolSchemaResponses()}
			nextPayload["tool_choice"] = "none"
		}
		resp, err = callAPI(nextPayload)
		if err != nil {
			return nil, err
		}
	}

	finalRaw := resp.extractText()
	parsedRaw := parseRawCandidates(finalRaw)

	// Automatic 1-pass critique fallback if SelfEdit is ON, model skipped tool calling,
	// and initial candidates have genuine mechanical/style issues.
	if cfg.SelfEdit && !usedTool && len(parsedRaw) > 0 && resp.ID != "" {
		initialScored := e.scoreAllRawCandidates(req, parsedRaw, false)
		if needsSelfEditCritique(initialScored) {
			res.ToolRounds++
			report := formatToolScoreReport(initialScored)
			emit(fmt.Sprintf("Initial draft scored locally (best %.0f/100) — requesting 1 self-edit pass…", initialScored[0].OverallScore), res.ToolRounds, res.ToolCalls)
			critiquePayload := map[string]any{
				"model":                cfg.Model,
				"previous_response_id": resp.ID,
				"input": []map[string]any{{
					"role": "user",
					"content": "Here are compose's deterministic scores and diagnostics on your draft candidates:\n" +
						report +
						fmt.Sprintf("\nRevise the %d candidates once to fix the flagged mechanical, seam, echo, and house-style issues while keeping the meaning and natural rhythm intact. Return ONLY strict JSON: {\"candidates\":[{\"label\":\"...\",\"rationale\":\"...\",\"text\":\"...\"}]}", cfg.NumAngles),
				}},
				"prompt_cache_key": cacheKey,
				"store":            true,
			}
			addReasoning(critiquePayload)
			if editedResp, editErr := callAPI(critiquePayload); editErr == nil {
				if editedRaw := parseRawCandidates(editedResp.extractText()); len(editedRaw) > 0 {
					parsedRaw = editedRaw
					usedTool = true
				}
			}
		}
	}

	cands := e.scoreAllRawCandidates(req, parsedRaw, usedTool)
	if len(cands) == 0 && len(lastToolScored) > 0 {
		cands = lastToolScored
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("model returned no parseable candidates (raw: %s)", truncUI(strings.TrimSpace(finalRaw), 180))
	}

	res.Candidates = cands
	res.SelfEdited = usedTool
	res.Elapsed = time.Since(t0)
	return res, nil
}

// --- OpenAI-compatible Chat Completions fallback (/v1/chat/completions) ---

type chatCompResp struct {
	Choices []struct {
		Message struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details,omitempty"`
	} `json:"usage,omitempty"`
}

func (e *Engine) runRegenChatCompletions(
	ctx context.Context,
	client *http.Client,
	cfg GenConfig,
	req RegenRequest,
	emit func(string, int, int),
	t0 time.Time,
) (*RegenResult, error) {
	instructions := buildSystemInstructions(cfg.NumAngles, cfg.SelfEdit)
	userPrompt := buildUserPrompt(req, cfg.NumAngles)

	res := &RegenResult{
		Model:    cfg.Model,
		Endpoint: cfg.Endpoint,
	}
	messages := []map[string]any{
		{"role": "system", "content": instructions},
		{"role": "user", "content": userPrompt},
	}

	callChat := func(allowTools bool) (*chatCompResp, error) {
		payload := map[string]any{
			"model":    cfg.Model,
			"messages": messages,
		}
		if allowTools {
			payload["tools"] = []map[string]any{scoreProseToolSchemaChat()}
			payload["tool_choice"] = "auto"
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if cfg.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}
		httpResp, err := client.Do(httpReq)
		if err != nil {
			return nil, err
		}
		defer httpResp.Body.Close()
		raw, err := io.ReadAll(httpResp.Body)
		if err != nil {
			return nil, err
		}
		if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
			return nil, fmt.Errorf("API %d: %s", httpResp.StatusCode, truncUI(strings.TrimSpace(string(raw)), 280))
		}
		var parsed chatCompResp
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("decode chat completions JSON: %w", err)
		}
		if parsed.Usage != nil {
			res.InputTokens += parsed.Usage.PromptTokens
			res.OutputTokens += parsed.Usage.CompletionTokens
			if parsed.Usage.PromptTokensDetails != nil {
				res.CachedTokens += parsed.Usage.PromptTokensDetails.CachedTokens
			}
		}
		return &parsed, nil
	}

	emit(fmt.Sprintf("Calling %s (drafting %d angles)…", cfg.Model, cfg.NumAngles), 0, 0)
	resp, err := callChat(cfg.SelfEdit)
	if err != nil {
		return nil, err
	}
	if len(resp.Choices) == 0 {
		return nil, errors.New("API returned zero choices")
	}

	usedTool := false
	var lastToolScored []RegenCandidate

	for round := 0; cfg.SelfEdit && round < cfg.MaxRounds; round++ {
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			break
		}
		usedTool = true
		res.ToolRounds++
		messages = append(messages, map[string]any{
			"role":       "assistant",
			"content":    msg.Content,
			"tool_calls": msg.ToolCalls,
		})
		bestScore := 0.0
		for _, tc := range msg.ToolCalls {
			res.ToolCalls++
			outJSON, scored := e.executeScoreProseTool(req, tc.Function.Name, tc.Function.Arguments)
			if len(scored) > 0 {
				lastToolScored = scored
				for _, sc := range scored {
					if sc.OverallScore > bestScore {
						bestScore = sc.OverallScore
					}
				}
			}
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      outJSON,
			})
		}
		emit(fmt.Sprintf("Round %d scored locally (best %.0f/100) — %s self-editing…", res.ToolRounds, bestScore, cfg.Model), res.ToolRounds, res.ToolCalls)
		resp, err = callChat(round+1 < cfg.MaxRounds)
		if err != nil {
			return nil, err
		}
		if len(resp.Choices) == 0 {
			break
		}
	}

	finalRaw := ""
	if len(resp.Choices) > 0 {
		finalRaw = resp.Choices[0].Message.Content
	}
	parsedRaw := parseRawCandidates(finalRaw)
	if cfg.SelfEdit && !usedTool && len(parsedRaw) > 0 {
		initialScored := e.scoreAllRawCandidates(req, parsedRaw, false)
		if needsSelfEditCritique(initialScored) {
			res.ToolRounds++
			messages = append(messages,
				map[string]any{"role": "assistant", "content": finalRaw},
				map[string]any{
					"role": "user",
					"content": "Here are compose's local scores and diagnostics on your draft candidates:\n" +
						formatToolScoreReport(initialScored) +
						fmt.Sprintf("\nRevise the %d candidates once to fix genuine mechanical, seam, echo, and house-style defects. Return ONLY strict JSON: {\"candidates\":[{\"label\":\"...\",\"rationale\":\"...\",\"text\":\"...\"}]}", cfg.NumAngles),
				},
			)
			emit(fmt.Sprintf("Initial draft scored locally (best %.0f/100) — requesting 1 self-edit pass…", initialScored[0].OverallScore), res.ToolRounds, res.ToolCalls)
			if editedResp, editErr := callChat(false); editErr == nil && len(editedResp.Choices) > 0 {
				if editedRaw := parseRawCandidates(editedResp.Choices[0].Message.Content); len(editedRaw) > 0 {
					parsedRaw = editedRaw
					usedTool = true
				}
			}
		}
	}

	cands := e.scoreAllRawCandidates(req, parsedRaw, usedTool)
	if len(cands) == 0 && len(lastToolScored) > 0 {
		cands = lastToolScored
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("model returned no parseable candidates (raw: %s)", truncUI(strings.TrimSpace(finalRaw), 180))
	}
	res.Candidates = cands
	res.SelfEdited = usedTool
	res.Elapsed = time.Since(t0)
	return res, nil
}

type rawCandidate struct {
	Label     string `json:"label"`
	Rationale string `json:"rationale"`
	Text      string `json:"text"`
}

func (e *Engine) executeScoreProseTool(req RegenRequest, name, argsJSON string) (string, []RegenCandidate) {
	if name != "score_prose" {
		return fmt.Sprintf(`{"error":"unknown tool %q"}`, name), nil
	}
	var payload struct {
		Candidates []rawCandidate `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &payload); err != nil || len(payload.Candidates) == 0 {
		// Try single-candidate fallback if model passed {"text":"..."}.
		var single rawCandidate
		if err2 := json.Unmarshal([]byte(argsJSON), &single); err2 == nil && strings.TrimSpace(single.Text) != "" {
			payload.Candidates = []rawCandidate{single}
		} else {
			return `{"error":"invalid arguments: expected {\"candidates\":[{\"label\":\"...\",\"text\":\"...\"}]}"}`, nil
		}
	}
	scored := e.scoreAllRawCandidates(req, payload.Candidates, false)
	return formatToolScoreReport(scored), scored
}

func (e *Engine) scoreAllRawCandidates(req RegenRequest, raw []rawCandidate, selfEdited bool) []RegenCandidate {
	seen := map[string]bool{}
	out := make([]RegenCandidate, 0, len(raw))
	for _, rc := range raw {
		clean := strings.Join(strings.Fields(strings.TrimSpace(rc.Text)), " ")
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		id := fmt.Sprintf("gen_%d", len(out)+1)
		out = append(out, e.ScoreRegenCandidate(req, id, rc.Label, clean, rc.Rationale, selfEdited))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].OverallScore > out[j].OverallScore
	})
	return out
}

func needsSelfEditCritique(cands []RegenCandidate) bool {
	if len(cands) == 0 {
		return false
	}
	if cands[0].OverallScore < 86 {
		return true
	}
	for _, c := range cands {
		if len(c.StyleIssues) > 0 {
			return true
		}
		if c.SentFeedback != nil && (c.SentFeedback.Spelling.Tier == BandLow || c.SentFeedback.Grammar.Tier == BandLow || c.SentFeedback.Linear.Tier == BandLow) {
			return true
		}
		if c.ParaFeedback != nil && (c.ParaFeedback.Mechanics.Tier == BandLow || len(c.ParaFeedback.Echoes) > 0) {
			return true
		}
	}
	return false
}

func parseRawCandidates(raw string) []rawCandidate {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	// Strip markdown code fences if present.
	if idx := strings.Index(s, "```"); idx >= 0 {
		after := s[idx+3:]
		if nl := strings.IndexByte(after, '\n'); nl >= 0 {
			after = after[nl+1:]
		}
		if end := strings.Index(after, "```"); end >= 0 {
			s = strings.TrimSpace(after[:end])
		}
	}

	// Try object {"candidates":[...]}
	if objStart := strings.IndexByte(s, '{'); objStart >= 0 {
		if objEnd := strings.LastIndexByte(s, '}'); objEnd > objStart {
			sub := s[objStart : objEnd+1]
			var wrap struct {
				Candidates []rawCandidate `json:"candidates"`
			}
			if err := json.Unmarshal([]byte(sub), &wrap); err == nil && len(wrap.Candidates) > 0 {
				return wrap.Candidates
			}
			var single rawCandidate
			if err := json.Unmarshal([]byte(sub), &single); err == nil && strings.TrimSpace(single.Text) != "" {
				return []rawCandidate{single}
			}
		}
	}
	// Try bare array [...]
	if arrStart := strings.IndexByte(s, '['); arrStart >= 0 {
		if arrEnd := strings.LastIndexByte(s, ']'); arrEnd > arrStart {
			var arr []rawCandidate
			if err := json.Unmarshal([]byte(s[arrStart:arrEnd+1]), &arr); err == nil && len(arr) > 0 {
				return arr
			}
		}
	}
	// Graceful plain-text fallback: split by double newlines if reasonable prose.
	blocks := strings.Split(s, "\n\n")
	var out []rawCandidate
	for i, blk := range blocks {
		blk = strings.TrimSpace(blk)
		if blk == "" || strings.HasPrefix(blk, "{") || strings.HasPrefix(blk, "[") {
			continue
		}
		out = append(out, rawCandidate{
			Label: fmt.Sprintf("Option %d", i+1),
			Text:  blk,
		})
	}
	return out
}
