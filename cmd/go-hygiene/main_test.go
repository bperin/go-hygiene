package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bperin/go-hygiene/internal/archmap"
)

func writeMainTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseFlagsRepeatableAndCommaSeparated(t *testing.T) {
	opts, err := parseFlags("check", []string{
		"--skip-dir", "scripts,tmp",
		"--skip-dir", "internal/gen",
		"--allow-raw-sql", "internal/infra/postgres/schema_generation.go,internal/infra/postgres/bootstrap.go",
		"--allow-raw-sql", "internal/infra/postgres/init_schema.go",
		"--allow-const-file", "internal/models/constants.go,internal/config/defaults.go",
		"--allow-const-file", "internal/other/constants.go",
		"./myrepo",
	})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	wantSkip := []string{"scripts", "tmp", "internal/gen"}
	if !reflect.DeepEqual(opts.SkipDirs, wantSkip) {
		t.Errorf("SkipDirs = %v, want %v", opts.SkipDirs, wantSkip)
	}
	wantAllow := []string{
		"internal/infra/postgres/schema_generation.go",
		"internal/infra/postgres/bootstrap.go",
		"internal/infra/postgres/init_schema.go",
	}
	if !reflect.DeepEqual(opts.AllowRawSQL, wantAllow) {
		t.Errorf("AllowRawSQL = %v, want %v", opts.AllowRawSQL, wantAllow)
	}
	wantConstFiles := []string{
		"internal/models/constants.go",
		"internal/config/defaults.go",
		"internal/other/constants.go",
	}
	if !reflect.DeepEqual(opts.AllowConstFiles, wantConstFiles) {
		t.Errorf("AllowConstFiles = %v, want %v", opts.AllowConstFiles, wantConstFiles)
	}
	if opts.TargetDir != "./myrepo" {
		t.Errorf("TargetDir = %q, want ./myrepo", opts.TargetDir)
	}
}

func TestRunCheckRespectsFlagsAndStillBlocksProdViolations(t *testing.T) {
	dir := t.TempDir()

	writeMainTestFile(t, dir, "scripts/script.go", `package scripts
import "os"
func Read() string { return os.Getenv("SKIPPED") }
`)
	writeMainTestFile(t, dir, "internal/infra/postgres/schema_generation.go", `package postgres
func Bootstrap(d interface{ Exec(string) }) {
	d.Exec("SELECT id FROM pg_tables")
}
`)
	writeMainTestFile(t, dir, "internal/integrationtest/helper.go", `package integrationtest
func Clean(d interface{ Exec(string) }) {
	d.Exec("DELETE FROM users")
}
`)

	cleanArgs := []string{
		"check",
		"--skip-dir", "scripts",
		"--allow-raw-sql", "internal/infra/postgres/schema_generation.go",
		dir,
	}
	if code := run(cleanArgs); code != 0 {
		t.Fatalf("run(clean) exit code = %d, want 0", code)
	}

	writeMainTestFile(t, dir, "internal/app/bad.go", `package app
import "os"
func Bad() string { return os.Getenv("BLOCK_ME") }
`)
	if code := run(cleanArgs); code != 1 {
		t.Fatalf("run(with prod env_outside_config) exit code = %d, want 1", code)
	}
}

func TestRunMapAndCheckModes(t *testing.T) {
	dir := t.TempDir()
	writeMainTestFile(t, dir, "go.mod", "module example.com/sample\n\ngo 1.24\n")
	writeMainTestFile(t, dir, "internal/core/core.go", `package core
func Answer() int { return 42 }
`)
	writeMainTestFile(t, dir, "cmd/sample/main.go", `package main
import "example.com/sample/internal/core"
func main() { _ = core.Answer() }
`)

	rep, err := archmap.Analyze(dir, archmap.Options{})
	if err != nil {
		t.Fatalf("archmap.Analyze: %v", err)
	}
	docPath := filepath.Join(dir, "ARCHITECTURE.md")
	writeMainTestFile(t, dir, "ARCHITECTURE.md", "# Arch\n\n"+archmap.RenderMarkdown(rep)+"\n")

	if code := run([]string{"map", "--check", docPath, dir}); code != 0 {
		t.Fatalf("run(map --check match) = %d, want 0", code)
	}
	writeMainTestFile(t, dir, "ARCHITECTURE.md", "# Arch\n\n<!-- go-hygiene:map:start -->\nstale\n<!-- go-hygiene:map:end -->\n")
	if code := run([]string{"map", "--check", docPath, dir}); code != 1 {
		t.Fatalf("run(map --check drift) = %d, want 1", code)
	}
	writeMainTestFile(t, dir, "ARCHITECTURE.md", "# Arch without markers\n")
	if code := run([]string{"map", "--check", docPath, dir}); code != 1 {
		t.Fatalf("run(map --check missing) = %d, want 1", code)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float64{1, 0}},
				{"index": 1, "embedding": []float64{0, 1}},
			},
		})
	}))
	defer srv.Close()

	if code := run([]string{"map", "--json", "--embed-url", srv.URL, "--embed-model", "test-embed", dir}); code != 0 {
		t.Fatalf("run(map --json --embed-url) = %d, want 0", code)
	}
}

func TestRunMapAndDuplicatesRejectUnreachableEmbedURL(t *testing.T) {
	dir := t.TempDir()
	writeMainTestFile(t, dir, "go.mod", "module example.com/sample\n\ngo 1.24\n")
	writeMainTestFile(t, dir, "a/a.go", "package a\nfunc Clamp(v, m int) int {\n\tif v > m {\n\t\treturn m\n\t}\n\treturn v\n}\n")
	writeMainTestFile(t, dir, "b/b.go", "package b\nfunc Bound(x, l int) int {\n\tif x > l {\n\t\treturn l\n\t}\n\treturn x\n}\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()

	if code := run([]string{"map", "--embed-url", srv.URL, dir}); code != 2 {
		t.Fatalf("run(map bad embed) = %d, want 2", code)
	}
	if code := run([]string{"duplicates", "--min-dup-lines", "4", "--embed-url", srv.URL, dir}); code != 2 {
		t.Fatalf("run(duplicates bad embed) = %d, want 2", code)
	}
}

func TestRunCheckFailSOLIDFlag(t *testing.T) {
	dir := t.TempDir()
	writeMainTestFile(t, dir, "internal/svc/svc.go", `package svc
type Big interface {
	A()
	B()
	C()
	D()
	E()
	F()
}
`)
	if code := run([]string{"check", dir}); code != 0 {
		t.Fatalf("run(check default warning-first) = %d, want 0", code)
	}
	if code := run([]string{"check", "--fail-solid", dir}); code != 1 {
		t.Fatalf("run(check --fail-solid) = %d, want 1", code)
	}

	switchDir := t.TempDir()
	writeMainTestFile(t, switchDir, "internal/sw/sw.go", `package sw
type A struct{}
type B struct{}
type C struct{}
type D struct{}
func Run(v any) int {
	switch v.(type) {
	case *A:
		return 1
	case *B:
		return 2
	case *C:
		return 3
	case *D:
		return 4
	}
	return 0
}
`)
	if code := run([]string{"check", "--fail-solid", switchDir}); code != 0 {
		t.Fatalf("run(check --fail-solid concrete_type_switch advisory) = %d, want 0", code)
	}
}

func TestParseFlagsDeadcode(t *testing.T) {
	opts, err := parseFlags("deadcode", []string{
		"--entry", "./cmd/go-hygiene,./cmd/other",
		"--entry", "./cmd/third",
		"--allow-prefix", "internal/consumer,pkg/api",
		"--allow-prefix", "internal/jev",
		"--fail",
		"./myrepo",
	})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	wantEntry := []string{"./cmd/go-hygiene", "./cmd/other", "./cmd/third"}
	if !reflect.DeepEqual(opts.EntryPackages, wantEntry) {
		t.Errorf("EntryPackages = %v, want %v", opts.EntryPackages, wantEntry)
	}
	wantAllow := []string{"internal/consumer", "pkg/api", "internal/jev"}
	if !reflect.DeepEqual(opts.AllowPrefixes, wantAllow) {
		t.Errorf("AllowPrefixes = %v, want %v", opts.AllowPrefixes, wantAllow)
	}
	if !opts.Fail {
		t.Errorf("Fail = false, want true")
	}
	if opts.TargetDir != "./myrepo" {
		t.Errorf("TargetDir = %q, want ./myrepo", opts.TargetDir)
	}
}
