package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type ModelInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// PDF: the model reads PDF files itself, so it can be used for PDF
	// imports (see SupportsPDF).
	PDF bool `json:"pdf,omitempty"`
}

// SupportsPDF says whether a provider's model reads PDFs itself. OpenRouter
// says so in its model list (ListModels reads that); for the others it goes
// by model family. Ollama and custom endpoints are taken not to.
func SupportsPDF(provider, model string) bool {
	m := strings.ToLower(model)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(m, w) {
				return true
			}
		}
		return false
	}
	switch provider {
	case "anthropic":
		// Every Claude model from 3.5 on; not Claude 2 or the first Claude 3s.
		return strings.HasPrefix(m, "claude-") &&
			!has("claude-2", "claude-instant", "claude-3-haiku", "claude-3-sonnet", "claude-3-opus")
	case "google":
		return strings.HasPrefix(m, "gemini-") && !has("embedding", "imagen", "tts", "image", "aqa", "gemini-1.0", "gemini-pro-vision")
	case "openai":
		for _, p := range []string{"gpt-4o", "gpt-4.1", "gpt-5", "o1", "o3", "o4"} {
			if strings.HasPrefix(m, p) {
				return !has("audio", "realtime", "transcribe", "tts", "search", "image", "embedding", "codex", "o1-mini", "o1-preview")
			}
		}
		return false
	case "openrouter":
		// For the built-in list when the live one can't be had:
		// "anthropic/claude-3.5-sonnet" is judged as Anthropic's.
		vendor, name, ok := strings.Cut(m, "/")
		if !ok {
			return false
		}
		switch vendor {
		case "anthropic":
			return SupportsPDF("anthropic", strings.ReplaceAll(name, ".", "-"))
		case "google":
			return SupportsPDF("google", name)
		case "openai":
			return SupportsPDF("openai", name)
		}
	}
	return false
}

func getJSON(ctx context.Context, url string, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return &ErrUnavailable{Reason: err.Error()}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<22))
	if resp.StatusCode/100 != 2 {
		return httpError(resp, data)
	}
	return json.Unmarshal(data, out)
}

func ListModels(provider, baseURL, apiKey string, timeout time.Duration) ([]ModelInfo, error) {
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	base := strings.TrimRight(baseURL, "/")
	switch provider {
	case "openrouter":
		if base == "" {
			base = "https://openrouter.ai/api/v1"
		}
		headers := map[string]string{}
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
		var resp struct {
			Data []struct {
				ID           string `json:"id"`
				Name         string `json:"name"`
				Architecture struct {
					InputModalities []string `json:"input_modalities"`
				} `json:"architecture"`
			} `json:"data"`
		}
		if err := getJSON(ctx, base+"/models", headers, &resp); err != nil {
			return nil, err
		}
		out := make([]ModelInfo, 0, len(resp.Data))
		for _, m := range resp.Data {
			if m.ID == "" {
				continue
			}
			// "file" among its inputs: it reads PDFs itself. (OpenRouter
			// would turn a PDF into text for the others, at a charge.)
			pdf := false
			for _, in := range m.Architecture.InputModalities {
				pdf = pdf || in == "file"
			}
			out = append(out, ModelInfo{ID: m.ID, Name: m.Name, PDF: pdf})
		}
		return out, nil

	case "openai", "custom":
		if base == "" {
			if provider == "custom" {
				return nil, &ErrUnavailable{Reason: "custom provider needs a base URL"}
			}
			base = "https://api.openai.com/v1"
		}
		headers := map[string]string{}
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
		var resp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := getJSON(ctx, base+"/models", headers, &resp); err != nil {
			return nil, err
		}
		out := make([]ModelInfo, 0, len(resp.Data))
		for _, m := range resp.Data {
			if m.ID == "" {
				continue
			}
			out = append(out, ModelInfo{ID: m.ID, Name: m.ID, PDF: provider == "openai" && SupportsPDF(provider, m.ID)})
		}
		return out, nil

	case "anthropic":
		headers := map[string]string{
			"x-api-key":         apiKey,
			"anthropic-version": "2023-06-01",
		}
		var resp struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if err := getJSON(ctx, "https://api.anthropic.com/v1/models", headers, &resp); err != nil {
			return nil, err
		}
		out := make([]ModelInfo, 0, len(resp.Data))
		for _, m := range resp.Data {
			if m.ID == "" {
				continue
			}
			name := m.DisplayName
			if name == "" {
				name = m.ID
			}
			out = append(out, ModelInfo{ID: m.ID, Name: name, PDF: SupportsPDF(provider, m.ID)})
		}
		return out, nil

	case "google":
		var resp struct {
			Models []struct {
				Name        string `json:"name"`
				DisplayName string `json:"displayName"`
			} `json:"models"`
		}
		url := "https://generativelanguage.googleapis.com/v1beta/models"
		if err := getJSON(ctx, url, googleKeyHeader(apiKey), &resp); err != nil {
			return nil, err
		}
		out := make([]ModelInfo, 0, len(resp.Models))
		for _, m := range resp.Models {
			id := strings.TrimPrefix(m.Name, "models/")
			if id == "" {
				continue
			}
			name := m.DisplayName
			if name == "" {
				name = id
			}
			out = append(out, ModelInfo{ID: id, Name: name, PDF: SupportsPDF(provider, id)})
		}
		return out, nil

	case "ollama":
		if base == "" {
			base = "http://localhost:11434"
		}
		var resp struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := getJSON(ctx, base+"/api/tags", nil, &resp); err != nil {
			return nil, err
		}
		out := make([]ModelInfo, 0, len(resp.Models))
		for _, m := range resp.Models {
			if m.Name == "" {
				continue
			}
			out = append(out, ModelInfo{ID: m.Name, Name: m.Name})
		}
		return out, nil

	default:
		return nil, &ErrUnavailable{Reason: "unknown provider " + provider}
	}
}

func FallbackModels(provider string) []ModelInfo {
	list := func(ids ...string) []ModelInfo {
		out := make([]ModelInfo, 0, len(ids))
		for _, id := range ids {
			out = append(out, ModelInfo{ID: id, Name: id, PDF: SupportsPDF(provider, id)})
		}
		return out
	}
	switch provider {
	case "openrouter":
		return list(
			"openai/gpt-4o-mini",
			"openai/gpt-4o",
			"anthropic/claude-3.5-sonnet",
			"google/gemini-2.0-flash-001",
			"meta-llama/llama-3.3-70b-instruct",
			"deepseek/deepseek-chat",
		)
	case "openai":
		return list("gpt-4o-mini", "gpt-4o", "gpt-4.1-mini", "o4-mini")
	case "anthropic":
		return list(
			"claude-3-5-haiku-latest",
			"claude-3-5-sonnet-latest",
			"claude-sonnet-4-0",
			"claude-opus-4-0",
		)
	case "google":
		return list("gemini-2.0-flash", "gemini-2.0-flash-lite", "gemini-1.5-pro", "gemini-1.5-flash")
	case "ollama":
		return list("llama3.2", "qwen2.5", "mistral", "phi4")
	case "custom":
		return nil
	default:
		return nil
	}
}
