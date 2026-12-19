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

	if got := len(res.BlockingFindings(false)); got != 7 {
		t.Errorf("blocking (failTestSQL=false) = %d, want 7; got %+v", got, res.BlockingFindings(false))
	}
	if got := len(res.BlockingFindings(true)); got != 9 {
		t.Errorf("blocking (failTestSQL=true) = %d, want 9", got)
	}
}
