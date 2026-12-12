package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"
)

// Chatter is the one capability the briefing needs from an LLM; tests substitute a fake so no paid call is ever made in CI.
type Chatter interface {
	Chat(ctx context.Context, msgs []Message) (string, error)
}

// Message is one chat turn (role: system | user | assistant).
type Message struct{ Role, Content string }

// Client talks to a RunPod Serverless vLLM endpoint through its OpenAI-compatible route.
// With min-workers=0 the first call after idle pays a cold start; that time is billed, which is why the spend guard reserves the
// worst case (full timeout) before every call and does not retry.
type Client struct {
	BaseURL string // https://api.runpod.ai/v2/<endpoint>/openai/v1
	APIKey  string
	Model   string
	HTTP    *http.Client
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9]{6,40}$`)

// NewRunPod builds the client for an endpoint id. The host is fixed: configuration cannot point the API key at another server.
func NewRunPod(endpointID, apiKey, model string, timeout time.Duration) (*Client, error) {
	if !idRe.MatchString(endpointID) {
		return nil, errors.New("RUNPOD_ENDPOINT_ID has an unexpected format")
	}
	return &Client{
		BaseURL: "https://api.runpod.ai/v2/" + endpointID + "/openai/v1", APIKey: apiKey, Model: model,
		HTTP: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

type chatReq struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	MaxTokens   int       `json:"max_tokens"`
}

func (m Message) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"role": m.Role, "content": m.Content})
}

func (c *Client) Chat(ctx context.Context, msgs []Message) (string, error) {
	body, _ := json.Marshal(chatReq{Model: c.Model, Messages: msgs, Temperature: 0, MaxTokens: 400})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("llm request failed: %w", scrub(err, c.APIKey))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("llm endpoint returned HTTP %d", resp.StatusCode) // body deliberately not echoed
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		return "", errors.New("llm endpoint returned an unexpected response shape")
	}
	return out.Choices[0].Message.Content, nil
}

// scrub makes sure an error text can never contain the API key.
func scrub(err error, key string) error {
	if key == "" {
		return err
	}
	return errors.New(string(bytes.ReplaceAll([]byte(err.Error()), []byte(key), []byte("[redacted]"))))
}
