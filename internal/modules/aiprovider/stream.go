package aiprovider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type providerSpec struct {
	slug            string
	label           string
	defaultModel    string
	requiresBaseURL bool
	baseURL         string
}

var providerSpecs = []providerSpec{
	{slug: "anthropic", label: "Anthropic (Claude)", defaultModel: "claude-sonnet-4-5", baseURL: "https://api.anthropic.com"},
	{slug: "openai", label: "OpenAI", defaultModel: "gpt-4o", baseURL: "https://api.openai.com/v1"},
	{slug: "gemini", label: "Google Gemini", defaultModel: "gemini-2.5-flash", baseURL: "https://generativelanguage.googleapis.com"},
	{slug: "openrouter", label: "OpenRouter", defaultModel: "anthropic/claude-sonnet-4.5", baseURL: "https://openrouter.ai/api/v1"},
	{slug: "openai-compat", label: "OpenAI-Compatible", defaultModel: "gpt-4o-mini", requiresBaseURL: true},
}

func lookupSpec(slug string) (providerSpec, bool) {
	for _, s := range providerSpecs {
		if s.slug == slug {
			return s, true
		}
	}
	return providerSpec{}, false
}

type storedSecret struct {
	APIKey       string `json:"apiKey"`
	BaseURL      string `json:"baseUrl,omitempty"`
	DefaultModel string `json:"defaultModel,omitempty"`
}

type sseWriter func(eventType string, payload any) error

func effectiveBaseURL(spec providerSpec, sec storedSecret) string {
	if spec.requiresBaseURL {
		return strings.TrimRight(sec.BaseURL, "/")
	}
	return strings.TrimRight(spec.baseURL, "/")
}

func effectiveModel(spec providerSpec, sec storedSecret, override string) string {
	if strings.TrimSpace(override) != "" {
		return strings.TrimSpace(override)
	}
	if strings.TrimSpace(sec.DefaultModel) != "" {
		return strings.TrimSpace(sec.DefaultModel)
	}
	return spec.defaultModel
}

func streamTurn(
	ctx context.Context,
	client *http.Client,
	spec providerSpec,
	sec storedSecret,
	model string,
	systemContext string,
	prompt string,
	emit sseWriter,
) error {
	switch spec.slug {
	case "anthropic":
		return streamAnthropic(ctx, client, effectiveBaseURL(spec, sec), sec.APIKey, model, systemContext, prompt, emit)
	case "gemini":
		return streamGemini(ctx, client, effectiveBaseURL(spec, sec), sec.APIKey, model, systemContext, prompt, emit)
	default:
		return streamOpenAICompat(ctx, client, effectiveBaseURL(spec, sec), sec.APIKey, model, systemContext, prompt, emit)
	}
}

func probeProvider(ctx context.Context, client *http.Client, spec providerSpec, sec storedSecret) error {
	base := effectiveBaseURL(spec, sec)
	var req *http.Request
	var err error
	switch spec.slug {
	case "anthropic":
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
		if err == nil {
			req.Header.Set("x-api-key", sec.APIKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		}
	case "gemini":
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1beta/models", nil)
		if err == nil {
			req.Header.Set("x-goog-api-key", sec.APIKey)
		}
	default:
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+sec.APIKey)
		}
	}
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("provider rejected API key (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func streamOpenAICompat(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey, model, systemContext, prompt string,
	emit sseWriter,
) error {
	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(systemContext) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": systemContext})
	}
	messages = append(messages, map[string]string{"role": "user", "content": prompt})

	body, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 32*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.Content != "" {
				if err := emit("text_delta", map[string]string{"text": ch.Delta.Content}); err != nil {
					return err
				}
			}
		}
	}
	return scanner.Err()
}

func streamAnthropic(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey, model, systemContext, prompt string,
	emit sseWriter,
) error {
	payload := map[string]any{
		"model":      model,
		"max_tokens": 4096,
		"stream":     true,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
	}
	if strings.TrimSpace(systemContext) != "" {
		payload["system"] = systemContext
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 32*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var ev struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		if ev.Type == "content_block_delta" && ev.Delta.Text != "" {
			if err := emit("text_delta", map[string]string{"text": ev.Delta.Text}); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func streamGemini(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey, model, systemContext, prompt string,
	emit sseWriter,
) error {
	payload := map[string]any{
		"contents": []map[string]any{
			{"role": "user", "parts": []map[string]string{{"text": prompt}}},
		},
	}
	if strings.TrimSpace(systemContext) != "" {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]string{{"text": systemContext}},
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := baseURL + "/v1beta/models/" + url.PathEscape(model) + ":streamGenerateContent?alt=sse"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 32*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var chunk struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		for _, cand := range chunk.Candidates {
			for _, part := range cand.Content.Parts {
				if part.Text != "" {
					if err := emit("text_delta", map[string]string{"text": part.Text}); err != nil {
						return err
					}
				}
			}
		}
	}
	return scanner.Err()
}
