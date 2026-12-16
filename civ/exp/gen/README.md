# `civ/exp/gen` — Stage 1 Steered Local Base LM Experiment

Standalone experiment pairing a local cgroup-capped `llama-server` (`Qwen3.5-2B-Base` / `SmolLM2-1.7B`) with `civ/sys/*` per-token logit biasing (Layer A) and 3-score orthogonal evaluation (`Style` · `Sense` · `Polarity`, Layer B).

See the full design, measured benchmarks, findings, and next-step roadmap in:
- [49_steered_local_lm_experiment.md](../../notes/49_steered_local_lm_experiment.md)

## Quick Run

```bash
cd /home/d/code/po/civ
GOEXPERIMENT=simd go test -v ./exp/gen/...
GOEXPERIMENT=simd go build -o ./bin/gen-exp ./exp/gen
./bin/gen-exp -model /home/d/code/po/civ/build/gen/models/Qwen3.5-2B-Base.Q4_K_M.gguf -mem-cap 6G -threads 8 -n 6
```
