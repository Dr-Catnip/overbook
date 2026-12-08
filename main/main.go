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
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/dslipak/pdf"
)

const (
	maxChars = 6000

	minQuestionWords = 5
	minAnswerWords   = 3
)

func defaultHost() string {
	if h := os.Getenv("OLLAMA_HOST"); h != "" {
		return h
	}
	return "http://localhost:11434"
}

func normalizeModel(m string) string {
	m = strings.TrimSpace(m)
	if m != "" && !strings.Contains(m, ":") {
		m += ":latest"
	}
	return m
}

func normalizeHost(h string) string {
	h = strings.TrimRight(strings.TrimSpace(h), "/")
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "http://" + h
	}
	h = strings.Replace(h, "://0.0.0.0", "://127.0.0.1", 1)
	return h
}

type Config struct {
	In         string  `json:"in"`
	Out        string  `json:"out"`
	Model      string  `json:"model"`
	Host       string  `json:"host"`
	Temp       float64 `json:"temperature"`
	Pairs      int     `json:"pairs_per_chunk"`
	ChunkWords int     `json:"chunk_words"`
	Retries    int     `json:"retries"`
	Workers    int     `json:"workers"`
	Math       bool    `json:"math"`
}

func parseFlags() (Config, error) {
	var cfg Config
	flag.StringVar(&cfg.In, "in", "", "PDF file to read (asks if empty)")
	flag.StringVar(&cfg.Out, "out", "", "output JSONL file (default <name>.qa.jsonl)")
	flag.StringVar(&cfg.Model, "model", "gemma4:e4b", "Ollama model name")
	flag.StringVar(&cfg.Host, "host", defaultHost(), "Ollama address (default from OLLAMA_HOST)")
	flag.Float64Var(&cfg.Temp, "temp", 0.3, "temperature, 0 to 2")
	flag.IntVar(&cfg.Pairs, "n", 4, "question-answer pairs per chunk, 1 to 20")
	flag.IntVar(&cfg.ChunkWords, "chunk-words", 800, "target words per chunk, 100 to 4000")
	flag.IntVar(&cfg.Retries, "retries", 2, "retries per chunk, 0 to 10")
	flag.IntVar(&cfg.Workers, "workers", 2, "chunks processed at once, 1 to 32 (match OLLAMA_NUM_PARALLEL)")
	flag.BoolVar(&cfg.Math, "math", true, "allow LaTeX math in questions and answers (-math=false for plain words only)")
	flag.Parse()

	cfg.In = strings.Trim(strings.TrimSpace(cfg.In), `"'`)
	cfg.Model = normalizeModel(cfg.Model)
	cfg.Host = normalizeHost(cfg.Host)

	var errs []error
	if cfg.Model == "" {
		errs = append(errs, errors.New("-model can't be empty"))
	}
	if cfg.Temp < 0 || cfg.Temp > 2 {
		errs = append(errs, errors.New("-temp must be between 0 and 2"))
	}
	if cfg.Pairs < 1 || cfg.Pairs > 20 {
		errs = append(errs, errors.New("-n must be between 1 and 20"))
	}
	if cfg.ChunkWords < 100 || cfg.ChunkWords > 4000 {
		errs = append(errs, errors.New("-chunk-words must be between 100 and 4000"))
	}
	if cfg.Retries < 0 || cfg.Retries > 10 {
		errs = append(errs, errors.New("-retries must be between 0 and 10"))
	}
	if cfg.Workers < 1 || cfg.Workers > 32 {
		errs = append(errs, errors.New("-workers must be between 1 and 32"))
	}
	if cfg.Host == "http://" {
		errs = append(errs, errors.New("no host given (use -host http://localhost:11434)"))
	}

	return cfg, errors.Join(errs...)
}

var client = &http.Client{Timeout: 5 * time.Minute}

type TagsResponse struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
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

type job struct {
	id    int
	chunk []string
}

type QA struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type result struct {
	id      int
	pairs   []QA
	err     error
	elapsed time.Duration
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func repairEscapes(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			b.WriteString(`\\`)
			continue
		}
		next := s[i+1]
		switch {
		case next == '\\' || next == '"' || next == '/':
			b.WriteByte(c)
			b.WriteByte(next)
			i++
		case strings.IndexByte("bfnrt", next) >= 0 && !(i+2 < len(s) && isASCIILetter(s[i+2])):
			b.WriteByte(c)
			b.WriteByte(next)
			i++
		case next == 'u' && i+5 < len(s) && isHex(s[i+2:i+6]):
			b.WriteByte(c)
			b.WriteByte(next)
			i++
		default:
			b.WriteString(`\\`)
		}
	}
	return b.String()
}

func parsePairs(content string, math bool) ([]QA, error) {
	var parsed struct {
		Pairs []QA `json:"pairs"`
	}
	text := content
	if math {
		text = repairEscapes(content)
	}
	err := json.Unmarshal([]byte(text), &parsed)
	if err != nil && math {
		err = json.Unmarshal([]byte(content), &parsed)
	}
	if err != nil {
		return nil, fmt.Errorf("model reply was not valid JSON: %w", err)
	}
	if len(parsed.Pairs) == 0 {
		return nil, errors.New("model reply had no pairs")
	}
	return parsed.Pairs, nil
}

const plainMathRules = `- Do not ask questions whose answer is an equation, a formula or the result of a calculation. Ask about ideas, causes, effects and how things work instead.
- Do not use LaTeX. Write any math in plain words.`

const latexMathRules = `- Write math in LaTeX inside $...$, for example $E = mc^2$.
- Inside the JSON strings, write every LaTeX backslash as a double backslash, for example $\\frac{a}{b}$.
- Copy formulas exactly as they appear in the passage. Do not derive, simplify or calculate new ones.
- If a formula in the passage looks garbled or incomplete, ask about the idea behind it instead of the formula itself.`

func constructPrompt(chunk []string, title string, n int, math bool) string {
	mathRules := plainMathRules
	if math {
		mathRules = latexMathRules
	}
	return `Write ` + strconv.Itoa(n) + ` question-answer pairs about the passage below, which comes from "` + title + `".

Rules:
- Use ONLY facts stated in the passage.
- Each question must make sense on its own. Never say "the passage", "the text", "the excerpt" or "the document".
- Never refer to equation, figure or page numbers.
- Name the work in the question when the question would be unclear without it, e.g. "In ` + title + `, why does ...?"
- Ask about one thing per question.
- Each answer must directly answer its question. If the passage does not give the answer, do not ask that question.
` + mathRules + `
- Write questions in plain, natural English, the way a teacher would ask them.
- Keep answers short: one or two sentences.
- Mix question types: factual, why/how, and inference.

Reply with JSON only, in exactly this shape:
{"pairs": [{"question": "...", "answer": "..."}]}

PASSAGE:
` + strings.Join(chunk, " ")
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

func SendRequest(ctx context.Context, cfg Config, chunk []string, title string) (string, error) {
	jsonReq, err := jsonRequest(constructPrompt(chunk, title, cfg.Pairs, cfg.Math), cfg.Model, false, "json", false, cfg.Temp)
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

func generatePairs(ctx context.Context, cfg Config, chunk []string, title string) ([]QA, error) {
	var lastErr error
	for attempt := 0; attempt <= cfg.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(time.Duration(attempt) * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		content, err := SendRequest(ctx, cfg, chunk, title)
		if err != nil {
			lastErr = err
			continue
		}
		pairs, err := parsePairs(content, cfg.Math)
		if err != nil {
			lastErr = err
			continue
		}
		return pairs, nil
	}
	return nil, lastErr
}

func worker(ctx context.Context, cfg Config, title string, jobs <-chan job, results chan<- result, wg *sync.WaitGroup) {
	defer wg.Done()
	for j := range jobs {
		start := time.Now()
		pairs, err := generatePairs(ctx, cfg, j.chunk, title)
		results <- result{id: j.id, pairs: pairs, err: err, elapsed: time.Since(start)}
	}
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

var (
	bannedPhrases = []string{"the passage", "the text", "the excerpt", "the document"}
	referenceRe   = regexp.MustCompile(`(?i)\b(eq|eqs|equation|equations|fig|figure|page)\b\.?\s*\(?\d+`)
)

func checkPair(p QA, seen map[string]bool, math bool) string {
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
	if math && (!balancedLatex(q) || !balancedLatex(a)) {
		return "broken LaTeX (unbalanced $ or braces)"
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

func balancedLatex(s string) bool {
	dollars, depth := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '$':
			dollars++
		case '{':
			depth++
		case '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return dollars%2 == 0 && depth == 0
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
	AvgChunkSecs  float64        `json:"avg_chunk_seconds"`
	ChunksPerMin  float64        `json:"chunks_per_minute"`
	Interrupted   bool           `json:"interrupted"`
	Started       time.Time      `json:"started"`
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

func printStats(sum Summary, droppedPath, summaryPath string) {
	ok := sum.Chunks - sum.ChunksFailed
	fmt.Printf("\n--- summary ---\n")
	fmt.Printf("model: %s (temp %.2f, %d pairs/chunk, %d words/chunk, %d workers, math %t)\n", sum.Config.Model, sum.Config.Temp, sum.Config.Pairs, sum.Config.ChunkWords, sum.Config.Workers, sum.Config.Math)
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
		fmt.Printf("time: %s total, %.1f chunks/min, %.1fs per chunk overall, %.1fs average per request\n",
			time.Duration(sum.TotalSeconds*float64(time.Second)).Round(time.Second), sum.ChunksPerMin, sum.SecondsPerChk, sum.AvgChunkSecs)
	}
	fmt.Printf("output: %s (kept), %s (dropped), %s (summary)\n", sum.Config.Out, droppedPath, summaryPath)
}

func main() {
	cfg, err := parseFlags()

	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	if cfg.In == "" {
		fmt.Print("location: ")
		scanner := bufio.NewScanner(os.Stdin)
		if scanner.Scan() {
			cfg.In = strings.Trim(strings.TrimSpace(scanner.Text()), `"'`)
		}
		if cfg.In == "" {
			fmt.Fprintln(os.Stderr, "no file given (use -in book.pdf)")
			os.Exit(2)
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

	fmt.Printf("model=%s host=%s temp=%.2f pairs=%d chunk-words=%d retries=%d workers=%d math=%t\n",
		cfg.Model, cfg.Host, cfg.Temp, cfg.Pairs, cfg.ChunkWords, cfg.Retries, cfg.Workers, cfg.Math)

	if err := checkModel(cfg.Host, cfg.Model); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	text, err := readPDF(cfg.In)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	words := strings.Fields(text)
	if len(words) == 0 {
		fmt.Fprintln(os.Stderr, "error: no text found (is this a scanned PDF?)")
		os.Exit(1)
	}

	chunks := chunkWords(words, cfg.ChunkWords, cfg.ChunkWords*5/4, maxChars)
	title := titleFromPath(cfg.In)
	fmt.Printf("%q: %d words -> %d chunks\n", title, len(words), len(chunks))

	keptFile, keptW, err := createJSONL(cfg.Out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	defer keptFile.Close()
	droppedFile, droppedW, err := createJSONL(droppedPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	defer droppedFile.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	jobs := make(chan job)
	results := make(chan result)

	go func() {
		defer close(jobs)
		for i, c := range chunks {
			select {
			case jobs <- job{id: i, chunk: c}:
			case <-ctx.Done():
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < cfg.Workers; w++ {
		wg.Add(1)
		go worker(ctx, cfg, title, jobs, results, &wg)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	seen := map[string]bool{}
	reasons := map[string]int{}
	kept, dropped, failed := 0, 0, 0
	var chunkTime time.Duration
	pending := map[int]result{}
	next, done, processed := 0, 0, 0
	start := time.Now()

	for r := range results {
		done++
		chunkTime += r.elapsed
		pending[r.id] = r

		for {
			res, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			next++

			elapsed := res.elapsed.Round(100 * time.Millisecond)
			if res.err != nil && ctx.Err() != nil {
				continue
			}
			processed++
			if res.err != nil {
				failed++
				fmt.Printf("[%d/%d] chunk %d failed after %s: %v\n", done, len(chunks), res.id, elapsed, res.err)
				continue
			}

			chunkKept := 0
			for _, p := range res.pairs {
				rec := Record{Question: p.Question, Answer: p.Answer, Source: source, ChunkID: res.id}
				if reason := checkPair(p, seen, cfg.Math); reason != "" {
					dropped++
					reasons[reason]++
					if err := droppedW.Encode(Dropped{Record: rec, Reason: reason}); err != nil {
						fmt.Fprintln(os.Stderr, "error: writing", droppedPath+":", err)
						os.Exit(1)
					}
					continue
				}
				kept++
				chunkKept++
				if err := keptW.Encode(rec); err != nil {
					fmt.Fprintln(os.Stderr, "error: writing", cfg.Out+":", err)
					os.Exit(1)
				}
			}
			fmt.Printf("[%d/%d] chunk %d: %d kept, %d dropped (%s)\n", done, len(chunks), res.id, chunkKept, len(res.pairs)-chunkKept, elapsed)
		}
	}

	total := time.Since(start)
	interrupted := ctx.Err() != nil
	if interrupted {
		fmt.Printf("\ninterrupted: saved %d of %d chunks\n", processed, len(chunks))
	}
	sum := Summary{
		Config:       cfg,
		Words:        len(words),
		Chunks:       processed,
		ChunksFailed: failed,
		Kept:         kept,
		Dropped:      dropped,
		DropReasons:  reasons,
		TotalSeconds: total.Seconds(),
		Interrupted:  interrupted,
		Started:      start,
	}
	if processed > 0 {
		sum.SecondsPerChk = total.Seconds() / float64(processed)
		sum.AvgChunkSecs = chunkTime.Seconds() / float64(done)
		sum.ChunksPerMin = float64(processed) / total.Minutes()
	}
	if kept+dropped > 0 {
		sum.KeepRate = float64(kept) / float64(kept+dropped)
	}
	printStats(sum, droppedPath, summaryPath)
	if err := writeSummary(summaryPath, sum); err != nil {
		log.Print(err)
	}

	if interrupted {
		os.Exit(130)
	}
	if failed > 0 {
		os.Exit(1)
	}
}
