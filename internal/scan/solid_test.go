package scan

import (
	"testing"

	"github.com/bperin/go-hygiene/internal/constants"
)

func TestScanSOLIDRulesWarningFirstAndFailSOLID(t *testing.T) {
	dir := t.TempDir()
	writeTempFile(t, dir, "go.mod", "module example.com/app\n\ngo 1.24\n")

	// fat_interface: exported interface with 6 explicit methods (> 5).
	// Small/embedded/unexported interfaces must NOT trigger.
	writeTempFile(t, dir, "internal/orders/contracts.go", `package orders

import "io"

type FatService interface {
	io.Reader
	A()
	B()
	C()
	D()
	E()
	F()
}

type OkService interface {
	io.Reader
	A()
	B()
	C()
	D()
	E()
}

type unexportedBig interface {
	A()
	B()
	C()
	D()
	E()
	F()
}
`)

	// producer_interface: cross-file interface + same-file interface + (Iface, error).
	// Concrete, pointer, and external-package interface returns must NOT trigger.
	writeTempFile(t, dir, "internal/orders/service.go", `package orders

import "io"

type Store interface {
	Load()
}

type concrete struct{}

func NewFatService() FatService { return nil }
func NewStore() (Store, error)  { return nil, nil }
func NewConcrete() *concrete    { return &concrete{} }
func NewReader() io.Reader      { return nil }
func News() FatService          { return nil }
`)

	// fat_struct: 13 fields (> 12) flagged; 12 fields allowed.
	writeTempFile(t, dir, "internal/orders/types.go", `package orders

type FatStruct struct {
	F1, F2 string
	F3     string
	F4     string
	F5     string
	F6     string
	F7     string
	F8     string
	F9     string
	F10    string
	F11    string
	F12    string
	F13    string
}

type OkStruct struct {
	F1  string
	F2  string
	F3  string
	F4  string
	F5  string
	F6  string
	F7  string
	F8  string
	F9  string
	F10 string
	F11 string
	F12 string
}
`)

	// feature_imports_infra: feature package importing internal/infra/postgres flagged.
	writeTempFile(t, dir, "internal/orders/repo.go", `package orders

import _ "example.com/app/internal/infra/postgres"

func Use() {}
`)

	// Allowed composition/infra/config packages importing internal/infra/*.
	writeTempFile(t, dir, "cmd/app/main.go", `package main
import _ "example.com/app/internal/infra/postgres"
func main() {}
`)
	writeTempFile(t, dir, "internal/api/router.go", `package api
import _ "example.com/app/internal/infra/postgres"
func Route() {}
`)
	writeTempFile(t, dir, "internal/infra/worker/run.go", `package worker
import _ "example.com/app/internal/infra/postgres"
func Run() {}
`)
	writeTempFile(t, dir, "internal/config/db.go", `package config
import _ "example.com/app/internal/infra/postgres"
func DB() {}
`)

	// concrete_type_switch: >= 4 concrete arms flagged (advisory only even with --fail-solid).
	// Pure go/ast node switches must be skipped.
	writeTempFile(t, dir, "internal/orders/dispatch.go", `package orders

import "go/ast"

type Alpha struct{}
type Beta struct{}
type Gamma struct{}
type Delta struct{}

func Dispatch(v any) int {
	switch v.(type) {
	case *Alpha:
		return 1
	case *Beta:
		return 2
	case *Gamma:
		return 3
	case *Delta:
		return 4
	default:
		return 0
	}
}

func WalkAST(n ast.Node) int {
	switch n.(type) {
	case *ast.Ident:
		return 1
	case *ast.CallExpr:
		return 2
	case *ast.FuncDecl:
		return 3
	case *ast.GenDecl:
		return 4
	}
	return 0
}
`)

	// Test files must NOT trigger any SOLID rules.
	writeTempFile(t, dir, "internal/orders/orders_test.go", `package orders

import _ "example.com/app/internal/infra/postgres"

type TestFat interface {
	A()
	B()
	C()
	D()
	E()
	F()
}
`)

	res, err := Scan(dir, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	assertProdCount := func(rule string, want int) {
		t.Helper()
		got := res.Counts[rule]
		if got.Prod != want || got.Test != 0 {
			t.Errorf("rule %s: got (prod=%d, test=%d), want (prod=%d, test=0); findings=%+v",
				rule, got.Prod, got.Test, want, res.Findings)
		}
	}

	assertProdCount(constants.RuleFatInterface, 1)
	assertProdCount(constants.RuleProducerInterface, 2)
	assertProdCount(constants.RuleFeatureImportsInfra, 1)
	assertProdCount(constants.RuleFatStruct, 1)
	assertProdCount(constants.RuleConcreteTypeSwitch, 1)

	// Default (warning-first): 0 blocking findings.
	if got := res.BlockingFindings(false, false); len(got) != 0 {
		t.Errorf("blocking (failSOLID=false) = %d, want 0; got %+v", len(got), got)
	}

	// With --fail-solid: 4 structural rules block (1+2+1+1 = 5); concrete_type_switch stays warning.
	blocking := res.BlockingFindings(false, true)
	if len(blocking) != 5 {
		t.Errorf("blocking (failSOLID=true) = %d, want 5; got %+v", len(blocking), blocking)
	}
	for _, f := range blocking {
		if f.Rule == constants.RuleConcreteTypeSwitch {
			t.Errorf("concrete_type_switch must remain warning-only even with failSOLID=true: %+v", f)
		}
	}
}

func TestScanFeatureImportsInfraSkipsWithoutGoMod(t *testing.T) {
	dir := t.TempDir()
	writeTempFile(t, dir, "internal/orders/repo.go", `package orders
import _ "example.com/app/internal/infra/postgres"
func Use() {}
`)

	res, err := Scan(dir, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got := res.Counts[constants.RuleFeatureImportsInfra].Prod; got != 0 {
		t.Errorf("expected feature_imports_infra skipped without go.mod, got %d (%+v)", got, res.Findings)
	}
}
