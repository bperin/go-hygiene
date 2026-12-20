package embed

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResolveEndpoint(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://localhost:11434", "http://localhost:11434/v1/embeddings"},
		{"http://localhost:11434/", "http://localhost:11434/v1/embeddings"},
		{"https://api.example.com/v1", "https://api.example.com/v1/embeddings"},
		{"https://api.example.com/v1/embeddings", "https://api.example.com/v1/embeddings"},
		{"https://api.example.com/custom/embeddings", "https://api.example.com/custom/embeddings"},
	}
	for _, tc := range cases {
		got, err := resolveEndpoint(tc.in)
		if err != nil {
			t.Errorf("resolveEndpoint(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("resolveEndpoint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if _, err := resolveEndpoint("ftp://bad.host"); err == nil {
		t.Error("expected error for non-http scheme")
	}
}

func TestClientCachesAndOrdersVectors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("path = %q, want /v1/embeddings", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q, want Bearer secret", got)
		}
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode req: %v", err)
		}
		if req.Model != "demo-embed" || len(req.Input) != 2 {
			t.Errorf("unexpected req: %+v", req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 1, "embedding": []float64{0, 1}},
				{"index": 0, "embedding": []float64{1, 0}},
			},
		})
	}))
	defer srv.Close()

	client, err := NewClient(Options{
		BaseURL:  srv.URL,
		Model:    "demo-embed",
		APIKey:   "secret",
		CacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	vecs1, err := client.Embed(context.Background(), []string{"first", "second"})
	if err != nil {
		t.Fatalf("Embed 1: %v", err)
	}
	if len(vecs1) != 2 || vecs1[0][0] != 1 || vecs1[1][1] != 1 {
		t.Fatalf("unexpected vectors: %+v", vecs1)
	}

	vecs2, err := client.Embed(context.Background(), []string{"first", "second"})
	if err != nil {
		t.Fatalf("Embed 2: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("HTTP calls = %d, want 1 (cache hit)", calls.Load())
	}
	if len(vecs2) != 2 || vecs2[0][0] != 1 {
		t.Fatalf("unexpected cached vectors: %+v", vecs2)
	}
}

func TestClientOptionalAuthAndError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected Authorization header: %q", got)
		}
		http.Error(w, "model unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client, err := NewClient(Options{
		BaseURL:  srv.URL,
		CacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.Embed(context.Background(), []string{"hi"})
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v, want HTTP 503 error", err)
	}
}

func TestCosineAndCentroid(t *testing.T) {
	if got := CosineSimilarity([]float64{1, 0}, []float64{1, 0}); math.Abs(got-1.0) > 1e-9 {
		t.Errorf("identical cosine = %f, want 1", got)
	}
	if got := CosineSimilarity([]float64{1, 0}, []float64{0, 1}); math.Abs(got) > 1e-9 {
		t.Errorf("orthogonal cosine = %f, want 0", got)
	}
	c := Centroid([][]float64{{1, 0}, {0, 1}})
	if len(c) != 2 || math.Abs(c[0]-0.5) > 1e-9 || math.Abs(c[1]-0.5) > 1e-9 {
		t.Errorf("centroid = %+v, want [0.5 0.5]", c)
	}
}
