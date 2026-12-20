package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
