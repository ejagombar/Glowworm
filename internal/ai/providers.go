package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type OpenAI struct {
	BaseURL      string
	APIKey       string
	Model        string
	ExtraHeaders map[string]string
}

func (p *OpenAI) Name() string { return "openai" }

func (p *OpenAI) headers() map[string]string {
	h := map[string]string{
		"Authorization": "Bearer " + p.APIKey,
	}
	for k, v := range p.ExtraHeaders {
		h[k] = v
	}
	return h
}

func (p *OpenAI) CompleteStructured(req *StructuredRequest) (string, *Usage, error) {
	if p.APIKey == "" {
		return "", nil, &ErrUnavailable{Reason: "no API key configured"}
	}
	base := p.BaseURL
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	base = strings.TrimRight(base, "/") // "…/v1/" + "/chat/completions" would 404
	model := p.Model
	if model == "" {
		model = "gpt-4o-mini"
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	sys, _ := turnsFor(req, "")
	if req.MaxTokens == 0 {
		req.MaxTokens = 4000
	}
	return retry(func(feedback string) (string, *Usage, error) {
		_, turns := turnsFor(req, feedback)
		msgs := make([]map[string]any, 0, len(turns)+1)
		if sys != "" {
			msgs = append(msgs, map[string]any{"role": "system", "content": sys})
		}
		withFiles := lastUser(turns)
		for i, m := range turns {
			if i != withFiles || len(req.Files) == 0 {
				msgs = append(msgs, map[string]any{"role": m.Role, "content": m.Content})
				continue
			}
			parts := []map[string]any{{"type": "text", "text": m.Content}}
			for _, f := range req.Files {
				parts = append(parts, map[string]any{"type": "file", "file": map[string]any{
					"filename": f.Name, "file_data": "data:" + f.MIME + ";base64," + f.base64(),
				}})
			}
			msgs = append(msgs, map[string]any{"role": m.Role, "content": parts})
		}
		body := map[string]any{
			"model":           model,
			"messages":        msgs,
			"temperature":     0,
			"max_tokens":      req.MaxTokens,
			"response_format": map[string]string{"type": "json_object"},
		}
		var resp struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := postJSON(ctx, base+"/chat/completions", p.headers(), body, &resp); err != nil {
			return "", nil, err
		}
		if len(resp.Choices) == 0 {
			return "", nil, &ErrUnavailable{Reason: "empty completion"}
		}
		out, err := extractJSON(resp.Choices[0].Message.Content)
		if err != nil {
			return "", nil, err
		}
		return out, &Usage{PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens, Model: model}, nil
	}, validJSON)
}

func validJSON(s string) error {
	var v any
	return json.Unmarshal([]byte(s), &v)
}

type Anthropic struct {
	APIKey  string
	Model   string
	BaseURL string
}

func (p *Anthropic) Name() string { return "anthropic" }

func (p *Anthropic) CompleteStructured(req *StructuredRequest) (string, *Usage, error) {
	if p.APIKey == "" {
		return "", nil, &ErrUnavailable{Reason: "no API key configured"}
	}
	model := p.Model
	if model == "" {
		model = "claude-3-5-haiku-latest"
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	sys, _ := turnsFor(req, "")
	if req.MaxTokens == 0 {
		req.MaxTokens = 4000
	}
	return retry(func(feedback string) (string, *Usage, error) {
		_, turns := turnsFor(req, feedback)
		msgs := make([]map[string]any, 0, len(turns))
		withFiles := lastUser(turns)
		for i, m := range turns {
			if i != withFiles || len(req.Files) == 0 {
				msgs = append(msgs, map[string]any{"role": m.Role, "content": m.Content})
				continue
			}
			var parts []map[string]any
			for _, f := range req.Files {
				parts = append(parts, map[string]any{"type": "document", "source": map[string]any{
					"type": "base64", "media_type": f.MIME, "data": f.base64(),
				}})
			}
			parts = append(parts, map[string]any{"type": "text", "text": m.Content})
			msgs = append(msgs, map[string]any{"role": m.Role, "content": parts})
		}
		body := map[string]any{
			"model":       model,
			"max_tokens":  req.MaxTokens,
			"temperature": 0,
			"messages":    msgs,
		}
		if sys != "" {
			body["system"] = sys
		}
		var resp struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		base := p.BaseURL
		if base == "" {
			base = "https://api.anthropic.com"
		}
		if err := postJSON(ctx, strings.TrimRight(base, "/")+"/v1/messages", map[string]string{
			"x-api-key":         p.APIKey,
			"anthropic-version": "2023-06-01",
		}, body, &resp); err != nil {
			return "", nil, err
		}
		var text strings.Builder
		for _, c := range resp.Content {
			if c.Type == "text" {
				text.WriteString(c.Text)
			}
		}
		out, err := extractJSON(text.String())
		if err != nil {
			return "", nil, err
		}
		return out, &Usage{PromptTokens: resp.Usage.InputTokens, CompletionTokens: resp.Usage.OutputTokens, Model: model}, nil
	}, validJSON)
}

type Gemini struct {
	APIKey  string
	Model   string
	BaseURL string
}

func (p *Gemini) Name() string { return "google" }

func (p *Gemini) CompleteStructured(req *StructuredRequest) (string, *Usage, error) {
	if p.APIKey == "" {
		return "", nil, &ErrUnavailable{Reason: "no API key configured"}
	}
	model := p.Model
	if model == "" {
		model = "gemini-2.0-flash"
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	sys, _ := turnsFor(req, "")
	if req.MaxTokens == 0 {
		req.MaxTokens = 4000
	}
	return retry(func(feedback string) (string, *Usage, error) {
		_, turns := turnsFor(req, feedback)
		contents := make([]map[string]any, 0, len(turns))
		withFiles := lastUser(turns)
		for i, m := range turns {
			role := "user"
			if m.Role == "assistant" {
				role = "model"
			}
			parts := []map[string]any{}
			if i == withFiles {
				for _, f := range req.Files {
					parts = append(parts, map[string]any{"inline_data": map[string]any{"mime_type": f.MIME, "data": f.base64()}})
				}
			}
			parts = append(parts, map[string]any{"text": m.Content})
			contents = append(contents, map[string]any{"role": role, "parts": parts})
		}
		body := map[string]any{
			"contents": contents,
			"generationConfig": map[string]any{
				"temperature":      0,
				"maxOutputTokens":  req.MaxTokens,
				"responseMimeType": "application/json",
			},
		}
		if sys != "" {
			body["systemInstruction"] = map[string]any{
				"parts": []map[string]string{{"text": sys}},
			}
		}
		var resp struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			UsageMetadata struct {
				PromptTokenCount     int `json:"promptTokenCount"`
				CandidatesTokenCount int `json:"candidatesTokenCount"`
			} `json:"usageMetadata"`
		}
		base := p.BaseURL
		if base == "" {
			base = "https://generativelanguage.googleapis.com"
		}
		// The key goes in a header, not the URL: a failed request's error
		// quotes the URL, and that error reaches the log and the page.
		url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", strings.TrimRight(base, "/"), model)
		if err := postJSON(ctx, url, googleKeyHeader(p.APIKey), body, &resp); err != nil {
			return "", nil, err
		}
		if len(resp.Candidates) == 0 {
			return "", nil, &ErrUnavailable{Reason: "empty completion"}
		}
		var text strings.Builder
		for _, part := range resp.Candidates[0].Content.Parts {
			text.WriteString(part.Text)
		}
		out, err := extractJSON(text.String())
		if err != nil {
			return "", nil, err
		}
		return out, &Usage{PromptTokens: resp.UsageMetadata.PromptTokenCount, CompletionTokens: resp.UsageMetadata.CandidatesTokenCount, Model: model}, nil
	}, validJSON)
}

type Ollama struct {
	BaseURL string
	Model   string
}

func (p *Ollama) Name() string { return "ollama" }

func (p *Ollama) CompleteStructured(req *StructuredRequest) (string, *Usage, error) {
	if len(req.Files) > 0 {
		// Callers send Ollama a PDF's text instead: see SupportsPDF.
		return "", nil, &ErrUnavailable{Reason: "Ollama models can't read PDFs themselves"}
	}
	base := p.BaseURL
	if base == "" {
		base = "http://localhost:11434"
	}
	base = strings.TrimRight(base, "/")
	model := p.Model
	if model == "" {
		model = "llama3.1"
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	sys, _ := turnsFor(req, "")
	return retry(func(feedback string) (string, *Usage, error) {
		_, turns := turnsFor(req, feedback)
		prompt := ""
		if sys != "" {
			prompt = sys + "\n\n"
		}
		for _, m := range turns {
			role := "Human"
			if m.Role == "assistant" {
				role = "Assistant"
			}
			prompt += role + ": " + m.Content + "\n\n"
		}
		prompt += "Assistant:"
		body := map[string]any{
			"model":   model,
			"prompt":  prompt,
			"stream":  false,
			"format":  "json",
			"options": ollamaOptions(prompt, req.MaxTokens),
		}
		var resp struct {
			Response string `json:"response"`
		}
		if err := postJSON(ctx, base+"/api/generate", nil, body, &resp); err != nil {
			return "", nil, err
		}
		out, err := extractJSON(resp.Response)
		if err != nil {
			return "", nil, err
		}
		return out, &Usage{Model: model}, nil
	}, validJSON)
}

// ollamaOptions sets the context window when a request needs more than
// Ollama's default of a few thousand tokens, which it would otherwise cut
// from the start of the prompt without a word: a statement's text, say.
func ollamaOptions(prompt string, maxTokens int) map[string]any {
	opts := map[string]any{"temperature": 0}
	need := len(prompt)/3 + maxTokens // a token is ~3-4 characters
	if need > 4096 {
		ctx := 8192
		for ctx < need && ctx < 131072 {
			ctx *= 2
		}
		opts["num_ctx"] = ctx
		if maxTokens > 0 {
			opts["num_predict"] = maxTokens
		}
	}
	return opts
}

// DefaultModel is the model a provider uses when none is chosen.
func DefaultModel(provider string) string {
	switch provider {
	case "openai":
		return "gpt-4o-mini"
	case "openrouter":
		return "openai/gpt-4o-mini"
	case "anthropic":
		return "claude-3-5-haiku-latest"
	case "google":
		return "gemini-2.0-flash"
	case "ollama":
		return "llama3.1"
	}
	return ""
}

func EffectiveModel(p Provider) string {
	switch v := p.(type) {
	case *OpenAI:
		return v.Model
	case *Anthropic:
		return v.Model
	case *Gemini:
		return v.Model
	case *Ollama:
		return v.Model
	default:
		return ""
	}
}

func New(provider, model, baseURL, apiKey string) (Provider, error) {
	switch provider {
	case "openai":
		return &OpenAI{APIKey: apiKey, Model: model, BaseURL: baseURL}, nil
	case "openrouter":
		base := baseURL
		if base == "" {
			base = "https://openrouter.ai/api/v1"
		}
		if model == "" {
			model = "openai/gpt-4o-mini" // "Auto": the OpenAI-only default would 404 here
		}
		return &OpenAI{
			APIKey: apiKey, Model: model, BaseURL: base,
			ExtraHeaders: map[string]string{
				"HTTP-Referer": "https://glowworm.app",
				"X-Title":      "Glowworm",
			},
		}, nil
	case "anthropic":
		return &Anthropic{APIKey: apiKey, Model: model}, nil
	case "google":
		return &Gemini{APIKey: apiKey, Model: model}, nil
	case "ollama":
		return &Ollama{BaseURL: baseURL, Model: model}, nil
	case "custom":
		if baseURL == "" {
			return nil, &ErrUnavailable{Reason: "custom provider needs a base URL"}
		}
		return &OpenAI{APIKey: apiKey, Model: model, BaseURL: baseURL}, nil
	case "":
		return nil, nil
	default:
		return nil, &ErrUnavailable{Reason: "unknown provider " + provider}
	}
}

func googleKeyHeader(apiKey string) map[string]string {
	if apiKey == "" {
		return nil
	}
	return map[string]string{"x-goog-api-key": apiKey}
}
