// Package chatgpt calls the Responses API with the owner's explicit ChatGPT plan grant.
package chatgpt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const apiURL = "https://api.openai.com/v1"
const tokenEndpoint = "https://auth.openai.com/api/accounts/oauth/token" //nolint:gosec // Public OAuth endpoint.

var (
	ErrReconnect  = errors.New("reconnect the ChatGPT plan")
	ErrUsageLimit = errors.New("ChatGPT plan usage limit reached")
)

type Client struct {
	ownerID       int64
	path, model   string
	api, tokenURL string
	http          *http.Client
}

// New uses the model slug configured by the owner or the first visible model in their catalog.
func New(credentialsPath, model string, ownerID int64) *Client {
	return &Client{ownerID: ownerID, path: credentialsPath, model: model, api: apiURL, tokenURL: tokenEndpoint, http: &http.Client{
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Advise only returns text after the server affirms completion. It does not retry billed requests.
func (c *Client) Advise(ctx context.Context, instructions string, input []byte) (string, error) {
	model, err := c.Model(ctx)
	if err != nil {
		return "", err
	}
	response, err := c.Respond(ctx, model, instructions, string(input), nil)
	return response.Text, err
}

// Model selects a model from the owner's configuration or their visible catalog.
func (c *Client) Model(ctx context.Context) (string, error) {
	if c.model != "" {
		return c.model, nil
	}
	token, err := c.accessToken(ctx)
	if err != nil {
		return "", err
	}
	return c.defaultModel(ctx, token)
}

type Response struct {
	Text  string
	Model string
	Usage json.RawMessage
}

// Respond uses the same owner-bound grant for plain advice and structured multimodal reports.
func (c *Client) Respond(ctx context.Context, model, instructions string, content any, textConfig json.RawMessage) (Response, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return Response{}, err
	}
	request := map[string]any{
		"model": model, "store": false, "stream": true, "instructions": instructions,
		"input": []map[string]any{{"role": "user", "content": content}},
	}
	if len(textConfig) > 0 {
		request["text"] = textConfig
	}
	body, err := json.Marshal(request)
	if err != nil {
		return Response{}, err
	}
	resp, err := c.apiRequest(ctx, http.MethodPost, "/responses", token, bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	response, err := readResponse(resp.Body)
	if err == nil && response.Model == "" {
		response.Model = model
	}
	return response, err
}

func (c *Client) defaultModel(ctx context.Context, token string) (string, error) {
	resp, err := c.apiRequest(ctx, http.MethodGet, "/models", token, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var catalog struct {
		Models []struct{ Slug, Visibility string }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&catalog); err != nil {
		return "", fmt.Errorf("read ChatGPT model catalog: %w", err)
	}
	for _, model := range catalog.Models {
		if model.Visibility == "list" && model.Slug != "" {
			return model.Slug, nil
		}
	}
	return "", errors.New("no available ChatGPT model")
}

func (c *Client) apiRequest(ctx context.Context, method, path, token string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.api+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ChatGPT request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && responseCode(resp.Body) == "subscription_sharing_usage_limit_exceeded" {
			return nil, ErrUsageLimit
		}
		return nil, fmt.Errorf("ChatGPT %s returned HTTP %d", path, resp.StatusCode)
	}
	return resp, nil
}

func readResponse(r io.Reader) (Response, error) {
	var out strings.Builder
	scanner := bufio.NewScanner(io.LimitReader(r, 4<<20))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type, Delta string
			Response    struct {
				Model string
				Usage json.RawMessage
			}
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return Response{}, errors.New("invalid ChatGPT response event")
		}
		switch event.Type {
		case "response.output_text.delta":
			if out.Len()+len(event.Delta) > 64<<10 {
				return Response{}, errors.New("ChatGPT answer too long")
			}
			out.WriteString(event.Delta)
		case "response.completed":
			if strings.TrimSpace(out.String()) == "" {
				return Response{}, errors.New("empty ChatGPT answer")
			}
			return Response{Text: out.String(), Model: event.Response.Model, Usage: event.Response.Usage}, nil
		case "response.failed", "response.incomplete", "error", "response.refusal.delta":
			return Response{}, errors.New("ChatGPT could not complete the answer")
		}
	}
	if err := scanner.Err(); err != nil {
		return Response{}, fmt.Errorf("read ChatGPT stream: %w", err)
	}
	return Response{}, errors.New("ChatGPT stream ended before completion")
}

// The token endpoint may return a string in error; Responses uses an error object.
// Free-form messages can contain personal data, so only use the code for dispatch.
func responseCode(body io.Reader) string {
	var envelope struct{ Error json.RawMessage }
	if json.NewDecoder(io.LimitReader(body, 32<<10)).Decode(&envelope) != nil {
		return ""
	}
	var code string
	if json.Unmarshal(envelope.Error, &code) == nil {
		return code
	}
	var detail struct{ Code string }
	if json.Unmarshal(envelope.Error, &detail) != nil {
		return ""
	}
	return detail.Code
}
