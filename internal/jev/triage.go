package jev

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/scan"
)

// HygieneVerdict holds Jev's classification for one flagged file.
type HygieneVerdict struct {
	Path        string  `json:"path"`
	Kind        string  `json:"kind"`
	SQLClass    string  `json:"sql_class"`
	CleanupProb float64 `json:"cleanup_prob"`
	Action      string  `json:"action"`
}

// DuplicateVerdict holds Jev's semantic verdict for one candidate function pair.
type DuplicateVerdict struct {
	Class      string             `json:"class"`
	Similarity float64            `json:"similarity"`
	Choice     string             `json:"choice"`
	Confidence float64            `json:"confidence"`
	A          duplicates.FuncRef `json:"a"`
	B          duplicates.FuncRef `json:"b"`
}

// TriageHygiene asks Jev to classify flagged raw_sql/wiring_setter/hidden_const files.
func (c *Client) TriageHygiene(ctx context.Context, res scan.Result) ([]HygieneVerdict, error) {
	eligible := eligibleHygieneFiles(res)
	if len(eligible) == 0 {
		return nil, nil
	}
	var verdicts []HygieneVerdict
	for i := 0; i < len(eligible); i += constants.JevBatchSize {
		end := min(i+constants.JevBatchSize, len(eligible))
		batch := eligible[i:end]
		req := buildHygieneBatch(res.Repo, batch)
		resp, _, err := c.Ask(ctx, req)
		if err != nil {
			return verdicts, err
		}
		verdicts = append(verdicts, decodeHygieneBatch(batch, resp.Answers)...)
	}
	sort.Slice(verdicts, func(i, j int) bool {
		return verdicts[i].CleanupProb > verdicts[j].CleanupProb
	})
	return verdicts, nil
}

// TriageDuplicates asks Jev to classify candidate duplicate function pairs.
func (c *Client) TriageDuplicates(ctx context.Context, repo string, pairs []duplicates.Pair) ([]DuplicateVerdict, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	var verdicts []DuplicateVerdict
	for i := 0; i < len(pairs); i += constants.JevMaxDupBatchSize {
		end := min(i+constants.JevMaxDupBatchSize, len(pairs))
		batch := pairs[i:end]
		req := buildDuplicateBatch(repo, batch)
		resp, _, err := c.Ask(ctx, req)
		if err != nil {
			return verdicts, err
		}
		verdicts = append(verdicts, decodeDuplicateBatch(batch, resp.Answers)...)
	}
	return verdicts, nil
}

func eligibleHygieneFiles(res scan.Result) []scan.FileSummary {
	var out []scan.FileSummary
	for _, f := range res.Files {
		if hasTriagableRule(f.Findings) {
			out = append(out, f)
		}
	}
	return out
}

func hasTriagableRule(findings []scan.Finding) bool {
	for _, f := range findings {
		if f.Rule == constants.RuleRawSQL || f.Rule == constants.RuleHiddenConst || f.Rule == constants.RuleWiringSetter {
			return true
		}
	}
	return false
}

func buildHygieneBatch(repo string, batch []scan.FileSummary) Request {
	candidates := make(map[string]any, len(batch))
	questions := make(map[string]Question, len(batch)*2)
	for i, f := range batch {
		cid := fmt.Sprintf("c%d", i+1)
		candidates[cid] = map[string]string{
			"path":    f.Path,
			"kind":    f.Kind,
			"excerpt": readFindingExcerpt(repo, f),
		}
		questions[cid+"_sql_class"] = Question{
			Type:         "choice",
			Instructions: fmt.Sprintf("Classify any SQL or database call in `candidates.%s.excerpt`.", cid),
			Criteria: map[string]string{
				"prod_inline_sql":        "Production code builds or executes raw SQL directly instead of using SQLC.",
				"test_fixture_sql":       "Test code inserts or updates valid fixture rows via raw SQL instead of calling services or SQLC.",
				"schema_constraint_test": "Test code deliberately runs invalid SQL to verify database CHECK/UNIQUE/FK constraints.",
				"not_sql":                "No raw SQL query is present.",
			},
		}
		questions[cid+"_needs_cleanup"] = Question{
			Type:         "noul",
			Instructions: fmt.Sprintf("Should `candidates.%s.excerpt` be refactored to remove raw SQL, hidden constants, or wiring setters?", cid),
			Criteria: map[string]string{
				"true":  "Contains avoidable inline SQL, raw test fixture SQL, magic tuning constants, or setter-based dependency wiring.",
				"false": "Contains only typed domain enums, intentional negative DB constraint tests, or clean Go code.",
			},
		}
	}
	return Request{State: map[string]any{"candidates": candidates}, Questions: questions}
}

func buildDuplicateBatch(repo string, batch []duplicates.Pair) Request {
	pairsMap := make(map[string]any, len(batch))
	questions := make(map[string]Question, len(batch))
	for i, p := range batch {
		pid := fmt.Sprintf("p%d", i+1)
		pairsMap[pid] = map[string]any{
			"a": map[string]string{
				"path":   p.A.Path,
				"symbol": p.A.Name,
				"source": readLineRange(repo, p.A.Path, p.A.StartLine, p.A.EndLine, 600),
			},
			"b": map[string]string{
				"path":   p.B.Path,
				"symbol": p.B.Name,
				"source": readLineRange(repo, p.B.Path, p.B.StartLine, p.B.EndLine, 600),
			},
		}
		questions[pid] = Question{
			Type:         "choice",
			Instructions: fmt.Sprintf("Compare `pairs.%s.a.source` and `pairs.%s.b.source`.", pid, pid),
			Criteria: map[string]string{
				"same_behavior":         "Both candidates implement substantially the same behavior.",
				"partial_overlap":       "They overlap in part, but each also has distinct behavior.",
				"distinct_boundary":     "They have similar names or structure but serve distinct required responsibilities.",
				"insufficient_evidence": "The supplied excerpt is insufficient to judge overlap.",
			},
		}
	}
	return Request{State: map[string]any{"pairs": pairsMap}, Questions: questions}
}

func decodeHygieneBatch(batch []scan.FileSummary, answers map[string]Answer) []HygieneVerdict {
	out := make([]HygieneVerdict, 0, len(batch))
	for i, f := range batch {
		cid := fmt.Sprintf("c%d", i+1)
		prob := answers[cid+"_needs_cleanup"].NoulValue()
		action := "review"
		if prob >= constants.JevRefactorMin {
			action = "refactor"
		} else if prob <= constants.JevKeepMax {
			action = "keep"
		}
		sqlClass := answers[cid+"_sql_class"].Choice
		if sqlClass == "" {
			sqlClass = "unknown"
		}
		out = append(out, HygieneVerdict{
			Path:        f.Path,
			Kind:        f.Kind,
			SQLClass:    sqlClass,
			CleanupProb: prob,
			Action:      action,
		})
	}
	return out
}

func decodeDuplicateBatch(batch []duplicates.Pair, answers map[string]Answer) []DuplicateVerdict {
	out := make([]DuplicateVerdict, 0, len(batch))
	for i, p := range batch {
		ans := answers[fmt.Sprintf("p%d", i+1)]
		choice := ans.Choice
		if choice == "" {
			choice = "insufficient_evidence"
		}
		out = append(out, DuplicateVerdict{
			Class:      p.Class,
			Similarity: p.Similarity,
			Choice:     choice,
			Confidence: ans.Confidence,
			A:          p.A,
			B:          p.B,
		})
	}
	return out
}

func readFindingExcerpt(repo string, f scan.FileSummary) string {
	var chunks []string
	seen := map[int]bool{}
	for _, finding := range f.Findings {
		if finding.Line <= 0 || seen[finding.Line] {
			continue
		}
		seen[finding.Line] = true
		chunks = append(chunks, readLineRange(repo, f.Path, max(1, finding.Line-2), finding.Line+3, 300))
		if len(chunks) >= 3 {
			break
		}
	}
	joined := strings.Join(chunks, "\n---\n")
	if len(joined) > constants.JevExcerptLimit {
		return joined[:constants.JevExcerptLimit]
	}
	return joined
}

func readLineRange(repo, rel string, start, end, limit int) string {
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if start < 1 {
		start = 1
	}
	if end > len(lines) {
		end = len(lines)
	}
	if start > end {
		return ""
	}
	text := strings.Join(lines[start-1:end], "\n")
	if len(text) > limit {
		return text[:limit]
	}
	return text
}
