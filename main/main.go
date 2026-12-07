package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dslipak/pdf"
)

const (
	maxChars = 6000

	minQuestionWords = 5
	minAnswerWords   = 3
)

type Config struct {
	In         string  `json:"in"`
	Out        string  `json:"out"`
	Model      string  `json:"model"`
	Host       string  `json:"host"`
	Temp       float64 `json:"temperature"`
	Pairs      int     `json:"pairs_per_chunk"`
	ChunkWords int     `json:"chunk_words"`
	Retries    int     `json:"retries"`
}

type Summary struct {
	Config        Config         `json:"config"`
	Words         int            `json:"words"`
	Chunks        int            `json:"chunks"`
	ChunksFailed  int            `json:"chunks_failed"`
	Kept          int            `json:"kept"`
	Dropped       int            `json:"dropped"`
	KeepRate      float64        `json:"keep_rate"`
	DropReasons   map[string]int `json:"drop_reasons"`
	TotalSeconds  float64        `json:"total_seconds"`
	SecondsPerChk float64        `json:"seconds_per_chunk"`
	Started       time.Time      `json:"started"`
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Options struct {
	Temperature float64 `json:"temperature"`
}

type PromptRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
	Format   string    `json:"format"`
	Think    bool      `json:"think"`
	Options  Options   `json:"options"`
}

type ChatResponse struct {
	Message Message `json:"message"`
	Error   string  `json:"error"`
}

type TagsResponse struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
}

type QA struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type Record struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Source   string `json:"source"`
	ChunkID  int    `json:"chunk_id"`
}

type Dropped struct {
	Record
	Reason string `json:"reason"`
}

var client = &http.Client{Timeout: 5 * time.Minute}

var (
	bannedPhrases = []string{"the passage", "the text", "the excerpt", "the document"}
	referenceRe   = regexp.MustCompile(`(?i)\b(eq|eqs|equation|equations|fig|figure|page)\b\.?\s*\(?\d+`)
)

func main() {
	cfg := parseFlags()

	if cfg.In == "" {
		fmt.Print("location: ")
		scanner := bufio.NewScanner(os.Stdin)
		if scanner.Scan() {
			cfg.In = strings.Trim(strings.TrimSpace(scanner.Text()), `"'`)
		}
		if cfg.In == "" {
			log.Fatal("no file given (use -in book.pdf)")
		}
	}

	source := filepath.Base(cfg.In)
	base := strings.TrimSuffix(source, filepath.Ext(source))
	if cfg.Out == "" {
		cfg.Out = base + ".qa.jsonl"
	}
	outBase := strings.TrimSuffix(cfg.Out, ".jsonl")
	outBase = strings.TrimSuffix(outBase, ".qa")
	droppedPath := outBase + ".dropped.jsonl"
	summaryPath := outBase + ".summary.json"

	fmt.Printf("model=%s host=%s temp=%.2f pairs=%d chunk-words=%d retries=%d\n",
		cfg.Model, cfg.Host, cfg.Temp, cfg.Pairs, cfg.ChunkWords, cfg.Retries)

	if err := checkModel(cfg.Host, cfg.Model); err != nil {
		log.Fatal(err)
	}

	text, err := readPDF(cfg.In)
	if err != nil {
		log.Fatal(err)
	}

	words := strings.Fields(text)
	if len(words) == 0 {
		log.Fatal("no text found (is this a scanned PDF?)")
	}

	chunks := chunkWords(words, cfg.ChunkWords, cfg.ChunkWords*5/4, maxChars)
	title := titleFromPath(cfg.In)
	fmt.Printf("%q: %d words -> %d chunks\n", title, len(words), len(chunks))

	keptFile, keptW, err := createJSONL(cfg.Out)
	if err != nil {
		log.Fatal(err)
	}
	defer keptFile.Close()
	droppedFile, droppedW, err := createJSONL(droppedPath)
	if err != nil {
		log.Fatal(err)
	}
	defer droppedFile.Close()

	seen := map[string]bool{}
	reasons := map[string]int{}
	kept, dropped, failed := 0, 0, 0
	start := time.Now()

	for i, chunk := range chunks {
		chunkStart := time.Now()
		pairs, err := generatePairs(context.Background(), cfg, chunk, title)
		elapsed := time.Since(chunkStart).Round(100 * time.Millisecond)
		if err != nil {
			failed++
			fmt.Printf("[%d/%d] chunk %d failed after %s: %v\n", i+1, len(chunks), i, elapsed, err)
			continue
		}

		chunkKept := 0
		for _, p := range pairs {
			rec := Record{Question: p.Question, Answer: p.Answer, Source: source, ChunkID: i}
			if reason := checkPair(p, seen); reason != "" {
				dropped++
				reasons[reason]++
				_ = droppedW.Encode(Dropped{Record: rec, Reason: reason})
				continue
			}
			kept++
			chunkKept++
			_ = keptW.Encode(rec)
		}
		fmt.Printf("[%d/%d] chunk %d: %d kept, %d dropped (%s)\n", i+1, len(chunks), i, chunkKept, len(pairs)-chunkKept, elapsed)
	}

	total := time.Since(start)
	sum := Summary{
		Config:        cfg,
		Words:         len(words),
		Chunks:        len(chunks),
		ChunksFailed:  failed,
		Kept:          kept,
		Dropped:       dropped,
		DropReasons:   reasons,
		TotalSeconds:  total.Seconds(),
		SecondsPerChk: total.Seconds() / float64(len(chunks)),
		Started:       start,
	}
	if kept+dropped > 0 {
		sum.KeepRate = float64(kept) / float64(kept+dropped)
	}
	printStats(sum, droppedPath, summaryPath)
	if err := writeSummary(summaryPath, sum); err != nil {
		log.Print(err)
	}
}

func parseFlags() Config {
	var cfg Config
	flag.StringVar(&cfg.In, "in", "", "PDF file to read (asks if empty)")
	flag.StringVar(&cfg.Out, "out", "", "output JSONL file (default <name>.qa.jsonl)")
	flag.StringVar(&cfg.Model, "model", "gemma4:e4b", "Ollama model name")
	flag.StringVar(&cfg.Host, "host", defaultHost(), "Ollama address (default from OLLAMA_HOST)")
	flag.Float64Var(&cfg.Temp, "temp", 0.3, "temperature, 0 to 2")
	flag.IntVar(&cfg.Pairs, "n", 4, "question-answer pairs per chunk, 1 to 20")
	flag.IntVar(&cfg.ChunkWords, "chunk-words", 800, "target words per chunk, 100 to 4000")
	flag.IntVar(&cfg.Retries, "retries", 2, "retries per chunk, 0 to 10")
	flag.Parse()

	cfg.In = strings.Trim(strings.TrimSpace(cfg.In), `"'`)
	cfg.Model = normalizeModel(cfg.Model)
	cfg.Host = normalizeHost(cfg.Host)

	var problems []string
	if cfg.Model == "" {
		problems = append(problems, "-model can't be empty")
	}
	if cfg.Temp < 0 || cfg.Temp > 2 {
		problems = append(problems, "-temp must be between 0 and 2")
	}
	if cfg.Pairs < 1 || cfg.Pairs > 20 {
		problems = append(problems, "-n must be between 1 and 20")
	}
	if cfg.ChunkWords < 100 || cfg.ChunkWords > 4000 {
		problems = append(problems, "-chunk-words must be between 100 and 4000")
	}
	if cfg.Retries < 0 || cfg.Retries > 10 {
		problems = append(problems, "-retries must be between 0 and 10")
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "error:", p)
		}
		os.Exit(2)
	}
	return cfg
}

func defaultHost() string {
	if h := os.Getenv("OLLAMA_HOST"); h != "" {
		return h
	}
	return "http://localhost:11434"
}

func normalizeHost(h string) string {
	h = strings.TrimRight(strings.TrimSpace(h), "/")
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "http://" + h
	}
	h = strings.Replace(h, "://0.0.0.0", "://127.0.0.1", 1)
	return h
}

func normalizeModel(m string) string {
	m = strings.TrimSpace(m)
	if m != "" && !strings.Contains(m, ":") {
		m += ":latest"
	}
	return m
}

func writeSummary(path string, sum Summary) error {
	data, err := json.MarshalIndent(sum, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing summary: %w", err)
	}
	return nil
}

func createJSONL(path string) (*os.File, *json.Encoder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, fmt.Errorf("creating folder for %s: %w", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, nil, fmt.Errorf("creating %s: %w", path, err)
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	return f, enc, nil
}

func printStats(sum Summary, droppedPath, summaryPath string) {
	ok := sum.Chunks - sum.ChunksFailed
	fmt.Printf("\n--- summary ---\n")
	fmt.Printf("model: %s (temp %.2f, %d pairs/chunk, %d words/chunk)\n", sum.Config.Model, sum.Config.Temp, sum.Config.Pairs, sum.Config.ChunkWords)
	fmt.Printf("chunks: %d ok, %d failed\n", ok, sum.ChunksFailed)
	if sum.Kept+sum.Dropped > 0 {
		fmt.Printf("pairs: %d kept, %d dropped (%.0f%% keep rate)\n", sum.Kept, sum.Dropped, 100*sum.KeepRate)
	}
	keys := make([]string, 0, len(sum.DropReasons))
	for k := range sum.DropReasons {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool { return sum.DropReasons[keys[a]] > sum.DropReasons[keys[b]] })
	for _, k := range keys {
		fmt.Printf("  dropped %d: %s\n", sum.DropReasons[k], k)
	}
	if ok > 0 {
		fmt.Printf("time: %s total, %.1fs per chunk\n", time.Duration(sum.TotalSeconds*float64(time.Second)).Round(time.Second), sum.SecondsPerChk)
	}
	fmt.Printf("output: %s (kept), %s (dropped), %s (summary)\n", sum.Config.Out, droppedPath, summaryPath)
}

func checkPair(p QA, seen map[string]bool) string {
	q := strings.TrimSpace(p.Question)
	a := strings.TrimSpace(p.Answer)

	if q == "" || a == "" {
		return "empty question or answer"
	}
	if hasControlChars(q) || hasControlChars(a) {
		return "broken characters (usually bad LaTeX escapes)"
	}
	lq, la := strings.ToLower(q), strings.ToLower(a)
	for _, phrase := range bannedPhrases {
		if strings.Contains(lq, phrase) || strings.Contains(la, phrase) {
			return "mentions " + phrase
		}
	}
	if referenceRe.MatchString(q) {
		return "question references an equation, figure or page"
	}
	if len(strings.Fields(q)) < minQuestionWords {
		return "question too short"
	}
	if len(strings.Fields(a)) < minAnswerWords {
		return "answer too short"
	}
	key := normalize(q)
	if seen[key] {
		return "duplicate question"
	}
	seen[key] = true
	return ""
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func normalize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func generatePairs(ctx context.Context, cfg Config, chunk []string, title string) ([]QA, error) {
	var lastErr error
	for attempt := 0; attempt <= cfg.Retries; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		content, err := SendRequest(ctx, cfg, chunk, title)
		if err != nil {
			lastErr = err
			continue
		}
		pairs, err := parsePairs(content)
		if err != nil {
			lastErr = err
			continue
		}
		return pairs, nil
	}
	return nil, lastErr
}

func parsePairs(content string) ([]QA, error) {
	var parsed struct {
		Pairs []QA `json:"pairs"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return nil, fmt.Errorf("model reply was not valid JSON: %w", err)
	}
	if len(parsed.Pairs) == 0 {
		return nil, errors.New("model reply had no pairs")
	}
	return parsed.Pairs, nil
}

func readPDF(path string) (string, error) {
	r, err := pdf.Open(path)
	if err != nil {
		return "", fmt.Errorf("opening PDF: %w", err)
	}

	b, err := r.GetPlainText()
	if err != nil {
		return "", fmt.Errorf("reading text: %w", err)
	}

	var buf bytes.Buffer
	if _, err := buf.ReadFrom(b); err != nil {
		return "", fmt.Errorf("reading text: %w", err)
	}
	return buf.String(), nil
}

func chunkWords(words []string, size, maxSize, maxChars int) [][]string {
	var chunks [][]string
	chunk := make([]string, 0, maxSize)
	chars := 0

	flush := func() {
		if len(chunk) > 0 {
			chunks = append(chunks, chunk)
			chunk = make([]string, 0, maxSize)
			chars = 0
		}
	}

	for _, word := range words {
		for _, w := range splitLong(word, maxChars) {
			if chars+len(w)+1 > maxChars {
				flush()
			}
			chunk = append(chunk, w)
			chars += len(w) + 1
			if (len(chunk) >= size && endsSentence(w)) || len(chunk) >= maxSize {
				flush()
			}
		}
	}
	flush()
	return chunks
}

func splitLong(word string, maxChars int) []string {
	if len(word) <= maxChars {
		return []string{word}
	}
	var parts []string
	runes := []rune(word)
	for len(runes) > 0 {
		n := 0
		end := 0
		for end < len(runes) && n+len(string(runes[end])) <= maxChars {
			n += len(string(runes[end]))
			end++
		}
		if end == 0 {
			end = 1
		}
		parts = append(parts, string(runes[:end]))
		runes = runes[end:]
	}
	return parts
}

func endsSentence(word string) bool {
	w := strings.TrimRight(word, `"')]”’`)
	if w == "" {
		return false
	}
	switch w[len(w)-1] {
	case '.', '!', '?':
		return true
	}
	return false
}

func titleFromPath(path string) string {
	name := filepath.Base(path)
	name = strings.TrimSuffix(name, filepath.Ext(name))
	name = strings.NewReplacer("-", " ", "_", " ").Replace(name)
	return strings.Join(strings.Fields(name), " ")
}

func constructPrompt(chunk []string, title string, n int) string {
	return `Write ` + strconv.Itoa(n) + ` question-answer pairs about the passage below, which comes from "` + title + `".

Rules:
- Use ONLY facts stated in the passage.
- Each question must make sense on its own. Never say "the passage", "the text", "the excerpt" or "the document".
- Never refer to equation, figure or page numbers.
- Name the work in the question when the question would be unclear without it, e.g. "In ` + title + `, why does ...?"
- Ask about one thing per question.
- Each answer must directly answer its question. If the passage does not give the answer, do not ask that question.
- Do not ask questions whose answer is an equation, a formula or the result of a calculation. Ask about ideas, causes, effects and how things work instead.
- Do not use LaTeX. Write any math in plain words.
- Write questions in plain, natural English, the way a teacher would ask them.
- Keep answers short: one or two sentences.
- Mix question types: factual, why/how, and inference.

Reply with JSON only, in exactly this shape:
{"pairs": [{"question": "...", "answer": "..."}]}

PASSAGE:
` + strings.Join(chunk, " ")
}

func jsonRequest(prompt, model string, stream bool, format string, think bool, temperature float64) ([]byte, error) {
	promptreq := PromptRequest{
		Model:    model,
		Messages: []Message{{Role: "user", Content: prompt}},
		Stream:   stream,
		Format:   format,
		Think:    think,
		Options:  Options{Temperature: temperature},
	}

	jsonData, err := json.Marshal(promptreq)
	if err != nil {
		return nil, fmt.Errorf("marshaling JSON: %w", err)
	}
	return jsonData, nil
}

func checkModel(url, model string) error {
	resp, err := client.Get(url + "/api/tags")
	if err != nil {
		return fmt.Errorf("cannot reach Ollama at %s (is it running?): %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama /api/tags returned %s", resp.Status)
	}

	var tags TagsResponse
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return fmt.Errorf("reading model list: %w", err)
	}
	for _, m := range tags.Models {
		if m.Name == model {
			return nil
		}
	}
	return fmt.Errorf("model %q not found. Run: ollama pull %s", model, model)
}

func SendRequest(ctx context.Context, cfg Config, chunk []string, title string) (string, error) {
	jsonReq, err := jsonRequest(constructPrompt(chunk, title, cfg.Pairs), cfg.Model, false, "json", false, cfg.Temp)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Host+"/api/chat", bytes.NewReader(jsonReq))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request to Ollama failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ollama returned %s: %s", resp.Status, body)
	}

	var chatResp ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("decoding response: %w", err)
	}
	if chatResp.Error != "" {
		return "", fmt.Errorf("ollama error: %s", chatResp.Error)
	}
	return chatResp.Message.Content, nil
}
