package archmap

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestAnalyzeInventorySplitEnvyAndWrapper(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.com/demo\n\ngo 1.24\n")

	// Package alpha: two disconnected symbol clusters of size >= 2 -> split_candidate.
	writeFile(t, dir, "internal/alpha/a.go", `package alpha

type Billing struct{}
func (b *Billing) Charge() int { return b.Total() }
func (b *Billing) Total() int { return 1 }

type Mailer struct{}
func (m *Mailer) Send() string { return m.Format() }
func (m *Mailer) Format() string { return "hi" }
`)

	// Package beta: core logic with exported helpers.
	writeFile(t, dir, "internal/beta/beta.go", `package beta

func One() int { return 1 }
func Two() int { return 2 }
func Three() int { return 3 }
func Sum() int { return One() + Two() + Three() }
`)

	// Package gamma: misplaced_file pointing to beta (> 0.5, >= 3 refs).
	writeFile(t, dir, "internal/gamma/envy.go", `package gamma

import "example.com/demo/internal/beta"

func Combined() int {
	return beta.One() + beta.Two() + beta.Three() + beta.Sum()
}
`)

	// Package gamma: tiny file (< 3 refs) must NOT trigger misplaced_file.
	writeFile(t, dir, "internal/gamma/tiny.go", `package gamma

import "example.com/demo/internal/beta"

func Tiny() int { return beta.One() }
`)

	// Package wrap: pure forwarding package to beta -> thin_wrapper.
	writeFile(t, dir, "internal/wrap/wrap.go", `package wrap

import "example.com/demo/internal/beta"

func One() int { return beta.One() }
func Two() int { return beta.Two() }
`)

	// Entrypoint main: ignored for envy/wrapper anomalies.
	writeFile(t, dir, "cmd/demo/main.go", `package main

import "example.com/demo/internal/beta"

func main() {
	_ = beta.One() + beta.Two() + beta.Three()
}
`)

	rep, err := Analyze(dir, Options{MinClusterSize: 2, EnvyRatio: 0.5})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if rep.Module != "example.com/demo" {
		t.Fatalf("module = %q, want example.com/demo", rep.Module)
	}

	pkgByPath := map[string]Package{}
	for _, p := range rep.Packages {
		pkgByPath[p.Path] = p
	}
	if beta := pkgByPath["internal/beta"]; beta.FanIn != 3 {
		t.Errorf("beta fan-in = %d, want 3", beta.FanIn)
	}

	var gotSplit, gotEnvy, gotWrapper bool
	for _, a := range rep.Anomalies {
		switch a.Kind {
		case constants.AnomalySplitCandidate:
			if a.Package == "internal/alpha" {
				gotSplit = true
			}
		case constants.AnomalyMisplacedFile:
			if a.File == "internal/gamma/tiny.go" {
				t.Errorf("unexpected misplaced_file on tiny file: %+v", a)
			}
			if a.File == "internal/gamma/envy.go" && a.TargetPackage == "internal/beta" {
				gotEnvy = true
			}
		case constants.AnomalyThinWrapper:
			if a.Package == "internal/wrap" && a.TargetPackage == "internal/beta" {
				gotWrapper = true
			}
		}
	}
	if !gotSplit || !gotEnvy || !gotWrapper {
		t.Fatalf("missing anomalies split=%v envy=%v wrapper=%v; got %+v",
			gotSplit, gotEnvy, gotWrapper, rep.Anomalies)
	}
}

func TestSplitIdentifierAndTFIDFCosine(t *testing.T) {
	got := splitIdentifier("parseHTTPServer_config")
	want := []string{"parse", "http", "server", "config"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("splitIdentifier = %v, want %v", got, want)
	}
	a := map[string]float64{"auth": 1, "token": 1}
	b := map[string]float64{"auth": 1, "token": 1}
	c := map[string]float64{"sql": 1, "query": 1}
	if sim := CosineSimilarity(a, b); math.Abs(sim-1.0) > 1e-9 {
		t.Errorf("identical cosine = %f, want 1", sim)
	}
	if sim := CosineSimilarity(a, c); math.Abs(sim) > 1e-9 {
		t.Errorf("orthogonal cosine = %f, want 0", sim)
	}
}

func TestRenderAndCheckMarkdownDeterminism(t *testing.T) {
	rep := Report{
		Module: "example.com/app",
		Files:  2,
		LOC:    40,
		Packages: []Package{
			{Path: "cmd/app", Name: "main", Files: 1, LOC: 10, InternalImports: []string{"internal/core"}, FanOut: 1},
			{Path: "internal/core", Name: "core", Files: 1, LOC: 30, ExportedFuncs: 2, FanIn: 1, TopTerms: []string{"core"}},
		},
		Edges: []Edge{{From: "cmd/app", To: "internal/core"}},
	}
	md1 := RenderMarkdown(rep)
	md2 := RenderMarkdown(rep)
	if md1 != md2 {
		t.Fatal("RenderMarkdown is not deterministic")
	}
	if !strings.Contains(md1, "```mermaid") {
		t.Error("expected Mermaid graph for <= 40 edges")
	}

	dir := t.TempDir()
	docPath := filepath.Join(dir, "ARCHITECTURE.md")
	writeFile(t, dir, "ARCHITECTURE.md", "# Arch\n\n"+md1+"\n")

	ok, _, err := CheckMarkdown(docPath, rep)
	if err != nil || !ok {
		t.Fatalf("CheckMarkdown(match) ok=%v err=%v", ok, err)
	}

	writeFile(t, dir, "ARCHITECTURE.md", "# Arch\n\n"+strings.Replace(md1, "LOC: 40", "LOC: 99", 1)+"\n")
	ok, msg, err := CheckMarkdown(docPath, rep)
	if err != nil || ok || !strings.Contains(msg, "drift") {
		t.Fatalf("CheckMarkdown(drift) ok=%v msg=%q err=%v", ok, msg, err)
	}

	writeFile(t, dir, "ARCHITECTURE.md", "# No markers\n")
	ok, msg, err = CheckMarkdown(docPath, rep)
	if err != nil || ok || !strings.Contains(msg, "missing start marker") {
		t.Fatalf("CheckMarkdown(missing) ok=%v msg=%q err=%v", ok, msg, err)
	}

	// Verify Mermaid omitted when edges > 40.
	var manyEdges []Edge
	for i := 0; i <= constants.DefaultMaxMermaidEdge; i++ {
		manyEdges = append(manyEdges, Edge{From: fmt.Sprintf("p%d", i), To: "internal/core"})
	}
	rep.Edges = manyEdges
	if strings.Contains(RenderMarkdown(rep), "```mermaid") {
		t.Error("expected Mermaid graph omitted when edges > 40")
	}
}

func TestAttachEmbeddings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float64{1, 0}},
				{"index": 1, "embedding": []float64{0, 1}},
			},
		})
	}))
	defer srv.Close()

	client, err := embed.NewClient(embed.Options{BaseURL: srv.URL, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	rep := Report{
		Packages: []Package{
			{Path: "internal/a", Name: "a", TopTerms: []string{"auth"}},
			{Path: "internal/b", Name: "b", TopTerms: []string{"billing"}},
		},
	}
	if err := AttachEmbeddings(context.Background(), client, &rep); err != nil {
		t.Fatalf("AttachEmbeddings: %v", err)
	}
	if rep.Packages[0].CentroidSimilarity == nil || rep.Packages[1].CentroidSimilarity == nil {
		t.Fatalf("expected centroid similarities populated: %+v", rep.Packages)
	}
}
