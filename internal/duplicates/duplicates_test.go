package duplicates

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bperin/go-hygiene/internal/constants"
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
