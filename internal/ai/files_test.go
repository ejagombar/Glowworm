package ai

import (
	"encoding/base64"
	"strings"
	"testing"
)

// A PDF sent with a request reaches each provider in the shape it reads.
func TestFilesInRequests(t *testing.T) {
	pdf := File{Name: "May.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 test")}
	b64 := base64.StdEncoding.EncodeToString(pdf.Data)
	req := func() *StructuredRequest {
		return &StructuredRequest{Capability: "schema_naming", PromptJSON: map[string]any{"x": 1}, Files: []File{pdf}}
	}
	t.Run("openai", func(t *testing.T) {
		var got string
		srv := serve(t, func(string) string {
			return `{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`
		}, &got)
		defer srv.Close()
		if _, _, err := (&OpenAI{APIKey: "k", BaseURL: srv.URL}).CompleteStructured(req()); err != nil {
			t.Fatal(err)
		}
		expectContains(t, got, `"type":"file"`, `"filename":"May.pdf"`, `"file_data":"data:application/pdf;base64,`+b64+`"`, `"type":"text"`)
	})
	t.Run("anthropic", func(t *testing.T) {
		var got string
		srv := serve(t, func(string) string { return `{"content":[{"type":"text","text":"{\"ok\":true}"}]}` }, &got)
		defer srv.Close()
		if _, _, err := (&Anthropic{APIKey: "k", BaseURL: srv.URL}).CompleteStructured(req()); err != nil {
			t.Fatal(err)
		}
		expectContains(t, got, `"type":"document"`, `"media_type":"application/pdf"`, `"data":"`+b64+`"`)
	})
	t.Run("gemini", func(t *testing.T) {
		var got string
		srv := serve(t, func(string) string {
			return `{"candidates":[{"content":{"parts":[{"text":"{\"ok\":true}"}]}}]}`
		}, &got)
		defer srv.Close()
		if _, _, err := (&Gemini{APIKey: "k", BaseURL: srv.URL}).CompleteStructured(req()); err != nil {
			t.Fatal(err)
		}
		expectContains(t, got, `"inline_data":{"data":"`+b64+`","mime_type":"application/pdf"}`)
	})
	t.Run("ollama", func(t *testing.T) {
		if _, _, err := (&Ollama{BaseURL: "http://127.0.0.1:1"}).CompleteStructured(req()); err == nil {
			t.Fatal("Ollama took a PDF")
		}
	})
}

func TestSupportsPDF(t *testing.T) {
	for _, c := range []struct {
		provider, model string
		want            bool
	}{
		{"anthropic", "claude-sonnet-4-5", true},
		{"anthropic", "claude-3-5-haiku-latest", true},
		{"anthropic", "claude-3-haiku-20240307", false},
		{"google", "gemini-2.5-flash", true},
		{"google", "text-embedding-004", false},
		{"google", "gemini-embedding-001", false},
		{"openai", "gpt-4o-mini", true},
		{"openai", "gpt-4o-audio-preview", false},
		{"openai", "gpt-3.5-turbo", false},
		{"openrouter", "anthropic/claude-3.5-sonnet", true},
		{"openrouter", "deepseek/deepseek-chat", false},
		{"ollama", "llama3.2", false},
	} {
		if got := SupportsPDF(c.provider, c.model); got != c.want {
			t.Errorf("SupportsPDF(%s, %s) = %v", c.provider, c.model, got)
		}
	}
}

// Ollama cuts a prompt longer than its default context from the start
// without a word, so a long one (a statement's text) asks for room.
func TestOllamaOptions(t *testing.T) {
	if o := ollamaOptions("short", 4000); o["num_ctx"] != nil {
		t.Errorf("short prompt: %v", o)
	}
	o := ollamaOptions(strings.Repeat("x", 60_000), 8192)
	if o["num_ctx"] != 32768 || o["num_predict"] != 8192 {
		t.Errorf("long prompt: %v", o)
	}
}
