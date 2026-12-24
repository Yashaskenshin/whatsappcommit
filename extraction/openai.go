package extraction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultModel replaces gpt-4o, which OpenAI shuts down on 2027-01-14.
// Set COMMIT_OPENAI_MODEL to use a different model without rebuilding.
const DefaultModel = "gpt-6-luna"

// ErrInvalidKey is returned by ValidateKey when OpenAI rejects the key itself.
var ErrInvalidKey = errors.New("invalid API key")

var (
	openAIBaseURL = "https://api.openai.com/v1"
	// Without a timeout one hung connection would stall extraction indefinitely.
	openAIClient = &http.Client{Timeout: 2 * time.Minute}
)

type openAIRequest struct {
	Model               string          `json:"model"`
	MaxCompletionTokens int             `json:"max_completion_tokens"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	Messages            []openAIMessage `json:"messages"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Model returns the OpenAI model used for extraction and nudges.
func Model() string {
	if m := strings.TrimSpace(os.Getenv("COMMIT_OPENAI_MODEL")); m != "" {
		return m
	}
	return DefaultModel
}

// reasoningEffort keeps reasoning models cheap. The gpt-4 family rejects the parameter.
func reasoningEffort(model string) string {
	if strings.HasPrefix(model, "gpt-4") {
		return ""
	}
	return "low"
}

// Complete sends a single-prompt chat completion and returns the reply text.
// maxTokens also has to cover the model's hidden reasoning tokens.
func Complete(ctx context.Context, apiKey, prompt string, maxTokens int) (string, error) {
	model := Model()
	body, err := json.Marshal(openAIRequest{
		Model:               model,
		MaxCompletionTokens: maxTokens,
		ReasoningEffort:     reasoningEffort(model),
		Messages:            []openAIMessage{{Role: "user", Content: prompt}},
	})
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIBaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := openAIClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("api call: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// The status code stays in the message: ProcessBatch looks for 429.
		return "", fmt.Errorf("api error %d: %s", resp.StatusCode, string(respBody))
	}

	var result openAIResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("decode api response: %w", err)
	}
	if result.Error != nil {
		return "", fmt.Errorf("openai error: %s", result.Error.Message)
	}
	if len(result.Choices) == 0 || strings.TrimSpace(result.Choices[0].Message.Content) == "" {
		reason := "no choices"
		if len(result.Choices) > 0 {
			reason = "finish_reason " + result.Choices[0].FinishReason
		}
		return "", fmt.Errorf("empty response from openai (%s)", reason)
	}
	return result.Choices[0].Message.Content, nil
}

// ValidateKey checks the key and that it can use the configured model, at no token cost.
func ValidateKey(ctx context.Context, apiKey string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openAIBaseURL+"/models/"+url.PathEscape(Model()), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := openAIClient.Do(req)
	if err != nil {
		return errors.New("could not reach OpenAI")
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return ErrInvalidKey
	case http.StatusNotFound:
		return fmt.Errorf("this key has no access to model %s", Model())
	}
	// Restricted keys may be denied the models endpoint (403) yet still work.
	return nil
}
