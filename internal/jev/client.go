// Package jev provides an optional, bounded HTTP client for TypeSafe System
// One (/v1/systemone) semantic triage of hygiene findings and duplicate pairs.
package jev

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

// Client calls TypeSafe System One with SHA-256 request caching in os.TempDir().
type Client struct {
	apiKey     string
	endpoint   string
	model      string
	cacheDir   string
	httpClient *http.Client
}

// Options configures a Client. Empty fields fall back to package constants.
type Options struct {
	APIKey     string
	Endpoint   string
	Model      string
	CacheDir   string
	HTTPClient *http.Client
}

// NewClient constructs a bounded TypeSafe Jev client.
func NewClient(opts Options) *Client {
	endpoint := opts.Endpoint
	if endpoint == "" {
		endpoint = constants.JevEndpoint
	}
	model := opts.Model
	if model == "" {
		model = constants.JevModel
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), constants.JevCacheDirName)
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: constants.JevTimeout}
	}
	return &Client{
		apiKey:     strings.TrimSpace(opts.APIKey),
		endpoint:   endpoint,
		model:      model,
		cacheDir:   cacheDir,
		httpClient: hc,
	}
}

// Request is the typed payload sent to POST /v1/systemone.
type Request struct {
	Model     string              `json:"model"`
	State     map[string]any      `json:"state"`
	Questions map[string]Question `json:"questions"`
}

// Question defines a Choice or Noul question for Jev.
type Question struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

// Answer captures either a Choice or Noul response from Jev.
type Answer struct {
	Type        string             `json:"type"`
	Choice      string             `json:"choice,omitempty"`
	Noul        *float64           `json:"noul,omitempty"`
	Probability *float64           `json:"probability,omitempty"`
	Confidence  float64            `json:"confidence,omitempty"`
	Probs       map[string]float64 `json:"probabilities,omitempty"`
}

// Response is the decoded reply from TypeSafe System One.
type Response struct {
	Answers map[string]Answer `json:"answers"`
}

// NoulValue returns the calibrated probability for a Noul answer.
func (a Answer) NoulValue() float64 {
	if a.Noul != nil {
		return *a.Noul
	}
	if a.Probability != nil {
		return *a.Probability
	}
	return 0.5
}

// Ask sends req (or serves a cached response) and returns decoded answers.
func (c *Client) Ask(ctx context.Context, req Request) (Response, bool, error) {
	req.Model = c.model
	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, false, fmt.Errorf("jev: marshal request: %w", err)
	}
	if len(payload) > constants.JevMaxRequestBytes {
		return Response{}, false, fmt.Errorf("jev: request size %d exceeds %d bytes", len(payload), constants.JevMaxRequestBytes)
	}
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])

	if cached, ok := c.readCache(hash); ok {
		return cached, true, nil
	}
	if c.apiKey == "" {
		return Response{}, false, fmt.Errorf("jev: %s is not set", constants.EnvTypeSafeAPIKey)
	}
	resp, raw, err := c.doHTTP(ctx, payload)
	if err != nil {
		return Response{}, false, err
	}
	c.writeCache(hash, raw)
	return resp, false, nil
}

func (c *Client) doHTTP(ctx context.Context, payload []byte) (Response, []byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return Response{}, nil, fmt.Errorf("jev: build request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return Response{}, nil, fmt.Errorf("jev: send request: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, int64(constants.JevMaxRequestBytes*4+1)))
	if err != nil {
		return Response{}, nil, fmt.Errorf("jev: read response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return Response{}, nil, fmt.Errorf("jev: HTTP %d: %s", httpResp.StatusCode, snippet)
	}
	var decoded Response
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return Response{}, nil, fmt.Errorf("jev: decode response: %w", err)
	}
	return decoded, raw, nil
}

func (c *Client) readCache(hash string) (Response, bool) {
	data, err := os.ReadFile(filepath.Join(c.cacheDir, hash+".json"))
	if err != nil {
		return Response{}, false
	}
	var decoded Response
	if err := json.Unmarshal(data, &decoded); err != nil {
		return Response{}, false
	}
	return decoded, true
}

func (c *Client) writeCache(hash string, raw []byte) {
	if err := os.MkdirAll(c.cacheDir, 0o700); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(c.cacheDir, hash+".json"), raw, 0o600)
}
