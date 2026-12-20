package scan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bperin/go-hygiene/internal/constants"
)

func writeTempFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanDetectsViolationsAndSkipsFalsePositives(t *testing.T) {
	dir := t.TempDir()

	// Clean HTTP handler with r.URL.Query() + typed domain enum + context domain setter.
	writeTempFile(t, dir, "internal/api/clean.go", `package api

import (
	"context"
	"net/http"
)

type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

type Store struct{ role Role }

func (s *Store) SetRole(ctx context.Context, r Role) error {
	s.role = r
	return nil
}

func Handler(r *http.Request) string {
	return r.URL.Query().Get("search")
}
`)

	// File with real violations.
	writeTempFile(t, dir, "internal/bad/bad.go", `package bad

import (
	"context"
	"os"
)

const timeoutSeconds = 30

func init() {}

type Service struct{ dep any }

func (s *Service) SetDep(d any) {
	s.dep = d
}

type db interface {
	Query(q string) error
}

func Run(d db) {
	_ = os.Getenv("FOO")
	_ = d.Query("SELECT id FROM users")
	_ = context.Background()
}
`)

	// Allowed config env read.
	writeTempFile(t, dir, "internal/config/config.go", `package config
import "os"
func Get() string { return os.Getenv("OK") }
`)

	// Allowed sqlc generated file.
	writeTempFile(t, dir, "internal/bad/sqlc/q.sql.go", `package sqlc
func Q() string { return "SELECT id FROM users" }
`)

	// DDD layer directory under internal/.
	writeTempFile(t, dir, "internal/orders/domain/order.go", `package domain
type Order struct{}
`)

	// Test file with raw SQL (non-blocking by default, blocking with failTestSQL).
	writeTempFile(t, dir, "internal/bad/bad_test.go", `package bad
func helper(d interface{ Exec(string) }) {
	d.Exec("INSERT INTO users VALUES (1)")
}
`)

	res, err := Scan(dir, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	assertCount := func(rule string, prod, test int) {
		t.Helper()
		got := res.Counts[rule]
		if got.Prod != prod || got.Test != test {
			t.Errorf("rule %s: got (prod=%d, test=%d), want (prod=%d, test=%d)", rule, got.Prod, got.Test, prod, test)
		}
	}

	assertCount(constants.RuleEnvOutsideConfig, 1, 0)
	assertCount(constants.RuleHiddenConst, 1, 0)
	assertCount(constants.RuleInitFunc, 1, 0)
	assertCount(constants.RuleWiringSetter, 1, 0)
	assertCount(constants.RuleCtxBackground, 1, 0)
	assertCount(constants.RuleDDDLayerDir, 1, 0)
	assertCount(constants.RuleRawSQL, 2, 2) // call + string literal in both bad.go and bad_test.go

	if got := len(res.BlockingFindings(false, false)); got != 7 {
		t.Errorf("blocking (failTestSQL=false) = %d, want 7; got %+v", got, res.BlockingFindings(false, false))
	}
	if got := len(res.BlockingFindings(true, false)); got != 9 {
		t.Errorf("blocking (failTestSQL=true) = %d, want 9", got)
	}
}

func TestScanSkipDirsIntegrationTestSessionProtocolAndAllowRawSQL(t *testing.T) {
	dir := t.TempDir()

	// Skipped by dir name.
	writeTempFile(t, dir, "scripts/tool.go", `package scripts
import "os"
func Read() string { return os.Getenv("IGNORED") }
`)

	// Skipped by repo-relative path.
	writeTempFile(t, dir, "internal/gen/helper.go", `package gen
import "os"
func Read() string { return os.Getenv("IGNORED_REL") }
`)

	// Same basename "gen" under a different path must NOT be skipped.
	writeTempFile(t, dir, "internal/other/gen/real.go", `package gen
import "os"
func Read() string { return os.Getenv("REAL_ENV") }
`)

	// Shared integration test harness package must be classified as test.
	writeTempFile(t, dir, "internal/integrationtest/harness.go", `package integrationtest
func Setup(d interface{ Exec(string) }) {
	d.Exec("DELETE FROM items")
}
`)

	// Substring match "integrationtester" must stay prod.
	writeTempFile(t, dir, "internal/integrationtester/prod.go", `package integrationtester
func Run(d interface{ Exec(string) }) {
	d.Exec("DELETE FROM items")
}
`)

	// PostgreSQL LISTEN / UNLISTEN session protocol commands must not be raw_sql.
	writeTempFile(t, dir, "internal/pubsub/listen.go", `package pubsub
import "context"
func Sub(ctx context.Context, conn interface{ Exec(context.Context, string) }, ch string) {
	conn.Exec(ctx, "LISTEN "+ch)
	conn.Exec(ctx, "unlisten "+ch)
	conn.Exec(ctx, "UNLISTEN *")
}
func SubNoCtx(conn interface{ Exec(string) }, ch string) {
	conn.Exec("listen " + ch + "_events")
}
`)

	// Explicitly allowlisted DDL/bootstrap file: raw_sql skipped, env_outside_config still flagged.
	writeTempFile(t, dir, "internal/infra/postgres/schema_generation.go", `package postgres
import "os"
func Bootstrap(d interface{ Exec(string) }) string {
	d.Exec("SELECT id FROM pg_tables")
	return os.Getenv("STILL_BLOCKED")
}
`)

	// Root main.go entrypoint may use context.Background() without ctx_background warning.
	writeTempFile(t, dir, "main.go", `package main
import "context"
func main() {
	_ = context.Background()
}
`)

	res, err := Scan(dir, Options{
		SkipDirs:    []string{"scripts", "internal/gen"},
		AllowRawSQL: []string{"./internal/infra/postgres/schema_generation.go"},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	assertCount := func(rule string, prod, test int) {
		t.Helper()
		got := res.Counts[rule]
		if got.Prod != prod || got.Test != test {
			t.Errorf("rule %s: got (prod=%d, test=%d), want (prod=%d, test=%d); findings=%+v", rule, got.Prod, got.Test, prod, test, res.Findings)
		}
	}

	// env_outside_config: internal/other/gen/real.go + schema_generation.go
	assertCount(constants.RuleEnvOutsideConfig, 2, 0)
	// raw_sql: prod in integrationtester (call + literal), test in integrationtest (call + literal)
	assertCount(constants.RuleRawSQL, 2, 2)
	// ctx_background: root main.go is treated as a command entrypoint.
	assertCount(constants.RuleCtxBackground, 0, 0)

	// Blocking (failTestSQL=false): 2 env_outside_config + 2 prod raw_sql = 4.
	if got := len(res.BlockingFindings(false, false)); got != 4 {
		t.Errorf("blocking (failTestSQL=false) = %d, want 4; got %+v", got, res.BlockingFindings(false, false))
	}
	// Blocking (failTestSQL=true): + 2 test raw_sql = 6.
	if got := len(res.BlockingFindings(true, false)); got != 6 {
		t.Errorf("blocking (failTestSQL=true) = %d, want 6; got %+v", got, res.BlockingFindings(true, false))
	}
}

func TestScanTypeAliasShimAndAllowConstFile(t *testing.T) {
	dir := t.TempDir()

	// Cross-package and primitive type aliases in prod must block.
	writeTempFile(t, dir, "internal/alias/alias.go", `package alias

import "bytes"

type Foo = bytes.Buffer
type chunkSize = int
`)

	// Defined domain enum type + const must be clean (0 findings).
	writeTempFile(t, dir, "internal/runs/state.go", `package runs

type RunState string

const StateQueued RunState = "queued"
`)

	// Allowlisted constant file may hold untyped/builtin constants without findings.
	writeTempFile(t, dir, "internal/models/constants.go", `package models

const DefaultModel = "gemini-3.5-flash-lite"
`)

	// Non-allowlisted constant file must still trigger hidden_const.
	writeTempFile(t, dir, "internal/other/constants.go", `package other

const OtherModel = "bad"
`)

	// Type aliases in test files do not block.
	writeTempFile(t, dir, "internal/alias/alias_test.go", `package alias

type testBuf = int
`)

	res, err := Scan(dir, Options{
		AllowConstFiles: []string{"./internal/models/constants.go"},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	assertCount := func(rule string, prod, test int) {
		t.Helper()
		got := res.Counts[rule]
		if got.Prod != prod || got.Test != test {
			t.Errorf("rule %s: got (prod=%d, test=%d), want (prod=%d, test=%d); findings=%+v", rule, got.Prod, got.Test, prod, test, res.Findings)
		}
	}

	assertCount(constants.RuleTypeAliasShim, 2, 0)
	assertCount(constants.RuleHiddenConst, 1, 0)

	blocking := res.BlockingFindings(false, false)
	if len(blocking) != 3 {
		t.Errorf("blocking = %d, want 3; got %+v", len(blocking), blocking)
	}
}

func TestScanHardcodedLiteralVar(t *testing.T) {
	dir := t.TempDir()

	// Hardcoded literal vars outside config/constants must block.
	writeTempFile(t, dir, "internal/vars/bad.go", `package vars

import (
	"errors"
	"regexp"
	"time"
)

var prompt = "hardcoded"
var limit = 42
var errBoom = errors.New("boom")
var pat = regexp.MustCompile("abc")
var wait = time.Duration(5)
var tags = []string{"a", "b"}
`)

	// Allowlisted constant file suppresses both const and literal var.
	writeTempFile(t, dir, "internal/models/constants.go", `package models

const DefaultModel = "gemini-3.5-flash-lite"
var DefaultPrompt = "allowed"
`)

	res, err := Scan(dir, Options{
		AllowConstFiles: []string{"./internal/models/constants.go"},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	got := res.Counts[constants.RuleHiddenConst]
	if got.Prod != 2 || got.Test != 0 {
		t.Errorf("rule hidden_const: got (prod=%d, test=%d), want (prod=2, test=0); findings=%+v", got.Prod, got.Test, res.Findings)
	}
	blocking := res.BlockingFindings(false, false)
	if len(blocking) != 2 {
		t.Errorf("blocking = %d, want 2; got %+v", len(blocking), blocking)
	}
}
