package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dslipak/pdf"
)

const (
	chunkSize = 800
	maxChunk  = 1000
	maxChars  = 6000

	ollamaURL = "http://localhost:11434"
	model     = "gemma4:e4b"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type PromptRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
	Format   string    `json:"format"`
	Think    bool      `json:"think"`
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

var client = &http.Client{Timeout: 5 * time.Minute}

func main() {
	fmt.Print("location: ")

	scanner := bufio.NewScanner(os.Stdin)
	var location string
	if scanner.Scan() {
		location = scanner.Text()
	}
	location = strings.Trim(strings.TrimSpace(location), `"'`)
	if location == "" {
		log.Fatal("no file given")
	}

	if err := checkModel(ollamaURL, model); err != nil {
		log.Fatal(err)
	}

	text, err := readPDF(location)
	if err != nil {
		log.Fatal(err)
	}

	words := strings.Fields(text)
	if len(words) == 0 {
		log.Fatal("no text found (is this a scanned PDF?)")
	}

	chunks := chunkWords(words, chunkSize, maxChunk, maxChars)
	title := titleFromPath(location)
	fmt.Printf("%q: %d words -> %d chunks\n", title, len(words), len(chunks))

	content, err := SendRequest(context.Background(), ollamaURL, chunks[0], title, model)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(content)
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

func constructPrompt(chunk []string, title string) string {
	return `Write 4 question-answer pairs about the passage below, which comes from "` + title + `".

Rules:
- Use ONLY facts stated in the passage.
- Each question must make sense on its own. Never say "the passage" or "the text".
- Name the work in the question when the question would be unclear without it, e.g. "In ` + title + `, why does ...?"
- Each answer must directly answer its question. If the passage does not give the answer, do not ask that question.
- Write questions in plain, natural English, the way a teacher would ask them.
- Keep answers short: one or two sentences.
- Mix question types: factual, why/how, and inference.

Reply with JSON only, in exactly this shape:
{"pairs": [{"question": "...", "answer": "..."}]}

PASSAGE:
` + strings.Join(chunk, " ")
}

func jsonRequest(prompt, model string, stream bool, format string, think bool) ([]byte, error) {
	promptreq := PromptRequest{
		Model:    model,
		Messages: []Message{{Role: "user", Content: prompt}},
		Stream:   stream,
		Format:   format,
		Think:    think,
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

func SendRequest(ctx context.Context, url string, chunk []string, title, model string) (string, error) {
	jsonReq, err := jsonRequest(constructPrompt(chunk, title), model, false, "json", false)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/api/chat", bytes.NewReader(jsonReq))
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
