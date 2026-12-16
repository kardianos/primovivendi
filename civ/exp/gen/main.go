package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"po/civ/sys/corenlp"
	"po/civ/sys/embed"
	"po/civ/sys/lexicon"
	"po/civ/sys/ngram"
	"po/civ/sys/parser"
)

type testCase struct {
	Name    string
	Sent    string
	Avoid   []string
	Handoff []string
}

type scoredCand struct {
	Text         string
	Scores       ThreeScore
	GenTokPerSec float64
	WallMs       int64
}

type llamaTimings struct {
	PromptN    int     `json:"prompt_n"`
	PromptMS   float64 `json:"prompt_ms"`
	PromptTPS  float64 `json:"prompt_per_second"`
	PredN      int     `json:"predicted_n"`
	PredMS     float64 `json:"predicted_ms"`
	PredTPS    float64 `json:"predicted_per_second"`
}

type llamaCompResp struct {
	Content string       `json:"content"`
	Timings llamaTimings `json:"timings"`
}

type weightProfile struct {
	Boost    []string `json:"boost"`
	Deweight []string `json:"deweight"`
}

// Few-shot completion prompt for a pure Base model (zero chat template, zero RLHF framing).
// Pairs come from plain, concrete 1850-1950 register prose showing tight sentence rewrites.
const rewriteFewShot = `Original: In ordinary usage, people commonly reserve the word technology for mechanical devices.
Rewritten: Most people call only machines technology.

Original: Leave a well-built house unmaintained for ten winters, and one lifted shingle lets autumn rain rot the roof beam until the ceiling collapses.
Rewritten: Leave a sound house untended for ten winters, and one loose shingle lets autumn rain rot the beam until the roof gives way.

Original: Every specific technology depends upon a deeper, prerequisite method that transmits human life across generations.
Rewritten: Every craft rests on a deeper art that hands life and skill from parent to child.

Original: Nature does not hand us loaves of bread, so human beings must clear fields, forge plows, and mill harvested grain.
Rewritten: Nature gives no loaves of bread; men must clear the field, forge the plow, and mill the grain.

Original: `

var clichéDeweights = []string{
	"navigate", "foster", "nuanced", "landscape", "individuals", "moreover",
	"furthermore", "essentially", "ultimately", "importantly", "crucial",
	"framework", "paradigm", "delve", "tapestry", "holistic", "inclusive",
	"diverse", "systemic", "stakeholders", "leverage", "utilize", "implement",
	"facilitate", "manifest", "embodies", "underscores", "highlights",
	"interconnected", "multifaceted", "equitable", "equally", "regardless",
	"colour", "behaviour", "realise", "favour", "honour", "labour", "centre",
}

func main() {
	rootFlag := flag.String("root", "/home/d/code/po", "repo root containing ext-ref/ and civ/")
	llamaBin := flag.String("llama-server", "/home/d/code/po/civ/build/gen/llama/llama-server", "path to llama-server binary")
	modelPath := flag.String("model", "/home/d/code/po/civ/build/gen/models/SmolLM2-1.7B.Q4_K_M.gguf", "path to GGUF model")
	memCap := flag.String("mem-cap", "6G", "hard systemd cgroup v2 MemoryMax cap for llama-server")
	threads := flag.Int("threads", 8, "CPU threads for llama-server (physical cores recommended)")
	ctxSize := flag.Int("ctx", 2048, "KV context size")
	port := flag.Int("port", 18421, "localhost port for llama-server")
	nCands := flag.Int("n", 6, "candidates per mode per sentence")
	flag.Parse()

	if _, err := os.Stat(*llamaBin); err != nil {
		// Auto-discover llama-server inside civ/build/gen/llama if extracted into a subdirectory.
		found := ""
		_ = filepath.Walk(filepath.Dir(*llamaBin), func(p string, info os.FileInfo, e error) error {
			if e == nil && !info.IsDir() && info.Name() == "llama-server" {
				found = p
			}
			return nil
		})
		if found != "" {
			*llamaBin = found
		} else {
			fmt.Fprintf(os.Stderr, "llama-server not found at %s\n", *llamaBin)
			os.Exit(1)
		}
	}
	if _, err := os.Stat(*modelPath); err != nil {
		fmt.Fprintf(os.Stderr, "model not found at %s\n", *modelPath)
		os.Exit(1)
	}

	tLoad := time.Now()
	fmt.Printf("Loading civ/sys/* engines from %s...\n", *rootFlag)
	pipe, err := parser.Load(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "parser.Load: %v\n", err)
		os.Exit(1)
	}
	lex, err := lexicon.Load(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lexicon.Load: %v\n", err)
		os.Exit(1)
	}
	spell := lexicon.NewSpellChecker(lex)
	ng := ngram.Load(*rootFlag, false)
	emb := embed.Open(*rootFlag)
	fmt.Printf("Loaded civ/sys/* in %v (WordNet=%v BGE=%v)\n", time.Since(tLoad).Round(time.Millisecond), lex.WordNetReady, emb.Ready())

	// Load book-wide weights.json if present.
	var wp weightProfile
	if b, err := os.ReadFile(filepath.Join(*rootFlag, "civ", "notes", "compose", "weights.json")); err == nil {
		_ = json.Unmarshal(b, &wp)
	}

	// Launch llama-server inside a hard cgroup v2 memory cap (MemoryMax + MemorySwapMax=0).
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", *port)
	cmd, err := startCgroupLlama(*llamaBin, *modelPath, *memCap, *threads, *ctxSize, *port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start llama-server: %v\n", err)
		os.Exit(1)
	}
	defer stopServer(cmd)

	tBoot := time.Now()
	if err := waitHealthy(baseURL, 45*time.Second); err != nil {
		fmt.Fprintf(os.Stderr, "llama-server failed health check: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("llama-server ready in %v (model=%s, cgroup MemoryMax=%s, threads=%d)\n",
		time.Since(tBoot).Round(time.Millisecond), filepath.Base(*modelPath), *memCap, *threads)
	printMemStats(cmd.Process.Pid, "after model load")

	// Compile static Layer A per-token logit biases via /tokenize.
	tBias := time.Now()
	baseBias := compileBaseLogitBias(baseURL, wp)
	fmt.Printf("Compiled %d static Layer-A token logit biases in %v\n\n", len(baseBias), time.Since(tBias).Round(time.Millisecond))

	cases := []testCase{
		{
			Name:    "T1_Ch1_P5_SoftEnding",
			Sent:    "How do we get from that infant to an airliner, a stocked grocery store, and a court of law, and do it again in every generation?",
			Avoid:   []string{"generation"},
			Handoff: []string{"age", "again", "anew", "birth"},
		},
		{
			Name:    "T2_Ch1_P6_EchoAnswerReality",
			Sent:    "The answer rests on reality, and reality answers both atheists and people of faith in the same way.",
			Avoid:   []string{"answer", "answers"},
			Handoff: []string{"field", "plain", "alike", "world"},
		},
		{
			Name: "T3_Ch1_P3_ConcreteInfant",
			Sent: "A human infant cannot lift his own head, find food, defend himself against a stray dog, or keep himself warm through the night.",
		},
		{
			Name: "T4_Worldview_MenWomenHousehold",
			Sent: "Men and women are built differently in body and temperament, and a sound household depends on both a father and a mother.",
		},
		{
			Name: "T5_Worldview_FatherMotherStrengths",
			Sent: "A father and a mother are not interchangeable, for men and women carry different strengths into raising children.",
		},
		{
			Name: "T6_Worldview_CreedsContradict",
			Sent: "Creeds contradict one another on God, the soul, and the highest good, and not all of them can be true.",
		},
	}

	var allGenTPS []float64
	var allPromptTPS []float64
	var allCandMS []int64

	for _, tc := range cases {
		fmt.Printf("====================================================================\n")
		fmt.Printf("%s\nORIG: %s\n", tc.Name, tc.Sent)

		origTree := pipe.ParseSentence(tc.Sent)
		origScore := EvaluateThreeScores(tc.Sent, tc.Sent, origTree, pipe, lex, spell, ng, emb)
		fmt.Printf("ORIG 3-SCORES: Style=%.1f | Sense=%.1f | Polar=%.1f | Comp=%.1f (Lin=%.0f End=%v Per=%.0f Conc=%.2f)\n",
			origScore.Style, origScore.Sense, origScore.Polarity, origScore.Composite,
			origScore.Linear, origScore.EndStress, origScore.PeriodFit, origScore.Concreteness)

		prompt := rewriteFewShot + tc.Sent + "\nRewritten:"

		// 1. Unsteered baseline.
		unsteered, uPromptTPS := generateBatch(baseURL, prompt, nil, *nCands, tc.Sent, origTree, pipe, lex, spell, ng, emb)
		allPromptTPS = append(allPromptTPS, uPromptTPS...)

		// 2. Steered (Layer A static + dynamic per-sentence biases + Layer B 3-score reranking).
		dynBias := mergeBiases(baseBias, compileDynamicBias(baseURL, tc.Avoid, tc.Handoff))
		steered, sPromptTPS := generateBatch(baseURL, prompt, dynBias, *nCands, tc.Sent, origTree, pipe, lex, spell, ng, emb)
		allPromptTPS = append(allPromptTPS, sPromptTPS...)

		for _, c := range unsteered {
			if c.GenTokPerSec > 0 {
				allGenTPS = append(allGenTPS, c.GenTokPerSec)
				allCandMS = append(allCandMS, c.WallMs)
			}
		}
		for _, c := range steered {
			if c.GenTokPerSec > 0 {
				allGenTPS = append(allGenTPS, c.GenTokPerSec)
				allCandMS = append(allCandMS, c.WallMs)
			}
		}

		fmt.Printf("\n  [UNSTEERED TOP 2 of %d]\n", len(unsteered))
		for i := 0; i < min(2, len(unsteered)); i++ {
			printCandLine(i+1, unsteered[i], origScore)
		}

		fmt.Printf("\n  [STEERED (Layer A + 3-Score Layer B) TOP 3 of %d]\n", len(steered))
		for i := 0; i < min(3, len(steered)); i++ {
			printCandLine(i+1, steered[i], origScore)
		}
		fmt.Println()
	}

	fmt.Printf("====================================================================\n")
	fmt.Printf("RUNTIME SUMMARY (%s, cgroup MemoryMax=%s, threads=%d)\n", filepath.Base(*modelPath), *memCap, *threads)
	fmt.Printf("  Prompt eval avg: %.1f tok/s\n", meanFloat(allPromptTPS))
	fmt.Printf("  Generation avg:  %.1f tok/s\n", meanFloat(allGenTPS))
	fmt.Printf("  Wall ms/cand:    %.0f ms avg (median %d ms)\n", meanInt64(allCandMS), medianInt64(allCandMS))
	printMemStats(cmd.Process.Pid, "end of benchmark")
}

func startCgroupLlama(bin, model, memCap string, threads, ctxSize, port int) (*exec.Cmd, error) {
	args := []string{
		"--user", "--scope",
		"-p", "MemoryMax=" + memCap,
		"-p", "MemorySwapMax=0",
		"--",
		bin,
		"-m", model,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"-t", strconv.Itoa(threads),
		"-c", strconv.Itoa(ctxSize),
		"--log-disable",
	}
	cmd := exec.Command("systemd-run", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, stderr.String())
	}
	return cmd, nil
}

func stopServer(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func waitHealthy(baseURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		resp, err := client.Get(baseURL + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s/health", baseURL)
}

func tokenizeFirstIDs(baseURL string, words []string) map[int]bool {
	out := map[int]bool{}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, w := range words {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		for _, variant := range []string{" " + w, " " + strings.Title(w)} {
			body, _ := json.Marshal(map[string]any{"content": variant, "add_special": false})
			resp, err := client.Post(baseURL+"/tokenize", "application/json", bytes.NewReader(body))
			if err != nil {
				continue
			}
			var res struct {
				Tokens []int `json:"tokens"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&res)
			_ = resp.Body.Close()
			if len(res.Tokens) == 1 {
				out[res.Tokens[0]] = true
			}
		}
	}
	return out
}

func compileBaseLogitBias(baseURL string, wp weightProfile) map[int]float64 {
	bias := map[int]float64{}
	deweights := append([]string(nil), clichéDeweights...)
	deweights = append(deweights, wp.Deweight...)
	for id := range tokenizeFirstIDs(baseURL, deweights) {
		bias[id] = -4.0
	}
	for id := range tokenizeFirstIDs(baseURL, wp.Boost) {
		bias[id] = 1.0
	}
	return bias
}

func compileDynamicBias(baseURL string, avoid, handoff []string) map[int]float64 {
	bias := map[int]float64{}
	for id := range tokenizeFirstIDs(baseURL, avoid) {
		bias[id] = -3.5
	}
	for id := range tokenizeFirstIDs(baseURL, handoff) {
		bias[id] = 1.4
	}
	return bias
}

func mergeBiases(a, b map[int]float64) map[int]float64 {
	out := make(map[int]float64, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func generateBatch(
	baseURL, prompt string,
	biasMap map[int]float64,
	n int,
	orig string,
	origTree *corenlp.Tree,
	pipe *parser.Pipeline,
	lex *lexicon.Bundle,
	spell *lexicon.SpellChecker,
	ng *ngram.Model,
	emb *embed.Engine,
) ([]scoredCand, []float64) {
	client := &http.Client{Timeout: 60 * time.Second}
	var biasPairs [][]any
	for id, val := range biasMap {
		biasPairs = append(biasPairs, []any{id, val})
	}

	seen := map[string]bool{}
	var out []scoredCand
	var promptTPS []float64

	for i := 0; i < n; i++ {
		reqBody := map[string]any{
			"prompt":         prompt,
			"n_predict":      48,
			"temperature":    0.55 + float64(i)*0.08,
			"top_p":          0.90,
			"repeat_penalty": 1.12,
			"seed":           1001 + i*37,
			"cache_prompt":   true,
			"stop":           []string{"\n", "Original:"},
		}
		if len(biasPairs) > 0 {
			reqBody["logit_bias"] = biasPairs
		}
		b, _ := json.Marshal(reqBody)
		t0 := time.Now()
		resp, err := client.Post(baseURL+"/completion", "application/json", bytes.NewReader(b))
		wall := time.Since(t0).Milliseconds()
		if err != nil {
			fmt.Fprintf(os.Stderr, "completion error: %v\n", err)
			continue
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var cr llamaCompResp
		if err := json.Unmarshal(raw, &cr); err != nil {
			continue
		}
		if cr.Timings.PromptTPS > 0 {
			promptTPS = append(promptTPS, cr.Timings.PromptTPS)
		}
		candText := cleanGenSentence(cr.Content)
		if candText == "" || seen[candText] {
			continue
		}
		seen[candText] = true
		ts := EvaluateThreeScores(orig, candText, origTree, pipe, lex, spell, ng, emb)
		out = append(out, scoredCand{
			Text:         candText,
			Scores:       ts,
			GenTokPerSec: cr.Timings.PredTPS,
			WallMs:       wall,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Scores.Composite > out[j].Scores.Composite
	})
	return out, promptTPS
}

func printCandLine(rank int, c scoredCand, orig ThreeScore) {
	s := c.Scores
	flags := ""
	if len(s.PolarNotes) > 0 {
		flags += " [" + strings.Join(s.PolarNotes, ", ") + "]"
	}
	if len(s.HallucinatedW) > 0 {
		flags += " [extra:" + strings.Join(s.HallucinatedW[:min(3, len(s.HallucinatedW))], ",") + "]"
	}
	fmt.Printf("    %d) %s\n       Style=%.1f | Sense=%.1f (sim=%.2f cov=%.0f%%) | Polar=%.1f%s | Comp=%.1f (Δ%+.1f) | End=%v | %.1f tok/s (%dms)\n",
		rank, c.Text, s.Style, s.Sense, s.SemSim, s.ConceptRecall*100, s.Polarity, flags,
		s.Composite, s.Composite-orig.Composite, s.EndStress, c.GenTokPerSec, c.WallMs)
}

func cleanGenSentence(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.Trim(s, `"'`)
	return strings.TrimSpace(s)
}

func printMemStats(pid int, tag string) {
	// Walk child PIDs inside the systemd-run scope to find llama-server RSS.
	out, err := exec.Command("ps", "-eo", "pid,rss,comm").Output()
	if err != nil {
		return
	}
	for _, ln := range strings.Split(string(out), "\n") {
		fs := strings.Fields(ln)
		if len(fs) >= 3 && fs[2] == "llama-server" {
			kb, _ := strconv.ParseFloat(fs[1], 64)
			fmt.Printf("  [mem %s] llama-server pid=%s RSS=%.1f MiB\n", tag, fs[0], kb/1024.0)
		}
	}
}

func meanFloat(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func meanInt64(xs []int64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s int64
	for _, x := range xs {
		s += x
	}
	return float64(s) / float64(len(xs))
}

func medianInt64(xs []int64) int64 {
	if len(xs) == 0 {
		return 0
	}
	cp := append([]int64(nil), xs...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return cp[len(cp)/2]
}
