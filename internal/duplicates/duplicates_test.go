package duplicates

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bperin/go-hygiene/internal/constants"
	"github.com/bperin/go-hygiene/internal/embed"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindDetectsExactCloneAndIgnoresDistinct(t *testing.T) {
	dir := t.TempDir()

	writeFile(t, dir, "a/limit.go", `package a

func parseLimitA(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n := len(raw)
	if n <= 0 {
		return fallback
	}
	if n > 100 {
		return 100
	}
	return n
}
`)

	writeFile(t, dir, "b/limit.go", `package b

func parseLimitB(input string, def int) int {
	if input == "" {
		return def
	}
	v := len(input)
	if v <= 0 {
		return def
	}
	if v > 100 {
		return 100
	}
	return v
}
`)

	writeFile(t, dir, "c/distinct.go", `package c

func sumMap(items map[string]int) int {
	total := 0
	for k, v := range items {
		if k != "" {
			total += v
		}
	}
	return total
}
`)

	pairs, err := Find(dir, Options{MinLines: 8, MinSimilarity: 0.45})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(pairs) != 1 {
		t.Fatalf("got %d pairs, want 1: %+v", len(pairs), pairs)
	}
	if pairs[0].Class != constants.DupExactClone {
		t.Errorf("pair class = %q, want %q (sim=%.2f)", pairs[0].Class, constants.DupExactClone, pairs[0].Similarity)
	}
	if len(ExactClones(pairs)) != 1 {
		t.Errorf("ExactClones len = %d, want 1", len(ExactClones(pairs)))
	}
}

func TestFindSkipDirs(t *testing.T) {
	dir := t.TempDir()

	body := `package p

func parseLimit(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n := len(raw)
	if n <= 0 {
		return fallback
	}
	if n > 100 {
		return 100
	}
	return n
}
`
	writeFile(t, dir, "a/limit.go", body)
	writeFile(t, dir, "scripts/limit.go", body)
	writeFile(t, dir, "internal/gen/limit.go", body)

	pairs, err := Find(dir, Options{
		MinLines:      8,
		MinSimilarity: 0.45,
		SkipDirs:      []string{"scripts", "internal/gen"},
	})
	if err != nil {
		t.Fatalf("Find with SkipDirs: %v", err)
	}
	if len(pairs) != 0 {
		t.Errorf("got %d pairs with SkipDirs, want 0: %+v", len(pairs), pairs)
	}
}

func TestHTTPHandlerSkeletonsDoNotFloodOverlaps(t *testing.T) {
	dir := t.TempDir()

	writeFile(t, dir, "handlers/org.go", `package handlers

import (
	"encoding/json"
	"net/http"
)

func (h *Handler) GetOrganization(w http.ResponseWriter, r *http.Request) {
	var req GetOrganizationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	org, err := h.orgService.GetOrganization(r.Context(), req.OrgID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(org)
}
`)

	writeFile(t, dir, "handlers/project.go", `package handlers

import (
	"encoding/json"
	"net/http"
)

func (h *Handler) GetProject(w http.ResponseWriter, r *http.Request) {
	var req GetProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	project, err := h.projectService.GetProject(r.Context(), req.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(project)
}
`)

	pairs, err := Find(dir, Options{MinLines: 4, MinSimilarity: constants.DefaultMinSimilarity})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(pairs) != 0 {
		t.Fatalf("expected HTTP handler skeletons below structural_overlap threshold (%.2f), got %+v",
			constants.DefaultMinSimilarity, pairs)
	}
}

func TestShortHelperCloneStillExactAtMinLines4(t *testing.T) {
	dir := t.TempDir()

	writeFile(t, dir, "a/clamp.go", `package a

func clampValue(val, limit int) int {
	if val > limit {
		return limit
	}
	return val
}
`)

	writeFile(t, dir, "b/clamp.go", `package b

func boundNumber(x, max int) int {
	if x > max {
		return max
	}
	return x
}
`)

	pairs, err := Find(dir, Options{MinLines: 4, MinSimilarity: constants.DefaultMinSimilarity})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(pairs) != 1 {
		t.Fatalf("got %d pairs, want 1: %+v", len(pairs), pairs)
	}
	if pairs[0].Class != constants.DupExactClone {
		t.Errorf("pair class = %q, want %q (sim=%.2f)", pairs[0].Class, constants.DupExactClone, pairs[0].Similarity)
	}
}

func TestAttachEmbeddingsPopulatesSimilarity(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a/clamp.go", "package a\nfunc clampValue(v, m int) int {\n\tif v > m {\n\t\treturn m\n\t}\n\treturn v\n}\n")
	writeFile(t, dir, "b/clamp.go", "package b\nfunc boundValue(x, l int) int {\n\tif x > l {\n\t\treturn l\n\t}\n\treturn x\n}\n")

	pairs, err := Find(dir, Options{MinLines: 4, MinSimilarity: constants.DefaultMinSimilarity})
	if err != nil || len(pairs) != 1 {
		t.Fatalf("Find: err=%v pairs=%+v", err, pairs)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float64{1, 0}},
				{"index": 1, "embedding": []float64{1, 0}},
			},
		})
	}))
	defer srv.Close()

	client, err := embed.NewClient(embed.Options{BaseURL: srv.URL, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if err := AttachEmbeddings(context.Background(), dir, client, pairs); err != nil {
		t.Fatalf("AttachEmbeddings: %v", err)
	}
	if pairs[0].EmbedSimilarity == nil || *pairs[0].EmbedSimilarity != 1.0 {
		t.Fatalf("EmbedSimilarity = %v, want 1.0", pairs[0].EmbedSimilarity)
	}
}
