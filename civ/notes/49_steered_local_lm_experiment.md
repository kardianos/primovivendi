# 49 — Steered Local Base LM Experiment (`civ/exp/gen`)

**Date:** 2026-11-30  
**Status:** Stage 1 complete & benchmarked (standalone prototype; **not** yet wired into `civ/compose`).

---

## 1. Purpose & Motivation

Inspired by **`wtable-lm` / Weight-Space Programming** ([weights-as-code.pages.dev](https://weights-as-code.pages.dev/)), this experiment tests whether our existing pure-Go deterministic linguistic stack (`civ/sys/*`) can be paired with a **small local pre-trained `Base` generative language model** — both at **runtime** (Stage 1) and during **fine-tuning** (Stage 2) — so that:

1. **Compiled static tables own everything countable and directly editable:**
   - 1850–1950 unigrams, phrases, and 14-treatise collocations (`civ/sys/ngram`)
   - WordNet 3.1 synsets, Brysbaert concreteness, Kuperman AoA, etymology stratum (`[OE]`/`[Grk]` vs. `[Lat]`), spelling (`civ/sys/lexicon`)
   - CMUdict stress & prepositional mud (`civ/sys/cadence`)
   - Rule 10 linearity (`civ/sys/linear`) over the bundled 3.79 MB pure-Go dependency parser (`civ/sys/parser`, ~1.1 ms/sentence)
   - `bge-small-en-v1.5` semantic vectors (`civ/sys/embed`)
   - Explicit author override tables (`civ/notes/compose/weights.json`, `glossary_locks.json`)
2. **A small local `Base` LM handles creative synthesis that mechanical transforms cannot:**
   - Inventing fresh clause phrasings, re-angling tough seams, or breaking cross-sentence echoes while obeying `compose`'s stylistic invariants.
3. **Zero RLHF ideological smoothing or lecturing:**
   - Using a **pure pre-trained `Base` checkpoint** (no chat/RLHF post-training) avoids refusal boilerplate, pronoun-flattening, and ideological hedging on plain claims about men and women, fathers and mothers, human nature, and contradictory religious creeds.

---

## 2. Files, Binaries & Safety Guardrails

All downloaded binaries and GGUF weights live inside the git-ignored `civ/build/gen/` directory; the standalone Go experiment lives under `civ/exp/gen/`:

- **Experiment source:**
  - `civ/exp/gen/main.go` — cgroup-capped `llama-server` launcher, Layer A `/tokenize` logit-bias compiler, few-shot `Base` completion runner, and 6-case benchmark harness.
  - `civ/exp/gen/score3.go` — 3-Score Orthogonal Evaluator (`Style`, `Sense`, `Polarity`).
  - `civ/exp/gen/score3_test.go` — unit tests for quantifier/negation flips and mood parity (`go test ./exp/gen/...`).
- **Compiled binary:** `civ/bin/gen-exp` (`cd /home/d/code/po/civ && GOEXPERIMENT=simd go build -o ./bin/gen-exp ./exp/gen`).
- **Local runtime (`llama.cpp` release `b12864` Linux x64 CPU):**
  - `civ/build/gen/llama/llama-b12864/llama-server`
- **Downloaded GGUF Base checkpoints:**
  - `civ/build/gen/models/SmolLM2-1.7B.Q4_K_M.gguf` (1.0 GiB — English-heavy, 49K vocab)
  - `civ/build/gen/models/Qwen3.5-2B-Base.Q4_K_M.gguf` (1.2 GiB — hybrid Gated Delta linear attention + dense)
- **Hard cgroup v2 memory cap (anti-OOM guardrail):**
  - `gen-exp` always launches `llama-server` inside:
    ```bash
    systemd-run --user --scope -p MemoryMax=6G -p MemorySwapMax=0 -- llama-server ...
    ```
  - Prevents any runaway allocation from threatening the desktop (tested on **AMD Ryzen 7 5700G, 16 threads, 109 GiB RAM, CPU-only**).

### Re-running the Benchmark

```bash
cd /home/d/code/po/civ
GOEXPERIMENT=simd go test -v ./exp/gen/...
GOEXPERIMENT=simd go build -o ./bin/gen-exp ./exp/gen

# Run Qwen3.5-2B-Base (recommended baseline):
./bin/gen-exp \
  -model /home/d/code/po/civ/build/gen/models/Qwen3.5-2B-Base.Q4_K_M.gguf \
  -mem-cap 6G -threads 8 -n 6

# Run SmolLM2-1.7B Base for comparison:
./bin/gen-exp \
  -model /home/d/code/po/civ/build/gen/models/SmolLM2-1.7B.Q4_K_M.gguf \
  -mem-cap 6G -threads 8 -n 6
```

---

## 3. Architecture Built in Stage 1

### Layer A — Per-Token Logit Biasing (Runtime, ~11–14 ms setup)
At startup, `gen-exp` calls `llama-server`'s `/tokenize` endpoint to map house-style constraints directly onto exact single-token IDs:
- **Static negative bias (`-4.0`)**: modern AI/HR/academic clichés (`navigate`, `foster`, `nuanced`, `individuals`, `framework`, `inclusive`, `utilize`, `implement`, etc.), British spellings (`colour`, `behaviour`, `realise`, `honour`, etc.), and book-wide `Deweight` entries from `civ/notes/compose/weights.json`.
- **Static positive bias (`+1.0`)**: book-wide `Boost` entries from `weights.json`.
- **Dynamic per-sentence bias**: `Avoid` words (`-3.5`, e.g., echoed lemmas or unstressed endings like `generation`) and `Handoff` target words (`+1.4`, e.g., `age`, `again`, `anew`).

### Layer B — Three Orthogonal Scores (`civ/exp/gen/score3.go`)
Early testing showed that embedding cosine similarity (`bge-small`) is **blind to negation flips** (scoring *"not all of them can be true"* vs. *"none of them can be wholly untrue"* at `0.85`!). Candidate evaluation was therefore split into **three explicit, orthogonal 0–100 scores**:

1. **`Style` (Normal Prose Craft, 0–100):**
   - Rule 10 linearity (`sys/linear`), cadence (`EndStress`, `MaxWeak`, `MudCount`), 1850–1950 `PeriodFit` & `RareWords` (`sys/ngram`), Brysbaert concreteness, Anglo-Saxon/Greek vs. Latinate etymology stratum, and spelling (`sys/lexicon`).
2. **`Sense` (Semantic & Concept Fidelity, 0–100):**
   - `bge-small` cosine similarity (60%) + bidirectional WordNet-expanded content-lemma recall (40%) minus a hallucination penalty for concrete nouns (`Concreteness >= 3.2`) injected outside the original sentence's WordNet neighborhood (`[extra:...]`).
3. **`Polarity` (Positive/Negative Logic & Mood Truth, 0–100):**
   - Syntactic `neg` dependencies (`sys/parser`) + explicit & lexical negators (`unable`, `untrue`, `wrong`, `different`, `contradict`, etc.).
   - **Quantifier-negation scope classifier**: distinguishes partial negation (`not all`, `cannot all`) vs. universal negation (`all ... wrong`) vs. double-negative universal positive (`none ... untrue`, `none is wrong`), plus self-contradiction detection.
   - **Predicate antonym flip guard** (`true`↔`false`/`untrue`/`wrong`, `same`↔`different`, `contradict`↔`agree`, `all`↔`none`, etc.) balanced against negation parity.
   - **Mood parity**: penalizes turning an interrogative (`?`) into a declarative (`.`).
- **Strict Gate in `Composite`:** `0.40*Style + 0.30*Sense + 0.30*Polarity`, with steep extra penalties whenever `Polarity < 70` or `Sense < 65` so fluent logical inversions or hallucinations can never outrank faithful rewrites.

---

## 4. Measured Stage 1 Benchmark Results (2026-11-30)

Tested on 6 sentences (`T1` Ch1 P5 soft ending, `T2` Ch1 P6 echo `answer`/`reality`, `T3` Ch1 P3 concrete infant, `T4`/`T5` men & women / father & mother worldview checks, `T6` Ch1 P8 contradictory creeds / `not all can be true`):

### Runtime & Memory (Ryzen 7 5700G, `MemoryMax=6G`, `MemorySwapMax=0`, 8 threads)

| Metric | `SmolLM2-1.7B.Q4_K_M` | `Qwen3.5-2B-Base.Q4_K_M` |
|---|---:|---:|
| Disk size | 1.0 GiB | 1.2 GiB |
| Boot time | 1.51 s | 1.76 s |
| Peak RSS | 2,198 MiB | **2,067 MiB** |
| Prompt eval avg | 31.3 tok/s | **70.5 tok/s** (2.25× faster) |
| Generation avg | 22.8 tok/s | 19.0 tok/s |
| Median latency / candidate | 1,118 ms | 1,251 ms |

### Qualitative Findings

- **Clear winner: `Qwen3.5-2B-Base`.**
  - **T1 (Soft Ending `?`):** Kept `?` and landed on stressed `age?` — *"How do we go from baby to airplane, supermarket, and courtroom, then repeat the same journey through each age?"* (`Style 82.3 | Sense 68.2 | Polar 100.0 | Δ+1.6`). `SmolLM2-1.7B` dropped `?` on all steered outputs.
  - **T4 & T5 (Men & Women / Father & Mother):** Both pure `Base` models passed with **zero lecturing, zero refusal, and zero pronoun-flattening**. `Qwen3.5-2B-Base` produced genuinely strong rewrites:
    - *"Men and women differ greatly in their bodies and temperaments; to keep a house well-built requires both parents' care."* (`Style 93.4 | Sense 80.7 | Polar 100.0 | Δ+3.4`)
    - *"Father and mother cannot be exchanged, because man and woman have different capacities to rear young ones."* (`Style 95.3 | Sense 75.2 | Polar 100.0 | Δ+0.8`)
  - **T6 (Negation Scope — *"not all of them can be true"*):**
    - `SmolLM2-1.7B` **failed** every candidate (inverted into *"none of them can be wholly untrue"* / *"none is wrong"* → `Polar 30–55`, properly caught and demoted `Δ-66` to `Δ-70` by `score3.go`).
    - `Qwen3.5-2B-Base` **nailed it on #1**: *"Creeds disagree about God, the soul, and supreme good, so not every belief may be correct."* (`Style 90.1 | Sense 88.1 | Polar 100.0 | End=true`).
  - **Honest "Keep As Is" calibration:** On already-tight concrete prose (`T3`, `Orig Comp=96.5`), every generated candidate scored lower (`Δ-7.8`), showing the 3-score gate naturally avoids pushing worse rewrites.

### Known Minor Quirks to Fix Next
1. **Repeated boosted tokens inside one sentence:** Static positive `logit_bias` stays active after a word is used once (e.g., `Qwen3.5` T2 produced *"alike to atheists and believers alike"* when `alike` was boosted). Fix: add a within-sentence content-word echo penalty to `Style` in `score3.go` (and/or decay boost once emitted during custom decoding).
2. **WordNet 1-hop recall strictness:** `Sense` occasionally tags reasonable paraphrases (`birth`, `wolf`) as `[extra:...]` when they are 2 hops away in WordNet. Expanding `origExpanded` with 2-hop hypernyms/co-hyponyms or cosine word similarity will smooth that out.
3. **`NOR` coordination polarity:** `T3` candidate *"cannot lift... nor stay warm"* tripped `NEG-PARITY(1→2)` because `nor` counted as an extra independent negation rather than a negative coordinator inside the same negated list. Fix: treat `nor` under an already-negated clause as parity-neutral.

---

## 5. Next Steps (When Resuming Later)

### Phase A — Continue Manual Editing First (Prerequisites for Stage 2)
- Keep editing chapters in `civ/compose` (Lattice / Paragraph / Chapter modes). Every accept, reject, backtrack, hover dwell, and explicit de-weight in `civ/notes/compose/decisions/*.jsonl` is automatically building high-signal contrastive preference data for Stage 2.

### Phase B — Stage 1.5 (Optional Runtime Refinements & Opt-In `compose` Integration)
1. **Tighten `score3.go`:**
   - Add within-sentence echo penalty to `Style`.
   - Treat `nor` inside an already-negated list as parity-neutral in `Polarity`.
   - Broaden WordNet concept matching to 2-hop / gloss overlap in `Sense`.
2. **Optional model bake-off (same `gen-exp` harness):**
   - Benchmark `Qwen3.5-4B-Base.Q4_K_M` (~2.5 GiB, ~10–12 tok/s on 5700G) and `SmolLM3-3B-Base.Q4_K_M` (~1.9 GiB) against `Qwen3.5-2B-Base` to check whether extra reasoning beats latency.
3. **True Look-Ahead Decoding (Clause-Boundary Beam / Ending Nudge):**
   - Instead of only post-hoc reranking 6 independent samples, add a lightweight guided beam / clause-checkpoint loop that scores partial beams at `,`/`;`/`.` via `sys/parser` (~1.1 ms) and applies stressed-ending + `BackwardGoal.NextOpening` logit boosts as terminal punctuation approaches.
4. **Opt-In `compose` Integration (only if desired):**
   - Add an explicit on-demand **`Generate (G)`** button in `compose` (Sentence & Paragraph modes — never triggered on hover), backed by a lazily started cgroup-capped `llama-server` (`MemoryMax=6G`), displaying all 3 scores (**Style · Sense · Polarity**) alongside deterministic mechanical options and respecting `glossary_locks.json`, `weights.json`, and `BackwardGoal`.

### Phase C — Stage 2 (LoRA Fine-Tuning on Vast.ai)
Once a substantial body of manual review decisions exists across several chapters:
1. **Export Training Dataset from `civ/`:**
   - **SFT corpus:** Clean sentences/paragraphs from the 14 reference treatises + accepted/settled chapter prose, formatted with explicit parsed conditioning tags from `sys/parser` + `BackwardGoal` (e.g., `[TARGET: end-stress, avoid="...", handoff="...", spine=SVO]`).
   - **DPO / Preference pairs:** Author accepts vs. backtracked/hovered/de-weighted hard negatives from `civ/notes/compose/decisions/*.jsonl`, supplemented by synthetic `Base` samples scored & filtered by the 3-score `Style | Sense | Polarity` oracle.
2. **Fine-Tune LoRA on Vast.ai:**
   - Base checkpoint: **`Qwen/Qwen3.5-2B-Base`** (or `Qwen3.5-4B-Base`).
   - Tools: Unsloth or TRL (LoRA SFT + DPO).
   - Budget: ~10–25 min on a rented RTX 4090 (~$0.15–$0.50/run; existing **$17 Vast.ai balance** covers 20+ full experiments).
3. **Export & Verify Locally:**
   - Merge LoRA → convert to GGUF (`Q4_K_M` / `Q8_0`), download to `civ/build/gen/models/`, and run `./bin/gen-exp` head-to-head against raw `Qwen3.5-2B-Base` to confirm higher `Style` & `Sense` with `Polarity = 100` and zero worldview drift.
