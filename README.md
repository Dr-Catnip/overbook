# overbook

[![Release](https://img.shields.io/github/v/release/Dr-Catnip/overbook)](https://github.com/Dr-Catnip/overbook/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/Dr-Catnip/overbook)](go.mod)

**Turn books and PDFs into question-answer datasets for AI training, using local open-source models.**

overbook reads a PDF, splits it into sentence-aware chunks, and has a locally running LLM (through [Ollama](https://ollama.com)) write question-answer pairs grounded in each chunk. Every pair passes through quality filters before it reaches the dataset, and every run writes a summary you can compare against other runs. It all happens on your own hardware: no API keys, no per-request costs, and your documents never leave your machine.

Written in Go, it ships as a single binary for Windows, Linux and macOS.

## Results at a glance

- **A 32,000-word novel in 26 seconds.** With `gemma4:e4b` and 8 workers on an A100, *The Time Machine* (41 chunks) became 158 question-answer pairs in 26 s.
- **Up to 2× throughput from parallel workers.** 8 workers gave 1.6–2.0× the throughput of 1, and most of the gain arrives by 4 workers.
- **Zero bad pairs** in hand-reviewed runs after the prompt and filter work, down from 18% at the start.
- **Zero failed chunks out of 591** across 15 benchmark runs: 2,342 pairs kept, 19 (0.8%) filtered out.
- **`gemma4:26b` is the sweet spot.** It is only 24% slower than `gemma4:e4b` and had the lowest drop rate (0.1%). `gemma4:31b` is 3.8× slower, but it is the only model that doesn't copy the file name into its questions.

Details, charts and raw data are in [Results](#results).

## Contents

- [How it works](#how-it-works)
- [Quick start](#quick-start)
- [Usage](#usage)
- [Quality filters](#quality-filters)
- [Results](#results)
- [Choosing a model](#choosing-a-model)
- [Reproducing the benchmark](#reproducing-the-benchmark)
- [Roadmap](#roadmap)
- [Known limitations](#known-limitations)
- [Responsible use](#responsible-use)

---

## How it works

```mermaid
flowchart LR
    pdf[PDF] --> extract[Extract text]
    extract --> chunk[Split into chunks]
    chunk --> pool[Worker pool]
    pool --> llm[Local model via Ollama]
    llm --> parse[Parse JSON reply]
    parse --> filter[Quality filters]
    filter --> kept[(dataset .jsonl)]
    filter --> dropped[(dropped .jsonl)]
    filter --> summary[(summary .json)]
```

1. **Extract.** Reads the PDF's text in pure Go, so no external tools like poppler are needed.
2. **Chunk.** Splits the text into pieces of about 800 words (configurable) that end on a sentence boundary (`.` `!` `?`, including closing quotes and brackets). Hard caps on words (1.25× the target) and characters (6,000) keep every chunk inside the model's context window, even for scripts without punctuation or badly extracted PDFs where words run together.
3. **Generate.** A pool of workers sends chunks to the model in parallel. The prompt keeps questions grounded in the text, self-contained and about one thing each. Replies come back as JSON at temperature 0.3 for consistent results, and failed or malformed replies are retried with backoff. Results are written in book order no matter which worker finishes first, so the same input always gives the same file.
4. **Math.** In math mode (the default), formulas are written in LaTeX inside `$...$`, and the model is told to copy them exactly from the text, never derive or calculate new ones. LaTeX backslashes that break the model's JSON (like `\beta`, which JSON reads as a backspace followed by "eta") are repaired before parsing.
5. **Filter.** Every pair goes through [quality checks](#quality-filters). Kept pairs go to the dataset; dropped pairs go to a separate file with the reason, so the filters themselves can be audited.
6. **Report.** Prints a progress line per chunk and a summary at the end, and writes the same numbers to a JSON file for comparing runs.

## Quick start

1. Install [Ollama](https://ollama.com/download) and pull a model:

   ```
   ollama pull gemma4:e4b
   ```

2. Download a binary from [Releases](https://github.com/Dr-Catnip/overbook/releases) (Windows, Linux amd64/arm64, Apple Silicon), or build from source with [Go](https://go.dev/dl/) 1.21+:

   ```
   git clone https://github.com/Dr-Catnip/overbook.git
   cd overbook
   go build -o overbook ./main
   ```

3. Run it:

   ```
   ./overbook -in book.pdf
   ```

   Run without `-in` and it asks for the file path instead.

## Usage

A real run from the benchmark (`gemma4:26b`, 4 workers, on an A100):

```
$ ./overbook -in pdfs/timemachine.pdf -model gemma4:26b -workers 4 -math=false -out runs/A100-SXM4-80GB-gemma4-26b-timemachine-w4-false.jsonl
model=gemma4:26b host=http://localhost:11434 temp=0.30 pairs=4 chunk-words=800 retries=2 workers=4 math=false
"timemachine": 32469 words -> 41 chunks
[1/41] chunk 0: 4 kept, 0 dropped (5.1s)
[4/41] chunk 1: 4 kept, 0 dropped (7.2s)
[4/41] chunk 2: 4 kept, 0 dropped (5.1s)
...
[40/41] chunk 39: 4 kept, 0 dropped (2.7s)
[41/41] chunk 40: 4 kept, 0 dropped (1.5s)

--- summary ---
model: gemma4:26b (temp 0.30, 4 pairs/chunk, 800 words/chunk, 4 workers, math false)
chunks: 41 ok, 0 failed
pairs: 164 kept, 0 dropped (100% keep rate)
time: 45s total, 54.2 chunks/min, 1.1s per chunk overall, 4.4s average per request
output: runs/A100-SXM4-80GB-gemma4-26b-timemachine-w4-false.jsonl (kept), runs/A100-SXM4-80GB-gemma4-26b-timemachine-w4-false.dropped.jsonl (dropped), runs/A100-SXM4-80GB-gemma4-26b-timemachine-w4-false.summary.json (summary)
```

The first number in `[4/41]` counts finished chunks, so it jumps when several workers finish together.

### Options

| Flag | Default | Meaning |
|---|---|---|
| `-in` | asks | PDF file to read |
| `-out` | `<name>.qa.jsonl` | dataset file; the dropped and summary files are named after it |
| `-model` | `gemma4:e4b` | Ollama model name (`gemma4` is read as `gemma4:latest`) |
| `-host` | `$OLLAMA_HOST` or `http://localhost:11434` | Ollama address |
| `-workers` | `2` | chunks processed at once, 1 to 32 (see [Parallel processing](#parallel-processing)) |
| `-math` | `true` | LaTeX math in questions and answers; `-math=false` for plain words only, which suits fiction and text with prices in `$` |
| `-temp` | `0.3` | temperature, 0 to 2 |
| `-n` | `4` | question-answer pairs per chunk, 1 to 20 |
| `-chunk-words` | `800` | target words per chunk, 100 to 4000 |
| `-retries` | `2` | retries per chunk on errors or invalid JSON, 0 to 10 |

Example, comparing a bigger model into its own folder:

```
overbook -in book.pdf -model gemma4:31b -n 6 -out runs/31b.jsonl
```

### Parallel processing

More workers only help if Ollama is allowed to run requests in parallel. `OLLAMA_NUM_PARALLEL` defaults to 1, so set it before starting Ollama and keep `-workers` at or below it:

```
OLLAMA_NUM_PARALLEL=4 ollama serve          # Linux / macOS
$env:OLLAMA_NUM_PARALLEL="4"; ollama serve  # Windows PowerShell, after quitting the Ollama tray app
overbook -in book.pdf -workers 4
```

**Start with 4 workers.** In the [benchmarks](#worker-scaling), 4 workers gave 1.4–1.7× the throughput of 1; going to 8 added only 3–18% more while roughly doubling the time each request takes. Each parallel slot reserves its own KV cache, so memory grows with `OLLAMA_NUM_PARALLEL` × context length. If the model starts spilling onto the CPU (the PROCESSOR column of `ollama ps` stops saying `100% GPU`), lower the number.

### Output files

| File | Contents |
|---|---|
| `<name>.qa.jsonl` | the dataset: one kept pair per line, with `source` and `chunk_id` |
| `<name>.dropped.jsonl` | dropped pairs, each with a `reason` |
| `<name>.summary.json` | the settings used, counts, keep rate, drop reasons, timing and chunks per minute |

---

## Quality filters

A pair is dropped if it:

| Check | Why |
|---|---|
| Has an empty question or answer | useless as training data |
| Contains control characters | the signature of broken LaTeX escapes (`\beta` becoming a backspace); in testing, these pairs were almost always wrong |
| Mentions "the passage", "the text", "the excerpt" or "the document" | the question must stand on its own |
| References an equation, figure or page number in the question | the reader won't have "Equation (9)" |
| Has a question under 5 words or an answer under 3 | catches junk like "Why?" |
| Repeats an earlier question | removes duplicates, ignoring case and punctuation |
| Has unbalanced `$` or `{}` (math mode only) | catches truncated formulas like `$\frac{1}{2$` |

---

## Results

### Quality: what the prompt and filter work bought

Measured on a 25-page physics chapter on quantum tunneling, with `gemma4:e4b` on a local GPU. Every pair written to the dataset was reviewed by hand.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/quality-dark.svg">
  <img alt="Bar chart of output quality. Baseline prompt without filters: 68% clean, 18% bad. Plain-words prompt with filters: 85% clean, 0% bad. Math mode with escape repair: 88% clean, 0% bad." src="docs/images/quality-light.svg">
</picture>

| Stage | Pairs reviewed | Clean | Minor issues | Bad (wrong, garbled or unusable) |
|---|---|---|---|---|
| Baseline prompt, no filters (3 runs) | 56 | 68% | 14% | 18% |
| Plain-words prompt + filters (v0.1) | 20 | 85% | 15% | 0% |
| Math mode + escape repair (v0.2) | 17 kept, 3 dropped | 88% | 12% | 0% |

What made the difference:

- **Formulas and calculations caused most of the bad pairs.** 6 of the 10 bad pairs in the baseline were formulas the model garbled or calculations it made up, such as turning the text's e^(14.5 × 0.05) ≈ 2.1 into "a factor of e^14.5". Short formulas copied straight from the text, like 1 − R = T, came out fine. The fix was a prompt rule: copy formulas exactly, never derive or calculate new ones. In math mode, every formula kept in the dataset matched the source.
- **Broken LaTeX escapes flagged wrong answers.** Every answer whose escapes broke (`\beta`, `\frac` and `\text` turning into control characters) was also wrong, so in plain mode the control-character filter doubles as an accuracy check. It also drops a few pairs where only the question was garbled. In math mode, escapes are repaired first and that filter rarely fires.
- **Filters alone weren't enough.** Run over the baseline output, the filters caught 7 of the 10 bad pairs and dropped no good ones. They missed two wrong facts built from real numbers in the text and one answer that didn't match its question. After the prompt changes, no errors of that kind turned up in the reviewed runs.
- **Temperature went down to 0.3** because, at the model's default, the share of clean pairs swung between 60% and 75% across identical runs. The later stages were single runs, so the effect on that variance isn't measured yet.

These are small, hand-reviewed samples from one chapter, so treat them as direction rather than precise rates. The two "minor issues" in math mode were a fraction printed with an empty denominator and a sign stated loosely in words next to a correct formula.

### Benchmarks: A100 SXM4 80GB

#### Setup

| Setting | Value |
|---|---|
| GPU | NVIDIA A100-SXM4-80GB on RunPod (driver 595.112.07, CUDA 13.2) |
| Software | Ollama 0.40.21, overbook v0.2.0 |
| Ollama settings | `OLLAMA_NUM_PARALLEL=8`, `OLLAMA_CONTEXT_LENGTH=8192`, `OLLAMA_MAX_LOADED_MODELS=1` |
| overbook settings | defaults (temperature 0.3, 4 pairs per chunk, 800 words per chunk) with `-math=false`, since both books are fiction |
| Books | *The Time Machine* (32,469 words, 41 chunks) and *Alice's Adventures in Wonderland* (26,533 words, 33 chunks), converted to PDF from Project Gutenberg text |
| Runs | 15: every model on both books with 1 worker, plus 2, 4 and 8 workers on *The Time Machine* |

How the numbers are measured:

- **Throughput** is chunks per minute of wall time, with model loading subtracted. Loads took 4–19 s each and landed inside the first run after each model switch; the timestamps come from the Ollama log.
- **Latency** is the median time for one chunk's request, from the per-chunk progress lines. The median ignores the one-off load and cold-start waits.
- **GPU memory** is what llama.cpp allocated for weights, KV cache and compute buffers, read from the Ollama log, with 8 parallel slots of 8,192 tokens each. All layers of every model were on the GPU.

#### Model comparison

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/models-dark.svg">
  <img alt="Two bar charts. Seconds per chunk with 1 worker: gemma4:e4b 1.3, gemma4:26b 1.6, gemma4:31b 4.8. GPU memory allocated with 8 slots of 8K context: 6.1, 24.1 and 43.9 GiB." src="docs/images/models-light.svg">
</picture>

| Model | Download | GPU memory (weights) | GPU memory (8 slots × 8K) | Seconds per chunk | Chunks per minute | Pairs kept (5 runs) | Drop rate |
|---|---|---|---|---|---|---|---|
| `gemma4:e4b` | 6.6 GB | 2.9 GiB | 6.1 GiB | 1.27 | 47.1 | 772 of 784 | 1.5% |
| `gemma4:26b` | 18 GB | 15.9 GiB | 24.1 GiB | 1.57 | 38.1 | 788 of 789 | 0.1% |
| `gemma4:31b` | 20 GB | 17.4 GiB | 43.9 GiB | 4.79 | 12.5 | 782 of 788 | 0.8% |

Speed is for *The Time Machine* with 1 worker.

- **`gemma4:26b` runs almost as fast as `e4b`.** It's a mixture-of-experts model with about 4B parameters active per token, so it takes 24% longer per chunk despite being nearly 3× the download.
- **`gemma4:31b` is dense** and 3.8× slower than `e4b` per chunk.
- **KV cache dominates memory at high parallelism.** `31b`'s weights take 17.4 GiB, but 8 slots of 8K context brought it to 43.9 GiB. With fewer slots or a shorter context, every model needs less.

#### Worker scaling

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/throughput-dark.svg">
  <img alt="Line chart of chunks per minute at 1, 2, 4 and 8 workers. gemma4:e4b 47.1, 58.2, 80.8, 95.5. gemma4:26b 38.1, 43.7, 54.2, 60.2. gemma4:31b 12.5, 15.2, 20.6, 21.2." src="docs/images/throughput-light.svg">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/latency-dark.svg">
  <img alt="Line chart of median seconds per request at 1, 2, 4 and 8 workers. gemma4:e4b 1.3, 1.7, 2.4, 4.5. gemma4:26b 1.6, 2.4, 4.3, 8.0. gemma4:31b 4.6, 7.8, 11.8, 22.5." src="docs/images/latency-light.svg">
</picture>

Chunks per minute (speedup over 1 worker), then median seconds per request:

| Workers | `gemma4:e4b` | `gemma4:26b` | `gemma4:31b` |
|---|---|---|---|
| 1 | 47.1 · 1.3 s | 38.1 · 1.6 s | 12.5 · 4.6 s |
| 2 | 58.2 (1.24×) · 1.7 s | 43.7 (1.15×) · 2.4 s | 15.2 (1.22×) · 7.8 s |
| 4 | 80.8 (1.72×) · 2.4 s | 54.2 (1.42×) · 4.3 s | 20.6 (1.65×) · 11.8 s |
| 8 | 95.5 (2.03×) · 4.5 s | 60.2 (1.58×) · 8.0 s | 21.2 (1.70×) · 22.5 s |

- **Scaling is sublinear.** 8 workers bought 1.6–2.0×, not 8×, most likely because a single request already keeps much of the A100 busy and extra requests only fill the gaps by being batched together.
- **4 workers is the sweet spot.** Going from 4 to 8 added 18% throughput for `e4b`, 11% for `26b` and 3% for `31b`, while the time per request roughly doubled.
- **The big model flattens first.** `31b` had almost no headroom left past 4 workers.
- **None of this happens at Ollama's default** of one request at a time: extra workers would just queue.

#### Question style: the file-name problem

overbook passes the book's title to the model, taken from the file name. The smaller models copy it verbatim:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/titles-dark.svg">
  <img alt="Bar chart of the share of questions containing the raw file name timemachine: gemma4:e4b 80%, gemma4:26b 68%, gemma4:31b 0.8%." src="docs/images/titles-light.svg">
</picture>

| Model | Questions containing "timemachine" |
|---|---|
| `gemma4:e4b` | 511 of 642 (80%) |
| `gemma4:26b` | 448 of 655 (68%) |
| `gemma4:31b` | 5 of 652 (0.8%) |

Real examples from the same book:

- `e4b`: *"In timemachine, what did Weena conclude about the narrator's pockets?"*
- `31b`: *"In the Time Machine, why does the narrator feel a sense of disappointment regarding the people he meets?"*

`31b` almost never copied the file name, writing the title out properly or leaving it out. Until a `-title` flag exists, name your file after the book (`The-Time-Machine.pdf` gives the title "The Time Machine").

#### What the filters dropped

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/drops-dark.svg">
  <img alt="Bar chart of the share of pairs dropped by the quality filters: gemma4:e4b 1.5%, gemma4:26b 0.1%, gemma4:31b 0.8%." src="docs/images/drops-light.svg">
</picture>

| Reason | `e4b` | `26b` | `31b` | Total |
|---|---|---|---|---|
| Mentions "the passage" | 9 | 1 | 4 | 14 |
| Empty question or answer | 3 | 0 | 0 | 3 |
| Duplicate question | 0 | 0 | 1 | 1 |
| Answer too short | 0 | 0 | 1 | 1 |
| **Total** | **12** | **1** | **6** | **19** |

A closer look at the 14 "the passage" drops:

- **8 referred to the source text** ("According to the passage, ..."), which is exactly what the filter is for.
- **4 were the model saying the text doesn't answer the question**, as in *"The passage does not state why she feared the dark."* Dropping them is right, but for the wrong reason, so a dedicated check for unanswerable questions is on the roadmap.
- **2 were false positives:** questions about "the passage of time", which is perfectly good English.

#### Reliability

Across all 15 runs: **591 chunks, 0 failures**, about 21 minutes of total run time, and 2,342 pairs kept out of 2,361. No chunk ran out of retries, and every output file is in book order.

#### All runs

<details>
<summary>Full results for all 15 runs</summary>

| Model | Book | Workers | Chunks | Kept | Dropped | Total time | Model load | Chunks/min | Chunks/min, load excluded | Median request |
|---|---|---|---|---|---|---|---|---|---|---|
| `e4b` | Alice | 1 | 33 | 130 | 1 | 105.9 s | 19.1 s | 18.7 | 22.8* | 1.2 s |
| `e4b` | Time Machine | 1 | 41 | 158 | 5 | 52.2 s | 0 | 47.1 | 47.1 | 1.3 s |
| `e4b` | Time Machine | 2 | 41 | 164 | 0 | 46.0 s | 3.8 s | 53.4 | 58.2 | 1.7 s |
| `e4b` | Time Machine | 4 | 41 | 162 | 2 | 30.4 s | 0 | 80.8 | 80.8 | 2.4 s |
| `e4b` | Time Machine | 8 | 41 | 158 | 4 | 25.8 s | 0 | 95.5 | 95.5 | 4.5 s |
| `26b` | Alice | 1 | 33 | 133 | 0 | 61.3 s | 6.7 s | 32.3 | 36.3 | 1.5 s |
| `26b` | Time Machine | 1 | 41 | 164 | 0 | 64.5 s | 0 | 38.1 | 38.1 | 1.6 s |
| `26b` | Time Machine | 2 | 41 | 163 | 1 | 62.3 s | 6.0 s | 39.5 | 43.7 | 2.4 s |
| `26b` | Time Machine | 4 | 41 | 164 | 0 | 45.4 s | 0 | 54.2 | 54.2 | 4.3 s |
| `26b` | Time Machine | 8 | 41 | 164 | 0 | 40.9 s | 0 | 60.2 | 60.2 | 8.0 s |
| `31b` | Alice | 1 | 33 | 130 | 2 | 147.0 s | 7.0 s | 13.5 | 14.1 | 4.1 s |
| `31b` | Time Machine | 1 | 41 | 163 | 1 | 196.3 s | 0 | 12.5 | 12.5 | 4.6 s |
| `31b` | Time Machine | 2 | 41 | 163 | 1 | 168.3 s | 6.3 s | 14.6 | 15.2 | 7.8 s |
| `31b` | Time Machine | 4 | 41 | 162 | 2 | 119.6 s | 0 | 20.6 | 20.6 | 11.8 s |
| `31b` | Time Machine | 8 | 41 | 164 | 0 | 116.0 s | 0 | 21.2 | 21.2 | 22.5 s |

\* The session's first `e4b` request took 67 s (loading from disk plus a cold start), which still weighs on this run after subtracting the load. Its median request time of 1.2 s matches the other `e4b` runs.

The same data, with mean and 90th-percentile request times, is in [docs/benchmarks/a100-sxm4-80gb-2026-12-07.csv](docs/benchmarks/a100-sxm4-80gb-2026-12-07.csv). The charts are drawn by [docs/benchmarks/make_charts.py](docs/benchmarks/make_charts.py) from [chart-data.json](docs/benchmarks/chart-data.json), in light and dark versions.

</details>

### Example output

Plain mode, `gemma4:26b` on *The Time Machine*:

```json
{"question":"In The Time Machine, what are the four dimensions required for a real body to exist?","answer":"A real body must have length, breadth, thickness, and duration.","source":"timemachine.pdf","chunk_id":0}
{"question":"Why do people tend to make an unreal distinction between the three dimensions of space and the dimension of time in The Time Machine?","answer":"This happens because human consciousness moves intermittently in one direction along time from the beginning to the end of life.","source":"timemachine.pdf","chunk_id":0}
```

Math mode, `gemma4:e4b` on the physics chapter:

```json
{"question":"What is the reflection coefficient $R$ equivalent to in terms of the reflected current $J_r$ and the incident current $J_i$ in tunneling?","answer":"The reflection coefficient $R$ is equivalent to $R=|J_r|/|J_i|$ where $J_r$ is the reflected current due to the $\\exp(-ikx)$ piece and $J_i$ is the incident current due to the $\\exp(ikx)$ piece.","source":"tunneling.pdf","chunk_id":1}
```

Backslashes appear doubled (`\\exp`) because that's how JSON stores a single backslash; any JSON reader gives you `\exp`.

---

## Choosing a model

Any Ollama chat model works. Based on the benchmarks:

| GPU memory | Model | Why |
|---|---|---|
| 8 GB | `gemma4:e4b` (or the smaller `gemma4:e2b`, not benchmarked here) | fastest per chunk; drops a few more pairs and copies the file name into questions, so name your files well |
| 24–32 GB | `gemma4:26b` | almost the speed of `e4b` with the cleanest output in the benchmarks |
| 48 GB and up | `gemma4:31b` | best-phrased questions, but 3.8× slower than `e4b` |

The memory figures in the [model comparison](#model-comparison) were measured with 8 parallel slots. Fewer slots need much less, down to a little more than the weights alone.

### Why a local model?

- **Free at any scale.** A book is dozens of model calls, and a local model costs nothing per call.
- **Private.** Your documents stay on your machine.
- **Open licenses.** Gemma 4 is Apache 2.0, so the generated data is free to use for training.

---

## Reproducing the benchmark

The scripts in [`scripts/`](scripts) run the whole benchmark on a rented GPU: `bench.sh` runs and records every configuration, and `make_pdfs.py` turns Project Gutenberg text into PDFs. These steps are for a RunPod pod with the PyTorch template and a 100 GB volume; any Linux machine with an NVIDIA GPU works the same way.

1. **Open a Jupyter Lab terminal** (Connect → Jupyter Lab → File → New → Terminal). Unlike the web terminal, it survives a page refresh and lets you upload files.

2. **Check the GPU is yours:**

   ```bash
   nvidia-smi --query-gpu=memory.used,memory.total --format=csv
   ```

   `memory.used` should be near 0. If a fresh pod already shows tens of GB in use, the GPU is shared with someone else: big models will hang and timings are meaningless, so deploy a different pod. `bench.sh` refuses to run in that situation.

3. **Start Ollama and pull the models:**

   ```bash
   curl -fsSL https://ollama.com/install.sh | sh
   export OLLAMA_MODELS=/workspace/ollama-models OLLAMA_NUM_PARALLEL=8 OLLAMA_CONTEXT_LENGTH=8192 OLLAMA_MAX_LOADED_MODELS=1 OLLAMA_KEEP_ALIVE=30m
   nohup ollama serve > /workspace/ollama.log 2>&1 &
   sleep 5
   ollama pull gemma4:e4b && ollama pull gemma4:26b && ollama pull gemma4:31b
   ```

4. **Get overbook, the scripts and the books:**

   ```bash
   cd /workspace
   curl -fL -o overbook https://github.com/Dr-Catnip/overbook/releases/download/v0.2.0/overbook-v0.2.0-linux-amd64 && chmod +x overbook
   curl -fsSL -o bench.sh https://raw.githubusercontent.com/Dr-Catnip/overbook/main/scripts/bench.sh
   curl -fsSL -o make_pdfs.py https://raw.githubusercontent.com/Dr-Catnip/overbook/main/scripts/make_pdfs.py
   mkdir -p pdfs && cd pdfs
   curl -fL -A "Mozilla/5.0" -o alice.txt https://www.gutenberg.org/cache/epub/11/pg11.txt
   curl -fL -A "Mozilla/5.0" -o timemachine.txt https://www.gutenberg.org/cache/epub/35/pg35.txt
   pip install reportlab && python3 ../make_pdfs.py alice.txt timemachine.txt && cd ..
   ```

   Any PDF dropped into `pdfs/` is included too. Files named in `MATH_BOOKS` (default: `tunneling`) run in math mode.

5. **Run it in the background:**

   ```bash
   nohup bash bench.sh > bench.log 2>&1 &
   tail -f bench.log
   ```

   `nohup` keeps it running if the terminal disconnects, and rerunning skips finished runs. The defaults reproduce the 15 runs above; change `MODELS`, `WORKERS` or `SCALE_BOOK` to test something else.

6. **Download `runs.tar.gz`** (right-click it in Jupyter's file panel), then **terminate** the pod. A stopped pod keeps charging for its volume.

Things learned the hard way while running these:

- The first pod's A100 had about 73 GB of its 80 GB taken by processes outside the container. `gemma4:e4b` ran fine, but `gemma4:26b` hung without an error.
- `ollama run <model> hi` inside a `nohup` script never actually loaded the model, so `bench.sh` preloads through the API instead.
- Project Gutenberg's LaTeX-built PDF of Einstein's *Relativity* came out of the PDF reader with no text at all, which is why the books are converted from plain text.

---

## Roadmap

- [x] PDF text extraction
- [x] Sentence-aware chunking with word and character caps
- [x] Ollama integration with JSON output and retries
- [x] Quality filters, with dropped pairs and reasons saved
- [x] JSONL output and run summaries
- [x] Command-line options (model, host, temperature, pairs, chunk size, output)
- [x] Concurrent processing with a goroutine worker pool
- [x] Math support: LaTeX output, escape repair, formula filters
- [x] Benchmarks across model sizes and worker counts (A100)
- [ ] `-title` flag, so small models stop copying file names into questions
- [ ] Smarter "the passage" filter (allow "the passage of time") and a separate check for unanswerable questions
- [ ] Better PDF extraction: rebuild spaces and line breaks from text positions, and handle PDFs that currently return no text
- [ ] Grounding check: catch answers that misuse facts from the chunk
- [ ] EPUB and TXT input
- [ ] Benchmarks on consumer GPUs (24–32 GB), and math mode on the larger models
- [ ] Optional cloud backend (OpenAI-compatible APIs)
- [ ] Offer to download a missing model through Ollama's API

## Known limitations

- **Scanned PDFs** (images of pages) have no text layer and aren't supported.
- **Some PDFs extract badly or not at all.** Words can run together in LaTeX-made PDFs and screenplays, and some PDFs (like Gutenberg's LaTeX-built *Relativity*) return no text. The model copes surprisingly well with run-together words, but glued text, like a page number stuck to a formula, can turn into a wrong fact.
- **Small models copy the file name into questions** (80% of questions for `e4b`, 68% for `26b`). Name the file after the book until `-title` exists.
- **The "the passage" filter also drops "the passage of time"**: 2 of 2,361 pairs in the benchmark.
- **Some errors pass every filter**, such as an answer that misuses real numbers from the text. A grounding check is planned.
- **Math mode can produce LaTeX that is balanced but malformed**, such as a fraction with an empty denominator, and it drops pairs that contain a lone `$`, so use `-math=false` for books that mention prices.
- **The benchmarks are a first pass:** one GPU type and one run per configuration, and the quality numbers come from small hand-reviewed samples on one chapter.

---

## Responsible use

overbook is a tool; you are responsible for the content you process with it. Only use books and documents you have the right to use for training, such as public-domain works (e.g. [Project Gutenberg](https://www.gutenberg.org)), your own writing, or licensed material. Check your model's license before training on its output.
