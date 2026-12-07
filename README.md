# overbook

**Turn books and PDFs into question-answer datasets for AI training, using a local open-source model.**

overbook reads a PDF, splits it into sentence-aware chunks, and asks a locally running LLM (via [Ollama](https://ollama.com)) to write question-answer pairs grounded in each chunk. Every pair is checked by a set of quality filters before it reaches the dataset. Everything runs on your own machine: no API keys, no per-request costs, and your documents never leave your computer.

Written in Go, so it builds to a single binary for Windows, Linux and macOS.

---

## How it works

```
 PDF ──► extract text ──► split into chunks ──► worker pool ──► local LLM (Ollama) ──► quality filters ──► JSONL dataset
```

1. **Extract:** reads the PDF's text in pure Go (no external tools like poppler needed).
2. **Chunk:** splits the text into pieces of about 800 words (configurable), ending on a sentence boundary (`.` `!` `?`, including closing quotes and brackets). Hard caps on both words and characters keep every chunk inside the model's context window, even for scripts without punctuation or badly extracted PDFs where words run together.
3. **Generate:** a pool of workers sends chunks to a local model in parallel, with a prompt that keeps questions grounded in the text, self-contained and about one thing each. The model replies in structured JSON at a low temperature for consistent results. Failed or malformed replies are retried, and results are written in book order no matter which worker finishes first.
4. **Math:** in math mode (the default), the model writes formulas in LaTeX and is told to copy them exactly from the text, never derive or calculate new ones. Broken LaTeX escapes in the model's JSON (like `\beta` turning into a backspace) are repaired before parsing.
5. **Filter:** every pair goes through quality checks (see below). Kept pairs go to the dataset; dropped pairs go to a separate file with the reason, so the filters themselves can be audited.
6. **Report:** prints a per-chunk progress line and a summary (including chunks per minute), and writes the same numbers to a JSON file for comparing runs.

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
| Has unbalanced `$` or `{}` (math mode) | catches truncated formulas like `$\frac{1}{2$` |

### Results

Measured on a 25-page physics chapter (`gemma4:e4b`, 5 chunks, 20 pairs per run):

| | Before prompt + filter work | Plain-words mode | Math mode |
|---|---|---|---|
| Clean pairs (hand-reviewed) | 68% | 85% | 88% |
| Factually wrong pairs | 18% | 0% | 0% |
| Broken LaTeX in output | most chunks | none (no LaTeX) | none (repaired) |
| Correct formulas in answers | 0 of 5 | n/a | all kept formulas matched the source |

Single runs on one GPU with one worker; treat them as early results, not benchmarks.

### Example output

`tunneling.qa.jsonl`, one pair per line:

```json
{"question":"What must the wavefunction have to produce a non-vanishing current density?","answer":"The wavefunction must have a position-dependent phase.","source":"tunneling.pdf","chunk_id":0}
{"question":"What must be induced to achieve a net tunneling current in STM?","answer":"It is necessary to induce an asymmetry so that the tunneling current from the sample surface to the probe is not cancelled by an opposite tunneling current from the probe to the surface.","source":"tunneling.pdf","chunk_id":4}
{"question":"How do vibrations affect the ability to achieve good tunneling in STM?","answer":"Typical vibration amplitudes are about one micron, which is much larger than the required gap of approximately zero point one nanometer for good tunneling.","source":"tunneling.pdf","chunk_id":4}
```

In math mode, formulas come through as LaTeX:

```json
{"question":"What is the reflection coefficient $R$ equivalent to in terms of the reflected current $J_r$ and the incident current $J_i$ in tunneling?","answer":"The reflection coefficient $R$ is equivalent to $R=|J_r|/|J_i|$ where $J_r$ is the reflected current due to the $\\exp(-ikx)$ piece and $J_i$ is the incident current due to the $\\exp(ikx)$ piece.","source":"tunneling.pdf","chunk_id":1}
```

Backslashes appear doubled (`\\exp`) because that's how JSON stores a single backslash; any JSON reader gives you `\exp`.

---

## Requirements

- [Ollama](https://ollama.com/download), running locally (or anywhere reachable with `-host`)
- A model pulled in Ollama. The default is Gemma 4 E4B:

  ```
  ollama pull gemma4:e4b
  ```

- [Go](https://go.dev/dl/) 1.21 or newer, only if you build from source

## Install

Download a binary for your system from the [Releases](../../releases) page, or build from source:

```
git clone https://github.com/<your-username>/overbook.git
cd overbook
go build -o overbook ./main
```

## Usage

```
overbook -in book.pdf
```

```
model=gemma4:e4b host=http://localhost:11434 temp=0.30 pairs=4 chunk-words=800 retries=2 workers=2 math=true
"tunneling": 173 words -> 5 chunks
[1/5] chunk 0: 4 kept, 0 dropped (19.9s)
[2/5] chunk 1: 4 kept, 0 dropped (25.8s)
[3/5] chunk 2: 2 kept, 2 dropped (11.4s)
[4/5] chunk 3: 3 kept, 1 dropped (10.8s)
[5/5] chunk 4: 4 kept, 0 dropped (9.5s)

--- summary ---
model: gemma4:e4b (temp 0.30, 4 pairs/chunk, 800 words/chunk, 2 workers, math true)
chunks: 5 ok, 0 failed
pairs: 17 kept, 3 dropped (85% keep rate)
  dropped 2: mentions the passage
  dropped 1: question references an equation, figure or page
time: 41s total, 7.3 chunks/min, 8.2s per chunk overall, 15.5s average per request
output: tunneling.qa.jsonl (kept), tunneling.dropped.jsonl (dropped), tunneling.summary.json (summary)
```

Run without `-in` and it asks for the file path instead.

### Options

| Flag | Default | Meaning |
|---|---|---|
| `-in` | asks | PDF file to read |
| `-out` | `<name>.qa.jsonl` | output dataset; the dropped and summary files are named after it |
| `-model` | `gemma4:e4b` | Ollama model name (`gemma4` is read as `gemma4:latest`) |
| `-host` | `$OLLAMA_HOST` or `http://localhost:11434` | Ollama address |
| `-temp` | `0.3` | temperature, 0 to 2 |
| `-n` | `4` | question-answer pairs per chunk, 1 to 20 |
| `-chunk-words` | `800` | target words per chunk, 100 to 4000 |
| `-retries` | `2` | retries per chunk on errors or bad JSON, 0 to 10 |
| `-workers` | `2` | chunks processed at once, 1 to 32 |
| `-math` | `true` | LaTeX math in questions and answers; `-math=false` for plain words only (better for novels) |

### Parallel processing

More workers only help if Ollama is allowed to run requests in parallel. Set `OLLAMA_NUM_PARALLEL` before starting Ollama, and match `-workers` to it:

```
OLLAMA_NUM_PARALLEL=4 ollama serve          # Linux / macOS
$env:OLLAMA_NUM_PARALLEL="4"; ollama serve  # Windows PowerShell
overbook -in book.pdf -workers 4
```

With the default (one request at a time), extra workers just queue up. Each parallel request uses extra GPU memory, so lower the number if the model starts spilling onto the CPU (`ollama ps` shows this).

Example, comparing a bigger model into its own folder:

```
overbook -in book.pdf -model gemma4:31b -n 6 -out runs/31b.jsonl
```

### Output files

| File | Contents |
|---|---|
| `<name>.qa.jsonl` | the dataset: one kept pair per line, with `source` and `chunk_id` |
| `<name>.dropped.jsonl` | dropped pairs, each with a `reason` |
| `<name>.summary.json` | the settings used, counts, keep rate, drop reasons and timing |

---

## Choosing a model

Any Ollama chat model works. Some starting points:

| Model | Download | Good for |
|---|---|---|
| `gemma4:e2b` | ~7 GB | weaker hardware, quick tests |
| `gemma4:e4b` (default) | ~10 GB | most laptops, good quality |
| `gemma4:26b` / `gemma4:31b` | 16–20 GB | better questions on a strong GPU |

Bigger models write noticeably better questions but are slower per chunk.

## Why a local model?

- **Free at any scale.** A full book is dozens of model calls; a local model costs nothing per call.
- **Private.** Your documents stay on your machine.
- **Open licenses.** Default models like Gemma 4 are Apache 2.0, so the generated data is free to use for training.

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
- [ ] Benchmarks across cloud GPUs and model sizes
- [ ] Rebuild line breaks from text positions for cleaner extraction
- [ ] Grounding check: catch answers that misuse facts from the chunk
- [ ] EPUB and TXT input
- [ ] Optional cloud backend (OpenAI-compatible APIs)
- [ ] Offer to download a missing model through Ollama's API

## Known limitations

- **Scanned PDFs** (images of pages) contain no text layer and aren't supported yet.
- **Words can run together** during extraction, especially in LaTeX-made PDFs and screenplays. The model copes surprisingly well, but it can occasionally turn glued text (like a page number stuck to a formula) into a wrong fact.
- **Some errors pass every filter**, such as an answer that misuses real numbers from the text. A grounding check is planned.
- **Math mode can produce malformed but balanced LaTeX**, such as a fraction with an empty denominator.
- **Math mode drops text with a single `$`**, so use `-math=false` for books that mention prices.

---

## Responsible use

overbook is a tool; you are responsible for the content you process with it. Only use books and documents you have the right to use for training, such as public-domain works (e.g. [Project Gutenberg](https://www.gutenberg.org)), your own writing, or licensed material. Check your model's license before training on its output.