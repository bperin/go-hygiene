package jev

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/scan"
)

func TestClientCachesAndParsesNoulAndChoice(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("Authorization = %q, want Bearer test-key", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"c1_sql_class":     map[string]any{"type": "choice", "choice": "test_fixture_sql"},
				"c1_needs_cleanup": map[string]any{"type": "noul", "noul": 0.82},
			},
		})
	}))
	defer srv.Close()

	repo := t.TempDir()
	srcPath := filepath.Join(repo, "foo_test.go")
	if err := os.WriteFile(srcPath, []byte("package foo\nfunc f() {\n\tdb.Exec(\"INSERT INTO t VALUES (1)\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	client := NewClient(Options{
		APIKey:   "test-key",
		Endpoint: srv.URL,
		CacheDir: t.TempDir(),
	})

	res := scan.Result{
		Repo: repo,
		Files: []scan.FileSummary{{
			Path: "foo_test.go",
			Kind: "test",
			Findings: []scan.Finding{{
				Rule: "raw_sql",
				Kind: "test",
				Path: "foo_test.go",
				Line: 3,
			}},
		}},
	}

	verdicts, err := client.TriageHygiene(context.Background(), res)
	if err != nil {
		t.Fatalf("TriageHygiene 1: %v", err)
	}
	if len(verdicts) != 1 || verdicts[0].Action != "refactor" || verdicts[0].SQLClass != "test_fixture_sql" {
		t.Fatalf("unexpected verdicts: %+v", verdicts)
	}

	// Second identical call must hit cache.
	if _, err := client.TriageHygiene(context.Background(), res); err != nil {
		t.Fatalf("TriageHygiene 2: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("HTTP calls = %d, want 1 (cache hit)", calls.Load())
	}
}

func TestTriageDuplicatesParsesChoice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"p1": map[string]any{"type": "choice", "choice": "same_behavior", "confidence": 0.91},
			},
		})
	}))
	defer srv.Close()

	repo := t.TempDir()
	_ = os.WriteFile(filepath.Join(repo, "a.go"), []byte("package p\nfunc a() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "b.go"), []byte("package p\nfunc b() {}\n"), 0o644)

	client := NewClient(Options{
		APIKey:   "test-key",
		Endpoint: srv.URL,
		CacheDir: t.TempDir(),
	})

	pairs := []duplicates.Pair{{
		Class:      "structural_overlap",
		Similarity: 0.65,
		A:          duplicates.FuncRef{Path: "a.go", Name: "a", StartLine: 1, EndLine: 2},
		B:          duplicates.FuncRef{Path: "b.go", Name: "b", StartLine: 1, EndLine: 2},
	}}

	verdicts, err := client.TriageDuplicates(context.Background(), repo, pairs)
	if err != nil {
		t.Fatalf("TriageDuplicates: %v", err)
	}
	if len(verdicts) != 1 || verdicts[0].Choice != "same_behavior" || verdicts[0].Confidence != 0.91 {
		t.Fatalf("unexpected verdicts: %+v", verdicts)
	}
}
