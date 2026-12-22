package decisions

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientGeminiAPIRoundTripAndCacheHit(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if got := r.Header.Get("x-goog-api-key"); got != "test-key" {
			t.Errorf("x-goog-api-key = %q, want test-key", got)
		}
		var req Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Model != "gemini-decision-2" {
			t.Errorf("model = %q, want gemini-decision-2", req.Model)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"fate":   map[string]any{"type": "choice", "choice": "fold", "confidence": 0.91},
				"del":    map[string]any{"type": "noul", "noul": 0.82, "confidence": 0.82},
				"urgent": map[string]any{"type": "score", "score": 2.4, "confidence": 0.77},
			},
			"usage": map[string]any{"total_input_tokens": 120, "total_output_tokens": 0},
		})
	}))
	defer srv.Close()

	client := NewClient(Options{
		APIKey:   "test-key",
		Endpoint: srv.URL,
		CacheDir: t.TempDir(),
	})
	req := Request{
		Input: []InputItem{{Type: "text", Text: "package sample"}},
		Questions: map[string]Question{
			"fate":   {Type: "choice", Instructions: "pick fate", Criteria: map[string]string{"keep": "k", "fold": "f"}},
			"del":    {Type: "noul", Instructions: "delete?"},
			"urgent": {Type: "score", Instructions: "urgency", Criteria: ScoreCriteria{"low", "med", "high"}},
		},
	}

	resp, cached, err := client.Ask(context.Background(), req)
	if err != nil {
		t.Fatalf("Ask #1: %v", err)
	}
	if cached {
		t.Errorf("Ask #1 cached = true, want false")
	}
	if got := resp.Answers["fate"].Choice; got != "fold" {
		t.Errorf("fate = %q, want fold", got)
	}
	if got := resp.Answers["del"].NoulValue(); got != 0.82 {
		t.Errorf("del = %v, want 0.82", got)
	}
	if got := resp.Answers["urgent"].ScoreValue(); got != 2.4 {
		t.Errorf("urgent = %v, want 2.4", got)
	}

	_, cached, err = client.Ask(context.Background(), req)
	if err != nil {
		t.Fatalf("Ask #2: %v", err)
	}
	if !cached {
		t.Errorf("Ask #2 cached = false, want true")
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("server hits = %d, want 1", got)
	}
}

func TestClientVertexServiceAccountJWT(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal pkcs8: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	var tokHits atomic.Int32
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ephemeral-bearer",
			"expires_in":   3600,
		})
	}))
	defer tokSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer ephemeral-bearer" {
			t.Errorf("Authorization = %q, want Bearer ephemeral-bearer", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{"q": map[string]any{"type": "noul", "noul": 0.9}},
		})
	}))
	defer apiSrv.Close()

	credsPath := filepath.Join(t.TempDir(), "sa.json")
	credsJSON, _ := json.Marshal(map[string]string{
		"client_email": "test@example.iam.gserviceaccount.com",
		"private_key":  string(pemBytes),
		"token_uri":    tokSrv.URL,
	})
	if err := os.WriteFile(credsPath, credsJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	client := NewClient(Options{
		Project:         "demo-proj",
		Location:        "global",
		CredentialsFile: credsPath,
		Endpoint:        apiSrv.URL,
		CacheDir:        t.TempDir(),
	})
	if client.Backend() != "vertex" {
		t.Fatalf("Backend() = %q, want vertex", client.Backend())
	}
	_, _, err = client.Ask(context.Background(), Request{
		Input:     []InputItem{{Type: "text", Text: "hello"}},
		Questions: map[string]Question{"q": {Type: "noul", Instructions: "ok?"}},
	})
	if err != nil {
		t.Fatalf("Ask vertex: %v", err)
	}
	if tokHits.Load() != 1 {
		t.Errorf("token hits = %d, want 1", tokHits.Load())
	}
}

func TestClientMissingCredentialsError(t *testing.T) {
	client := NewClient(Options{CacheDir: t.TempDir()})
	_, _, err := client.Ask(context.Background(), Request{
		Input:     []InputItem{{Type: "text", Text: "x"}},
		Questions: map[string]Question{"q": {Type: "noul", Instructions: "ok?"}},
	})
	if err == nil || !strings.Contains(err.Error(), "no credentials") {
		t.Fatalf("err = %v, want missing credentials error", err)
	}
}
