package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bankai-tensei/gowaku/gowakutest"
)

func TestCheckHouseStyleCatchesViolations(t *testing.T) {
	req := RegenRequest{
		TargetText: "Civilization keeps every craft working.",
		Locks:      []string{"Civilization"},
		Deweights:  []string{"synthesis"},
	}
	bad := "Consider how individuals navigate this synthesis — it works! Why? Because it is the exact same thing on earth."
	issues, pen := CheckHouseStyle(bad, req)
	if pen <= 0 || len(issues) < 5 {
		t.Fatalf("expected multiple style violations, got pen=%.1f issues=%v", pen, issues)
	}
	joined := strings.Join(issues, " | ")
	for _, want := range []string{"em-dash", "exclamation", "Rule 3", "Rule 5", "Rule 6", "Rule 8", "cliché", "de-weighted", "locked set phrase"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected style issue mentioning %q, got: %s", want, joined)
		}
	}

	clean := "Civilization keeps every craft working across generations."
	cIssues, cPen := CheckHouseStyle(clean, req)
	if len(cIssues) != 0 || cPen != 0 {
		t.Fatalf("expected clean sentence, got pen=%.1f issues=%v", cPen, cIssues)
	}
}

func TestRunRegenerationResponsesAPIToolLoopAndCaching(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\n" +
		"How do we go from that baby to an airplane, a stocked grocery store, and a court of law? The answer rests on common reality.\n\n" +
		"People's beliefs about reality should be taken seriously. Reading each religion as a call to the same divine rejects every exclusive creed.\n"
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
	sess.JumpParagraph(1)
	sess.EnterParagraphMode()
	sess.RegenBgDraft = "Take religions seriously; they contradict one another. Tie back to the airplane and making a will."

	req, err := sess.BuildRegenRequest()
	if err != nil {
		t.Fatalf("BuildRegenRequest: %v", err)
	}
	if len(req.PrevParas) != 1 || !strings.Contains(req.PrevParas[0], "airplane") {
		t.Fatalf("expected preceding paragraph context with airplane, got %+v", req.PrevParas)
	}

	var calls atomic.Int32
	var sawCacheKey, sawPrevRespID, sawToolOutput bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer test-xai-key" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("x-grok-conv-id") != "civ-compose-01_ch01" {
			t.Errorf("unexpected x-grok-conv-id: %q", r.Header.Get("x-grok-conv-id"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if body["prompt_cache_key"] == "civ-compose-01_ch01" {
			sawCacheKey = true
		}

		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// Turn 1: model invokes compose's local score_prose tool on rough drafts.
			args, _ := json.Marshal(map[string]any{
				"candidates": []map[string]string{
					{
						"label": "Rough Draft",
						"text":  "Consider how individuals navigate incompatible religions — without taking reality seriously!",
					},
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_turn_1",
				"output": []map[string]any{
					{
						"type":      "function_call",
						"call_id":   "call_score_1",
						"name":      "score_prose",
						"arguments": string(args),
					},
				},
				"usage": map[string]any{
					"input_tokens":  500,
					"output_tokens": 90,
					"input_tokens_details": map[string]any{
						"cached_tokens": 0,
					},
				},
			})
			return
		}

		// Turn 2: verify previous_response_id and function_call_output carrying real compose diagnostics.
		if body["previous_response_id"] == "resp_turn_1" {
			sawPrevRespID = true
		}
		rawBody, _ := json.Marshal(body)
		if strings.Contains(string(rawBody), "function_call_output") && strings.Contains(string(rawBody), "em-dash") {
			sawToolOutput = true
		}

		finalJSON, _ := json.Marshal(map[string]any{
			"candidates": []map[string]string{
				{
					"label":     "Airplane Test First",
					"rationale": "Opens with the concrete airplane-and-will test before stating the book's scope.",
					"text":      "If you do not take reality seriously, why would you board an airplane without making a will? This book takes religions at their word and accepts that they contradict one another. Rather than dilute them or argue theology, it states the common principles that let people of incompatible views build a society together.",
				},
				{
					"label":     "Tight Declarative",
					"rationale": "Flows directly from common reality into incompatible creeds.",
					"text":      "Taking reality seriously means taking beliefs seriously as well. A person who doubts physical law does not board an airplane without first writing a will. Taken at their word, religions contradict one another, and this book separates the views compatible with a lasting society from those that are not.",
				},
			},
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_turn_2",
			"output": []map[string]any{
				{
					"type": "message",
					"role": "assistant",
					"content": []map[string]any{
						{"type": "output_text", "text": string(finalJSON)},
					},
				},
			},
			"usage": map[string]any{
				"input_tokens":  650,
				"output_tokens": 180,
				"input_tokens_details": map[string]any{
					"cached_tokens": 480,
				},
			},
		})
	}))
	defer srv.Close()

	cfg := GenConfig{
		Endpoint:   srv.URL + "/v1/responses",
		Model:      "grok-4.7",
		APIKey:     "test-xai-key",
		SelfEdit:   true,
		MaxRounds:  2,
		NumAngles:  2,
		HTTPClient: srv.Client(),
	}

	res, err := eng.RunRegeneration(context.Background(), cfg, req, nil)
	if err != nil {
		t.Fatalf("RunRegeneration: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 API turns (tool call + self-edited final), got %d", calls.Load())
	}
	if !sawCacheKey || !sawPrevRespID || !sawToolOutput {
		t.Fatalf("missing expected Responses API features: cacheKey=%v prevRespID=%v toolOut=%v", sawCacheKey, sawPrevRespID, sawToolOutput)
	}
	if !res.SelfEdited || res.ToolRounds != 1 || res.ToolCalls != 1 || res.CachedTokens != 480 {
		t.Fatalf("unexpected regen result metadata: %+v", res)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("expected 2 scored candidates, got %d", len(res.Candidates))
	}
	for _, c := range res.Candidates {
		if c.ParaFeedback == nil || len(c.StyleIssues) != 0 {
			t.Fatalf("expected clean scored paragraph candidate, got %+v", c)
		}
	}
}

func TestRunRegenerationAutoCritiqueFallbackWhenToolSkipped(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\nNothing we build keeps itself.\n"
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
	req, err := sess.BuildRegenRequest()
	if err != nil {
		t.Fatalf("BuildRegenRequest: %v", err)
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// Model skips tool call and returns an em-dash cliché draft.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "resp_skip_1",
				"output_text": `{"candidates":[{"label":"Cliché","text":"Individuals must navigate — nothing keeps itself!"}]}`,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "resp_skip_2",
			"output_text": `{"candidates":[{"label":"Clean","text":"No work of human hands keeps itself."}]}`,
		})
	}))
	defer srv.Close()

	cfg := GenConfig{
		Endpoint:   srv.URL + "/v1/responses",
		Model:      "grok-4.7",
		APIKey:     "test-key",
		SelfEdit:   true,
		MaxRounds:  2,
		NumAngles:  1,
		HTTPClient: srv.Client(),
	}

	res, err := eng.RunRegeneration(context.Background(), cfg, req, nil)
	if err != nil {
		t.Fatalf("RunRegeneration: %v", err)
	}
	if calls.Load() != 2 || !res.SelfEdited {
		t.Fatalf("expected automatic 1-pass critique fallback, calls=%d selfEdited=%v", calls.Load(), res.SelfEdited)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Text != "No work of human hands keeps itself." {
		t.Fatalf("unexpected revised candidate: %+v", res.Candidates)
	}
}

func TestParagraphEditorOnRightPaneAndRegenerateUI(t *testing.T) {
	root := t.TempDir()
	chapDir := filepath.Join(root, "civ", "chapters")
	if err := os.MkdirAll(chapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "# Chapter One\n\n" +
		"How do we go from that baby to an airplane? The answer stands on common reality.\n\n" +
		"Beliefs about reality should be taken seriously. Religions contradict one another.\n"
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
	sess.JumpParagraph(1)
	sess.EnterParagraphMode()

	tt := gowakutest.New(t, composeApp{Session: sess}, gowakutest.Options{Width: 1440, Height: 900})

	// 1. Verify Direct Multi-Sentence Editor sits in the right pane (X > Paragraph Sentences X).
	sentHdr, ok1 := tt.FindFunc(func(n *gowakutest.Node) bool {
		return strings.HasPrefix(n.Label, "Paragraph Sentences")
	})
	edHdr, ok2 := tt.FindFunc(func(n *gowakutest.Node) bool {
		return n.Label == "Direct Multi-Sentence Editor"
	})
	if !ok1 || !ok2 {
		t.Fatalf("missing Paragraph Sentences (%v) or Direct Multi-Sentence Editor (%v):\n%s", ok1, ok2, tt.Dump())
	}
	if edHdr.Rect.X <= sentHdr.Rect.X+400 {
		t.Fatalf("expected Direct Multi-Sentence Editor on the right pane (X > %.0f+400), got editor X=%.1f, sentences X=%.1f",
			sentHdr.Rect.X, edHdr.Rect.X, sentHdr.Rect.X)
	}

	// 2. Open Regenerate tab via button and inject a scored candidate to verify hover, load, and adopt.
	tt.Tap("Regenerate (G)")
	if sess.DetailActive != "regenerate" {
		t.Fatalf("expected DetailActive='regenerate', got %q", sess.DetailActive)
	}
	req, err := sess.BuildRegenRequest()
	if err != nil {
		t.Fatalf("BuildRegenRequest: %v", err)
	}
	cand := eng.ScoreRegenCandidate(req, "gen_1", "Airplane Test",
		"If you do not take reality seriously, why would you board an airplane without making a will? Religions contradict one another, and this book states the principles that let people of different convictions build a society together.",
		"Ties P6 back to P4's airplane.", true)
	sess.ApplyRegenResult(sess.RegenSeq, req, &RegenResult{
		Candidates:   []RegenCandidate{cand},
		Model:        "grok-4.7",
		SelfEdited:   true,
		ToolRounds:   1,
		ToolCalls:    1,
		CachedTokens: 600,
	}, nil)
	// Expand full right pane (⤢) to trigger UI rebuild & give generated cards full height.
	tt.Tap("⤢")

	dump := tt.Dump()
	if !strings.Contains(dump, "Airplane Test") || !strings.Contains(dump, "Adopt") || !strings.Contains(dump, "Load in Editor") {
		t.Fatalf("expected generated candidate card in Regenerate drawer:\n%s", dump)
	}

	// Hover previews live on paragraph gauges.
	sess.HoverRegenCandidate("gen_1")
	if _, tag := sess.ActiveParaFeedback(); tag != "preview" {
		t.Fatalf("expected live hover preview tag='preview', got %q", tag)
	}
	sess.ClearRegenHover()

	// Load in Editor populates the right-side multi-sentence draft box.
	tt.Tap("Load in Editor")
	if !strings.Contains(sess.ParaDraft, "making a will") {
		t.Fatalf("expected ParaDraft to contain candidate text after Load in Editor, got %q", sess.ParaDraft)
	}

	// Adopt commits the candidate directly into the paragraph.
	tt.Tap("Adopt")
	_, afterTexts, _ := sess.ParagraphTexts()
	if !strings.Contains(strings.Join(afterTexts, " "), "making a will") {
		t.Fatalf("expected adopted candidate in paragraph sentences, got %v", afterTexts)
	}
}

func TestLiveGrokSmokeCh01P6(t *testing.T) {
	if os.Getenv("CIV_LIVE_REGEN_SMOKE") != "1" {
		t.Skip("set CIV_LIVE_REGEN_SMOKE=1 to run live Grok API smoke test")
	}
	root := "/home/d/code/po"
	eng, err := NewEngine(root, filepath.Join(root, "civ", "notes", "compose"), false)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	if eng.GenCfg.APIKey == "" {
		t.Fatal("no Grok API key found")
	}
	sess, err := NewSession(eng, "ch01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	sess.JumpParagraph(5) // P6 (0-based index 5)
	sess.EnterParagraphMode()
	sess.RegenBgDraft = "This book takes religion seriously, and taken seriously, religions are mutually incompatible. Rather than dilute them to nothingness or argue with them, we are articulating principles that different views can work together with in society proper to work together and live together, without giving up what you believe. The goal isn't to argue, but to cut through what would be compatible in such a view, and what is not. If you don't take reality seriously, then how can you fly in an airplane without making a will? Why would you do that?"

	req, err := sess.BuildRegenRequest()
	if err != nil {
		t.Fatalf("BuildRegenRequest: %v", err)
	}
	t.Logf("Target: P%d %s | BaseScore=%.1f | PrevParas=%d | VoiceExamples=%d",
		req.ParaPos+1, req.ScopeLabel, req.BaseScore, len(req.PrevParas), len(req.RecentEdits))

	res, err := eng.RunRegeneration(context.Background(), eng.GenCfg, req, func(p RegenProgress) {
		t.Logf("[progress] %s", p.Message)
	})
	if err != nil {
		t.Fatalf("RunRegeneration live: %v", err)
	}
	t.Logf("SUCCESS: model=%s selfEdited=%v rounds=%d toolCalls=%d inTok=%d cachedTok=%d outTok=%d elapsed=%v",
		res.Model, res.SelfEdited, res.ToolRounds, res.ToolCalls, res.InputTokens, res.CachedTokens, res.OutputTokens, res.Elapsed.Round(100*1e6))
	for i, c := range res.Candidates {
		t.Logf("\n--- Option %d: %s (%.1f/100, delta %+.1f) [%s] ---\nStyleIssues: %v\n%s",
			i+1, c.Label, c.OverallScore, c.ScoreDelta, c.DiagSummary, c.StyleIssues, c.Text)
	}
}
