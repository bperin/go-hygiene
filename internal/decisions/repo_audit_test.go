package decisions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bperin/go-hygiene/internal/constants"
	"github.com/bperin/go-hygiene/internal/scan"
)

func TestRankFileSnapshotsExcludesTestsAndRanksSignals(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "plain.go", "package p\n\nfunc plain() int { return 1 }\n")
	writeFile(t, dir, "hotspot.go", `package p

import (
	"regexp"
	"sync"
)

var reA = regexp.MustCompile("a+")
var reB = regexp.MustCompile("b+")

type worker struct {
	mu sync.Mutex
	wg sync.WaitGroup
}
`)
	writeFile(t, dir, "huge_test.go", "package p\n\nfunc TestHuge(t *testing.T) {}\n")

	res := scan.Result{
		Files: []scan.FileSummary{
			{Path: "plain.go", Kind: constants.KindProd, LOC: 200},
			{Path: "hotspot.go", Kind: constants.KindProd, LOC: 120},
			{Path: "huge_test.go", Kind: constants.KindTest, LOC: 5000},
		},
	}

	got := rankFileSnapshots(dir, res, nil, false)
	if len(got) != 2 {
		t.Fatalf("len(rankFileSnapshots) = %d, want 2 (tests excluded)", len(got))
	}
	if got[0].path != "hotspot.go" {
		t.Fatalf("top ranked file = %q, want hotspot.go", got[0].path)
	}
	if got[0].regexCount < 2 {
		t.Errorf("regexCount = %d, want >= 2", got[0].regexCount)
	}
	if got[0].concurrencyADK <= 0 {
		t.Errorf("concurrencyADK = %d, want > 0", got[0].concurrencyADK)
	}

	withTests := rankFileSnapshots(dir, res, nil, true)
	if len(withTests) != 3 {
		t.Fatalf("len(rankFileSnapshots includeTests=true) = %d, want 3", len(withTests))
	}
}

func TestSelectHotspotFilesExcludesTestsAndUsesSignals(t *testing.T) {
	files := []FileVerdict{
		{Path: "big_test.go", Kind: constants.KindTest, LOC: 9999, Fate: "delete", ShouldDelete: 0.99},
		{Path: "internal/plain/plain.go", Kind: constants.KindProd, LOC: 300, Fate: "keep"},
		{Path: "internal/plss/parse.go", Kind: constants.KindProd, LOC: 200, Fate: "trim", ShouldDelete: 0.3, DuplicatesOther: 0.4},
		{Path: "internal/titleflow/run.go", Kind: constants.KindProd, LOC: 180, Fate: "split"},
	}
	signals := map[string]hotspotSignal{
		"internal/plss/parse.go":    {regexCount: 5, concurrencyADK: 0},
		"internal/titleflow/run.go": {regexCount: 1, concurrencyADK: 400},
	}

	got := selectHotspotFiles(files, signals, 18, false)
	if len(got) != 3 {
		t.Fatalf("len(selectHotspotFiles) = %d, want 3", len(got))
	}
	for _, fv := range got {
		if strings.HasSuffix(fv.Path, "_test.go") {
			t.Fatalf("unexpected test file in hotspots: %s", fv.Path)
		}
	}
	if got[0].Path != "internal/plss/parse.go" {
		t.Errorf("top hotspot = %q, want internal/plss/parse.go", got[0].Path)
	}
	if got[1].Path != "internal/titleflow/run.go" {
		t.Errorf("second hotspot = %q, want internal/titleflow/run.go", got[1].Path)
	}
}

func TestAuditRepoDeepEvaluatesAllFunctionsAndQuestions(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, repo, "go.mod", "module example.com/demo\n\ngo 1.24\n")

	var src strings.Builder
	src.WriteString("package demo\n\nimport \"regexp\"\n\nvar re = regexp.MustCompile(\"x+\")\n\ntype Service struct{}\n\n")
	// 8 functions/methods >= 8 LOC (more than old per-file cap of 6) + 1 tiny helper < 8 LOC.
	for i := 1; i <= 8; i++ {
		if i == 1 {
			src.WriteString("func (s *Service) Method1(x int) int {\n")
		} else {
			fmt.Fprintf(&src, "func Func%d(x int) int {\n", i)
		}
		for l := 1; l <= 7; l++ {
			fmt.Fprintf(&src, "\tx += %d\n", l)
		}
		src.WriteString("\treturn x\n}\n\n")
	}
	src.WriteString("func tiny() int { return 1 }\n")
	writeFile(t, repo, "service.go", src.String())
	writeFile(t, repo, "service_test.go", "package demo\n\nfunc TestService() {\n\ta := 1\n\tb := 2\n\tc := 3\n\td := 4\n\te := 5\n\t_ = a + b + c + d + e\n}\n")

	var mu sync.Mutex
	var reqs []Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()

		answers := make(map[string]any, len(req.Questions))
		for qid, q := range req.Questions {
			switch q.Type {
			case "choice":
				choice := "keep_clean"
				if strings.HasSuffix(qid, "_bloat_reason") {
					choice = "regex_or_manual_parse"
				} else if strings.HasSuffix(qid, "_action") {
					choice = "replace_regex_stdlib"
				}
				answers[qid] = map[string]any{"type": "choice", "choice": choice, "confidence": 0.88}
			case "noul":
				answers[qid] = map[string]any{"type": "noul", "noul": 0.2, "confidence": 0.8}
			case "score":
				answers[qid] = map[string]any{"type": "score", "score": 2.5, "confidence": 0.9}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": answers,
			"usage":   map[string]any{"total_input_tokens": 100, "total_output_tokens": 0},
		})
	}))
	defer srv.Close()

	client := NewClient(Options{
		APIKey:   "test-key",
		Endpoint: srv.URL,
		CacheDir: t.TempDir(),
	})
	rep, err := client.AuditRepo(context.Background(), repo, AuditOptions{Deep: true})
	if err != nil {
		t.Fatalf("AuditRepo: %v", err)
	}
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2 (batch1 + batch2)", len(reqs))
	}

	// Batch 1 excludes service_test.go
	for _, fv := range rep.Files {
		if strings.HasSuffix(fv.Path, "_test.go") {
			t.Errorf("Batch 1 included test file %s", fv.Path)
		}
	}

	// Batch 2 evaluates all 8 functions/methods >= 8 LOC, skipping tiny()
	if len(rep.Functions) != 8 {
		t.Fatalf("len(rep.Functions) = %d, want 8", len(rep.Functions))
	}
	if rep.Batch2Questions != 24 {
		t.Errorf("Batch2Questions = %d, want 24 (8*3)", rep.Batch2Questions)
	}
	if rep.Batch2Questions > constants.DecisionsDefaultMaxQuestions {
		t.Errorf("Batch2Questions = %d exceeds %d", rep.Batch2Questions, constants.DecisionsDefaultMaxQuestions)
	}

	// Verify batch 2 question contract
	b2 := reqs[1]
	for _, item := range b2.Input {
		if strings.Contains(item.Text, "service_test.go") {
			t.Errorf("Batch 2 input included service_test.go")
		}
	}
	actionQ, ok := b2.Questions["fn_1_action"]
	if !ok {
		t.Fatalf("missing fn_1_action question")
	}
	critMap, ok := actionQ.Criteria.(map[string]any)
	if !ok {
		t.Fatalf("fn_1_action criteria type = %T, want map[string]any", actionQ.Criteria)
	}
	wantActions := []string{
		"keep_clean",
		"delete_unneeded",
		"simplify_trim",
		"replace_regex_stdlib",
		"replace_with_adk",
		"replace_with_llm",
		"inline_or_merge",
	}
	for _, a := range wantActions {
		if _, exists := critMap[a]; !exists {
			t.Errorf("fn_1_action missing choice %q", a)
		}
	}
	if _, ok := b2.Questions["fn_1_bloat_reason"]; !ok {
		t.Errorf("missing fn_1_bloat_reason question")
	}
	scoreQ, ok := b2.Questions["fn_1_score"]
	if !ok {
		t.Fatalf("missing fn_1_score question")
	}
	scoreLevels, ok := scoreQ.Criteria.([]any)
	if !ok || len(scoreLevels) != 4 {
		t.Errorf("fn_1_score criteria = %#v, want 4 levels (0-3)", scoreQ.Criteria)
	}

	foundMethod := false
	for _, fn := range rep.Functions {
		if fn.Name == "(*Service).Method1" {
			foundMethod = true
		}
		if fn.Name == "tiny" {
			t.Errorf("unexpected tiny function (<8 LOC) in verdicts")
		}
		if fn.Action != "replace_regex_stdlib" {
			t.Errorf("fn %s action = %q, want replace_regex_stdlib", fn.Name, fn.Action)
		}
		if fn.Reason != "regex_or_manual_parse" {
			t.Errorf("fn %s reason = %q, want regex_or_manual_parse", fn.Name, fn.Reason)
		}
		if fn.Score != 2.5 {
			t.Errorf("fn %s score = %v, want 2.5", fn.Name, fn.Score)
		}
	}
	if !foundMethod {
		t.Errorf("expected receiver method (*Service).Method1 in verdicts")
	}
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
