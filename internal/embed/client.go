// Package embed provides an optional, LLM-agnostic OpenAI-compatible
// /v1/embeddings HTTP client with SHA-256 disk caching and vector helpers.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/bperin/go-hygiene/internal/cache"
	"github.com/bperin/go-hygiene/internal/constants"
)

// Options configures an embeddings Client.
type Options struct {
	BaseURL    string
	Model      string
	APIKey     string
	CacheDir   string
	HTTPClient *http.Client
}

// Client calls an OpenAI-compatible embeddings endpoint with local disk caching.
type Client struct {
	endpoint   string
	model      string
	apiKey     string
	cacheDir   string
	httpClient *http.Client
}

// NewClient constructs a bounded embeddings client.
func NewClient(opts Options) (*Client, error) {
	endpoint, err := resolveEndpoint(opts.BaseURL)
	if err != nil {
		return nil, err
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), constants.EmbedCacheDirName)
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: constants.EmbedTimeout}
	}
	return &Client{
		endpoint:   endpoint,
		model:      strings.TrimSpace(opts.Model),
		apiKey:     strings.TrimSpace(opts.APIKey),
		cacheDir:   cacheDir,
		httpClient: hc,
	}, nil
}

type embedRequest struct {
	Model string   `json:"model,omitempty"`
	Input []string `json:"input"`
}

type embedItem struct {
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

type embedResponse struct {
	Data []embedItem `json:"data"`
}

// Embed returns embeddings for inputs in order, using the SHA-256 disk cache.
func (c *Client) Embed(ctx context.Context, inputs []string) ([][]float64, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	payload, err := json.Marshal(embedRequest{Model: c.model, Input: inputs})
	if err != nil {
		return nil, fmt.Errorf("embed: marshal request: %w", err)
	}
	key := cache.Hash(append([]byte(c.endpoint+"\x00"), payload...))
	if raw, ok := cache.Read(c.cacheDir, key); ok {
		if vecs, decErr := decodeVectors(raw, len(inputs)); decErr == nil {
			return vecs, nil
		}
	}
	raw, err := c.post(ctx, payload)
	if err != nil {
		return nil, err
	}
	vecs, err := decodeVectors(raw, len(inputs))
	if err != nil {
		return nil, err
	}
	_ = cache.Write(c.cacheDir, key, raw)
	return vecs, nil
}

func (c *Client) post(ctx context.Context, payload []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("embed: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed: send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, constants.EmbedMaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("embed: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("embed: HTTP %d: %s", resp.StatusCode, trimSnippet(raw))
	}
	return raw, nil
}

func decodeVectors(raw []byte, want int) ([][]float64, error) {
	var decoded embedResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("embed: decode response: %w", err)
	}
	if len(decoded.Data) != want {
		return nil, fmt.Errorf("embed: got %d vectors, want %d", len(decoded.Data), want)
	}
	vecs := make([][]float64, want)
	for i, item := range decoded.Data {
		slot, err := vectorSlot(item.Index, i, want, vecs)
		if err != nil {
			return nil, err
		}
		vecs[slot] = item.Embedding
	}
	return validateVectors(vecs)
}

func vectorSlot(idx, pos, want int, vecs [][]float64) (int, error) {
	if idx < 0 || idx >= want {
		return 0, fmt.Errorf("embed: vector index %d out of range [0, %d)", idx, want)
	}
	if idx == 0 && pos > 0 && vecs[0] != nil {
		return pos, nil
	}
	return idx, nil
}

func validateVectors(vecs [][]float64) ([][]float64, error) {
	for i, v := range vecs {
		if len(v) == 0 {
			return nil, fmt.Errorf("embed: missing vector at index %d", i)
		}
	}
	return vecs, nil
}

func resolveEndpoint(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", fmt.Errorf("embed: empty URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("embed: invalid URL %q: %w", trimmed, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("embed: URL scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("embed: URL missing host: %q", trimmed)
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(path, "/embeddings"):
		u.Path = path
	case strings.HasSuffix(path, "/v1"):
		u.Path = path + "/embeddings"
	default:
		u.Path = path + constants.EmbedPath
	}
	return u.String(), nil
}

func trimSnippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > constants.EmbedErrorSnippetLen {
		return s[:constants.EmbedErrorSnippetLen]
	}
	return s
}

// CosineSimilarity computes cosine similarity between two equal-length vectors.
func CosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}

// Centroid returns the element-wise mean vector across non-empty equal-length vectors.
func Centroid(vecs [][]float64) []float64 {
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		return nil
	}
	dim := len(vecs[0])
	sum := make([]float64, dim)
	count := 0
	for _, v := range vecs {
		if len(v) != dim {
			continue
		}
		for i := range v {
			sum[i] += v[i]
		}
		count++
	}
	if count == 0 {
		return nil
	}
	for i := range sum {
		sum[i] /= float64(count)
	}
	return sum
}
