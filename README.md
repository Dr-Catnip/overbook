# overbook

**Turn books and PDFs into question-answer datasets for AI training, using a local open-source model.**

overbook reads a book, splits it into sentence-aware chunks, and asks a locally running LLM (via [Ollama](https://ollama.com)) to write question-answer pairs grounded in each chunk. Everything runs on your own machine: no API keys, no per-request costs, and your documents never leave your computer.

Written in Go, so it builds to a single binary.

---

## How it works

```
 PDF ──► extract text ──► split into chunks ──► local LLM (Ollama) ──► question-answer pairs
```

1. **Extract:** reads the PDF's text in pure Go (no external tools like poppler needed).
2. **Chunk:** splits the text into pieces of about 800–1,000 words, ending on a sentence boundary (`.` `!` `?`, including closing quotes and brackets). Hard caps on both words and characters (6,000) keep every chunk inside the model's context window, even for scripts without punctuation or badly extracted PDFs where words run together.
3. **Generate:** sends each chunk to a local model with a prompt that keeps questions grounded in the text, self-contained, and varied (factual, why/how, inference). The model replies in structured JSON.
4. **Validate:** checks that Ollama is running and the model is installed before starting, and reports clear errors instead of crashing.

### Example output

From the first chunk of a 25-page physics chapter on quantum tunneling (`gemma4:e4b`):

```json
{
  "pairs": [
    {
      "question": "In quantum tunneling, what is the definition of the transmission coefficient?",
      "answer": "The transmission coefficient is the ratio of the current density emerging from a barrier to the current density incident on the barrier."
    },
    {
      "question": "How does the inherent sensitivity of the tunneling process manifest in nature?",
      "answer": "The tunneling process controls phenomena such as radioactive alpha decay, where a factor of three increase in released energy causes a $10^{20}$-fold increase in the alpha decay rate."
    },
    {
      "question": "According to the process described, what must the wavefunction have in order for a non-vanishing current density to be produced?",
      "answer": "The wavefunction must have a position-dependent phase."
    }
  ]
}
```

---

## Requirements

- [Go](https://go.dev/dl/) 1.21 or newer
- [Ollama](https://ollama.com/download), running locally
- A model pulled in Ollama. The default is Gemma 4 E4B:

  ```
  ollama pull gemma4:e4b
  ```

## Usage

```
git clone https://github.com/<your-username>/overbook.git
cd overbook
go run ./main
```

Then enter the path to a PDF when prompted:

```
location: C:\Users\you\Downloads\tunneling.pdf
"tunneling": 173 words -> 5 chunks
```

The model name and Ollama address are set as constants at the top of `main.go`.

---

## Why a local model?

- **Free at any scale.** A full book is dozens of model calls; a local model costs nothing per call.
- **Private.** Your documents stay on your machine.
- **Open licenses.** Default models like Gemma 4 are Apache 2.0, so the generated data is free to use for training.

## Choosing a model

Any Ollama chat model works. Some starting points:

| Model | Download | Good for |
|---|---|---|
| `gemma4:e2b` | ~7 GB | weaker hardware, quick tests |
| `gemma4:e4b` (default) | ~10 GB | most laptops, good quality |
| Larger Qwen or Gemma models | 16 GB+ | better questions on a strong GPU |

Bigger models write noticeably better questions but are slower per chunk.

---

## Roadmap

- [x] PDF text extraction
- [x] Sentence-aware chunking
- [x] Ollama integration with JSON output
- [ ] Parse and save all chunks to JSONL
- [ ] Concurrent processing with a goroutine worker pool
- [ ] Quality filters: drop unanswered, duplicate, or "the passage says…" pairs
- [ ] Rebuild line breaks from text positions for cleaner extraction
- [ ] EPUB and TXT input
- [ ] Command-line flags (model, chunk size, pairs per chunk, output file)
- [ ] Optional cloud backend (OpenAI-compatible APIs)
- [ ] Offer to download a missing model through Ollama's API

## Known limitations

- **Scanned PDFs** (images of pages) contain no text layer and aren't supported yet.
- **Line breaks can be lost** during extraction, so some words at line boundaries get joined. This is most visible in screenplays and formatted text.
- **Small models occasionally break prompt rules**, such as mentioning "the passage." A filtering step is planned.

---

## Responsible use

overbook is a tool; you are responsible for the content you process with it. Only use books and documents you have the right to use for training, such as public-domain works (e.g. [Project Gutenberg](https://www.gutenberg.org)), your own writing, or licensed material. Check your model's license before training on its output.
