// Package decisions provides a pure-stdlib HTTP client for the Gemini Decisions
// API (gemini-decision-2) with Vertex AI service-account JWT auth, Gemini API
// key auth, and SHA-256 request caching via internal/cache.
package decisions

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bperin/go-hygiene/internal/cache"
	"github.com/bperin/go-hygiene/internal/constants"
)

// Options configures a Gemini Decisions Client.
// Credential values are held in memory only and never logged or cached.
type Options struct {
	Model           string
	Project         string
	Location        string
	CredentialsFile string
	AccessToken     string
	APIKey          string
	Endpoint        string
	TokenURL        string
	CacheDir        string
	HTTPClient      *http.Client
}

// Client calls the Gemini Decisions REST API with SHA-256 disk caching.
type Client struct {
	model      string
	backend    string
	endpoint   string
	tokenURL   string
	apiKey     string
	credsFile  string
	staticTok  string
	cacheDir   string
	httpClient *http.Client

	mu        sync.Mutex
	cachedTok string
	tokExp    time.Time
}

// InputItem is a single typed input block passed in the Decisions request.
type InputItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// NoulCriteria holds optional descriptions for the true and false outcomes.
type NoulCriteria struct {
	TrueDescription  string `json:"true_description,omitempty"`
	FalseDescription string `json:"false_description,omitempty"`
}

// ScoreCriteria holds ordered rubric levels for a "score" question.
type ScoreCriteria []string

// Question defines a typed "choice", "score", or "noul" question.
type Question struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

// Request is the JSON payload sent to the Decisions REST endpoint.
type Request struct {
	Model     string              `json:"model"`
	Input     []InputItem         `json:"input"`
	Questions map[string]Question `json:"questions"`
}

// Answer captures a "choice", "score", or "noul" answer from Gemini Decisions.
type Answer struct {
	Type       string             `json:"type"`
	Choice     string             `json:"choice,omitempty"`
	Noul       *float64           `json:"noul,omitempty"`
	Score      *float64           `json:"score,omitempty"`
	Confidence float64            `json:"confidence,omitempty"`
	Probs      map[string]float64 `json:"probabilities,omitempty"`
	Legend     json.RawMessage    `json:"legend,omitempty"`
}

// Usage captures token accounting returned by Gemini Decisions.
type Usage struct {
	TextInputTokens  int `json:"text_input_tokens,omitempty"`
	TotalInputTokens int `json:"total_input_tokens,omitempty"`
	TotalOutputToks  int `json:"total_output_tokens,omitempty"`
}

// Response is the decoded reply from the Gemini Decisions REST endpoint.
type Response struct {
	Answers map[string]Answer `json:"answers"`
	Usage   Usage             `json:"usage,omitempty"`
}

// NoulValue returns the probability for a "noul" answer (0.5 if absent).
func (a Answer) NoulValue() float64 {
	if a.Noul != nil {
		return *a.Noul
	}
	return 0.5
}

// ScoreValue returns the expected rubric score for a "score" answer (0 if absent).
func (a Answer) ScoreValue() float64 {
	if a.Score != nil {
		return *a.Score
	}
	return 0
}

// NewClient constructs a Client choosing Vertex AI mode when project + (creds or token)
// are configured, otherwise Gemini Developer API mode when APIKey is configured.
func NewClient(opts Options) *Client {
	model := strings.TrimSpace(opts.Model)
	if model == "" {
		model = constants.DecisionsModel
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), constants.DecisionsCacheDirName)
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: constants.DecisionsTimeout}
	}
	backend, endpoint := resolveBackend(opts)
	return &Client{
		model:      model,
		backend:    backend,
		endpoint:   endpoint,
		tokenURL:   strings.TrimSpace(opts.TokenURL),
		apiKey:     strings.TrimSpace(opts.APIKey),
		credsFile:  strings.TrimSpace(opts.CredentialsFile),
		staticTok:  strings.TrimSpace(opts.AccessToken),
		cacheDir:   cacheDir,
		httpClient: hc,
	}
}

// Model returns the configured Decisions model name.
func (c *Client) Model() string { return c.model }

// Backend returns the active backend identifier ("vertex", "gemini_api", or "none").
func (c *Client) Backend() string { return c.backend }

func resolveBackend(opts Options) (string, string) {
	project := strings.TrimSpace(opts.Project)
	creds := strings.TrimSpace(opts.CredentialsFile)
	tok := strings.TrimSpace(opts.AccessToken)
	apiKey := strings.TrimSpace(opts.APIKey)
	custom := strings.TrimSpace(opts.Endpoint)

	if project != "" && (creds != "" || tok != "") {
		if custom != "" {
			return "vertex", custom
		}
		loc := strings.TrimSpace(opts.Location)
		if loc == "" {
			loc = constants.DecisionsDefaultLocation
		}
		return "vertex", vertexEndpoint(project, loc)
	}
	if apiKey != "" {
		if custom != "" {
			return "gemini_api", custom
		}
		return "gemini_api", constants.DecisionsGeminiEndpoint
	}
	return "none", custom
}

func vertexEndpoint(project, location string) string {
	host := constants.DecisionsVertexGlobalHost
	if location != constants.DecisionsDefaultLocation {
		host = fmt.Sprintf("https://%s-aiplatform.googleapis.com", location)
	}
	return fmt.Sprintf("%s/v1beta1/projects/%s/locations/%s/decisions", host, url.PathEscape(project), url.PathEscape(location))
}

// Ask sends req (or serves a SHA-256 cached response) and returns decoded answers.
// Credentials and tokens are never included in the cache key or stored on disk.
func (c *Client) Ask(ctx context.Context, req Request) (Response, bool, error) {
	req.Model = c.model
	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, false, fmt.Errorf("decisions: marshal request: %w", err)
	}
	if len(payload) > constants.DecisionsMaxRequestBytes {
		return Response{}, false, fmt.Errorf("decisions: request size %d exceeds %d bytes", len(payload), constants.DecisionsMaxRequestBytes)
	}
	hash := cache.Hash(payload)
	if data, ok := cache.Read(c.cacheDir, hash); ok {
		var cached Response
		if json.Unmarshal(data, &cached) == nil {
			return cached, true, nil
		}
	}
	if c.backend == "none" || c.endpoint == "" {
		return Response{}, false, fmt.Errorf("decisions: no credentials configured (set GOOGLE_CLOUD_PROJECT + GOOGLE_APPLICATION_CREDENTIALS/GOOGLE_ACCESS_TOKEN, or GEMINI_API_KEY)")
	}
	resp, raw, err := c.doHTTP(ctx, payload)
	if err != nil {
		return Response{}, false, err
	}
	_ = cache.Write(c.cacheDir, hash, raw)
	return resp, false, nil
}

func (c *Client) doHTTP(ctx context.Context, payload []byte) (Response, []byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return Response{}, nil, fmt.Errorf("decisions: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if err := c.applyAuth(ctx, httpReq); err != nil {
		return Response{}, nil, err
	}
	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return Response{}, nil, fmt.Errorf("decisions: send request: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, int64(constants.DecisionsMaxResponseBytes+1)))
	if err != nil {
		return Response{}, nil, fmt.Errorf("decisions: read response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > constants.DecisionsErrorSnippetLen {
			snippet = snippet[:constants.DecisionsErrorSnippetLen]
		}
		return Response{}, nil, fmt.Errorf("decisions: HTTP %d: %s", httpResp.StatusCode, snippet)
	}
	var decoded Response
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return Response{}, nil, fmt.Errorf("decisions: decode response: %w", err)
	}
	return decoded, raw, nil
}

func (c *Client) applyAuth(ctx context.Context, req *http.Request) error {
	if c.backend == "gemini_api" {
		req.Header.Set("x-goog-api-key", c.apiKey)
		return nil
	}
	tok, err := c.vertexToken(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return nil
}

func (c *Client) vertexToken(ctx context.Context) (string, error) {
	if c.staticTok != "" {
		return c.staticTok, nil
	}
	c.mu.Lock()
	if c.cachedTok != "" && time.Now().Before(c.tokExp) {
		tok := c.cachedTok
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	tok, exp, err := c.exchangeServiceAccountJWT(ctx)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.cachedTok = tok
	c.tokExp = exp
	c.mu.Unlock()
	return tok, nil
}

type serviceAccountKey struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

func (c *Client) exchangeServiceAccountJWT(ctx context.Context) (string, time.Time, error) {
	sa, err := loadServiceAccount(c.credsFile)
	if err != nil {
		return "", time.Time{}, err
	}
	tokenURI := c.tokenURL
	if tokenURI == "" {
		tokenURI = sa.TokenURI
	}
	if tokenURI == "" {
		tokenURI = constants.DecisionsVertexTokenURL
	}
	assertion, err := signJWT(sa.ClientEmail, sa.PrivateKey, tokenURI, time.Now())
	if err != nil {
		return "", time.Time{}, err
	}
	return postTokenExchange(ctx, c.httpClient, tokenURI, assertion)
}

func loadServiceAccount(path string) (serviceAccountKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return serviceAccountKey{}, fmt.Errorf("decisions: read credentials file: %w", err)
	}
	var sa serviceAccountKey
	if err := json.Unmarshal(data, &sa); err != nil {
		return serviceAccountKey{}, fmt.Errorf("decisions: parse credentials file: %w", err)
	}
	if sa.ClientEmail == "" || sa.PrivateKey == "" {
		return serviceAccountKey{}, fmt.Errorf("decisions: credentials file missing client_email or private_key")
	}
	return sa, nil
}

func signJWT(email, pemKey, audience string, now time.Time) (string, error) {
	key, err := parseRSAPrivateKey(pemKey)
	if err != nil {
		return "", err
	}
	header, err := encodeJWTPart(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := encodeJWTPart(map[string]any{
		"iss":   email,
		"scope": constants.DecisionsVertexScope,
		"aud":   audience,
		"iat":   now.Unix(),
		"exp":   now.Unix() + constants.DecisionsJWTExpirySeconds,
	})
	if err != nil {
		return "", err
	}
	signingInput := header + "." + claims
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("decisions: sign JWT: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func parseRSAPrivateKey(pemKey string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return nil, fmt.Errorf("decisions: invalid PEM private key")
	}
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("decisions: PKCS8 private key is not RSA")
		}
		return rsaKey, nil
	}
	rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("decisions: parse RSA private key: %w", err)
	}
	return rsaKey, nil
}

func encodeJWTPart(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("decisions: marshal JWT part: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func postTokenExchange(ctx context.Context, hc *http.Client, tokenURI, assertion string) (string, time.Time, error) {
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("decisions: build token request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	httpResp, err := hc.Do(httpReq)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("decisions: exchange JWT: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, 1<<20))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("decisions: read token response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return "", time.Time{}, fmt.Errorf("decisions: token exchange HTTP %d", httpResp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil {
		return "", time.Time{}, fmt.Errorf("decisions: decode token response: %w", err)
	}
	if tok.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("decisions: token exchange returned empty access_token")
	}
	ttl := tok.ExpiresIn - constants.DecisionsTokenSkewSeconds
	if ttl <= 0 {
		ttl = constants.DecisionsTokenSkewSeconds
	}
	return tok.AccessToken, time.Now().Add(time.Duration(ttl) * time.Second), nil
}
