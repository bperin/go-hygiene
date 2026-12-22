package decisions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bperin/go-hygiene/internal/archmap"
	"github.com/bperin/go-hygiene/internal/constants"
	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/scan"
)

// AuditOptions configures a whole-repo Gemini Decisions cleanup audit.
type AuditOptions struct {
	SkipDirs     []string
	MaxQuestions int
	Deep         bool
	MinDupLines  int
	MinSim       float64
	IncludeTests bool
}

// PackageVerdict holds the model's fate decision for one Go package.
type PackageVerdict struct {
	Path       string  `json:"path"`
	Files      int     `json:"files"`
	ProdLOC    int     `json:"prod_loc"`
	Fate       string  `json:"fate"`
	Confidence float64 `json:"confidence"`
}

// FileVerdict holds the model's fate, bloat cause, and probabilities for one file.
type FileVerdict struct {
	Path            string   `json:"path"`
	Kind            string   `json:"kind"`
	LOC             int      `json:"loc"`
	Fate            string   `json:"fate"`
	BloatCause      string   `json:"bloat_cause"`
	ShouldDelete    float64  `json:"should_delete"`
	DuplicatesOther float64  `json:"duplicates_other"`
	Confidence      float64  `json:"confidence"`
	Rules           []string `json:"rules,omitempty"`
}

// DuplicateVerdict holds the model's verdict and survivor choice for one pair.
type DuplicateVerdict struct {
	Class      string             `json:"class"`
	Similarity float64            `json:"similarity"`
	Verdict    string             `json:"verdict"`
	Survivor   string             `json:"survivor"`
	Confidence float64            `json:"confidence"`
	A          duplicates.FuncRef `json:"a"`
	B          duplicates.FuncRef `json:"b"`
}

// FunctionVerdict holds the --deep verbatim source verdict for one hotspot function.
type FunctionVerdict struct {
	Path       string  `json:"path"`
	Name       string  `json:"name"`
	StartLine  int     `json:"start_line"`
	EndLine    int     `json:"end_line"`
	Lines      int     `json:"lines"`
	Action     string  `json:"action"`
	Score      float64 `json:"score"`
	Confidence float64 `json:"confidence"`
}

// RepoReport aggregates all Gemini Decisions verdicts and token accounting.
type RepoReport struct {
	Repo             string             `json:"repo"`
	Model            string             `json:"model"`
	Backend          string             `json:"backend"`
	Deep             bool               `json:"deep"`
	Batch1Questions  int                `json:"batch1_questions"`
	Batch2Questions  int                `json:"batch2_questions"`
	CacheHits        int                `json:"cache_hits"`
	TotalInputTokens int                `json:"total_input_tokens"`
	TotalOutputToks  int                `json:"total_output_tokens"`
	Packages         []PackageVerdict   `json:"packages,omitempty"`
	Files            []FileVerdict      `json:"files,omitempty"`
	Pairs            []DuplicateVerdict `json:"pairs,omitempty"`
	Functions        []FunctionVerdict  `json:"functions,omitempty"`
}

type fileSnapshot struct {
	path      string
	kind      string
	loc       int
	rules     []string
	ruleCount int
	dupHits   int
}

type hotspotFunc struct {
	path      string
	name      string
	startLine int
	endLine   int
	lines     int
}

// AuditRepo builds a compact AST snapshot of repo, runs Batch 1 (packages, files,
// overlapping pairs), and optionally runs Batch 2 (--deep verbatim hotspot functions).
func (c *Client) AuditRepo(ctx context.Context, repo string, opts AuditOptions) (RepoReport, error) {
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return RepoReport{}, err
	}
	maxQ := opts.MaxQuestions
	if maxQ <= 0 {
		maxQ = constants.DecisionsDefaultMaxQuestions
	}
	scanRes, err := scan.Scan(absRepo, scan.Options{SkipDirs: opts.SkipDirs})
	if err != nil {
		return RepoReport{}, err
	}
	archRep, err := archmap.Analyze(absRepo, archmap.Options{SkipDirs: opts.SkipDirs})
	if err != nil {
		return RepoReport{}, err
	}
	pairs, err := duplicates.Find(absRepo, duplicates.Options{
		MinLines:      opts.MinDupLines,
		MinSimilarity: opts.MinSim,
		IncludeTests:  opts.IncludeTests,
		SkipDirs:      opts.SkipDirs,
	})
	if err != nil {
		return RepoReport{}, err
	}
	if len(pairs) > constants.DecisionsMaxPairs {
		pairs = pairs[:constants.DecisionsMaxPairs]
	}

	files := rankFileSnapshots(scanRes, pairs)
	pkgs := archRep.Packages
	req, pkgSlice, fileSlice, pairSlice := buildBatch1Request(pkgs, files, pairs, maxQ)

	rep := RepoReport{
		Repo:            absRepo,
		Model:           c.model,
		Backend:         c.backend,
		Deep:            opts.Deep,
		Batch1Questions: len(req.Questions),
	}
	if len(req.Questions) == 0 {
		return rep, nil
	}
	resp, hit, err := c.Ask(ctx, req)
	if err != nil {
		return rep, err
	}
	recordUsage(&rep, resp.Usage, hit)
	rep.Packages = decodePackageVerdicts(pkgSlice, resp.Answers)
	rep.Files = decodeFileVerdicts(fileSlice, resp.Answers)
	rep.Pairs = decodePairVerdicts(pairSlice, resp.Answers)

	if opts.Deep {
		if err := c.runDeepPass(ctx, absRepo, &rep); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// TriageDuplicates classifies candidate duplicate function pairs using Gemini Decisions.
func (c *Client) TriageDuplicates(ctx context.Context, repo string, pairs []duplicates.Pair) ([]DuplicateVerdict, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	if len(pairs) > constants.DecisionsMaxPairs {
		pairs = pairs[:constants.DecisionsMaxPairs]
	}
	items := make([]map[string]any, 0, len(pairs))
	questions := make(map[string]Question, len(pairs)*2)
	for i, p := range pairs {
		pid := fmt.Sprintf("pair_%d", i+1)
		items = append(items, map[string]any{
			"id":         pid,
			"class":      p.Class,
			"similarity": p.Similarity,
			"a": map[string]any{
				"path": p.A.Path, "name": p.A.Name, "lines": p.A.Lines,
				"source": readLines(repo, p.A.Path, p.A.StartLine, p.A.EndLine, 800),
			},
			"b": map[string]any{
				"path": p.B.Path, "name": p.B.Name, "lines": p.B.Lines,
				"source": readLines(repo, p.B.Path, p.B.StartLine, p.B.EndLine, 800),
			},
		})
		addPairQuestions(questions, pid)
	}
	raw, err := json.Marshal(map[string]any{"pairs": items})
	if err != nil {
		return nil, fmt.Errorf("decisions: marshal duplicate triage: %w", err)
	}
	req := Request{
		Input:     []InputItem{{Type: "text", Text: string(raw)}},
		Questions: questions,
	}
	resp, _, err := c.Ask(ctx, req)
	if err != nil {
		return nil, err
	}
	return decodePairVerdicts(pairs, resp.Answers), nil
}

func rankFileSnapshots(res scan.Result, pairs []duplicates.Pair) []fileSnapshot {
	dupCounts := map[string]int{}
	for _, p := range pairs {
		dupCounts[p.A.Path]++
		dupCounts[p.B.Path]++
	}
	out := make([]fileSnapshot, 0, len(res.Files))
	for _, f := range res.Files {
		ruleSet := map[string]bool{}
		for _, h := range f.Findings {
			ruleSet[h.Rule] = true
		}
		rules := make([]string, 0, len(ruleSet))
		for r := range ruleSet {
			rules = append(rules, r)
		}
		sort.Strings(rules)
		out = append(out, fileSnapshot{
			path:      f.Path,
			kind:      f.Kind,
			loc:       f.LOC,
			rules:     rules,
			ruleCount: len(f.Findings),
			dupHits:   dupCounts[f.Path],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		si := out[i].loc + out[i].ruleCount*40 + out[i].dupHits*60
		sj := out[j].loc + out[j].ruleCount*40 + out[j].dupHits*60
		if si != sj {
			return si > sj
		}
		return out[i].path < out[j].path
	})
	return out
}

func buildBatch1Request(
	pkgs []archmap.Package,
	files []fileSnapshot,
	pairs []duplicates.Pair,
	maxQ int,
) (Request, []archmap.Package, []fileSnapshot, []duplicates.Pair) {
	questions := make(map[string]Question)
	var pkgSlice []archmap.Package
	for _, pkg := range pkgs {
		if len(questions)+1 > maxQ {
			break
		}
		pkgSlice = append(pkgSlice, pkg)
		qid := fmt.Sprintf("pkg_%d_fate", len(pkgSlice))
		questions[qid] = Question{
			Type:         "choice",
			Instructions: fmt.Sprintf("Classify the architectural fate of package %s.", pkg.Path),
			Criteria: map[string]string{
				"keep":               "Cohesive owner with clear responsibility.",
				"fold_into_neighbor": "Tiny or overlapping package that belongs in a neighbor.",
				"split":              "Overloaded package mixing unrelated responsibilities.",
				"eliminate":          "Dead, redundant, or unnecessary layer package.",
			},
		}
	}

	var pairSlice []duplicates.Pair
	for _, p := range pairs {
		if len(questions)+2 > maxQ {
			break
		}
		pairSlice = append(pairSlice, p)
		addPairQuestions(questions, fmt.Sprintf("pair_%d", len(pairSlice)))
	}

	var fileSlice []fileSnapshot
	for _, f := range files {
		if len(questions)+4 > maxQ {
			break
		}
		fileSlice = append(fileSlice, f)
		addFileQuestions(questions, fmt.Sprintf("file_%d", len(fileSlice)), f.path)
	}

	snapshot := buildSnapshotJSON(pkgSlice, fileSlice, pairSlice)
	return Request{
		Input:     []InputItem{{Type: "text", Text: snapshot}},
		Questions: questions,
	}, pkgSlice, fileSlice, pairSlice
}

func addPairQuestions(questions map[string]Question, pid string) {
	questions[pid+"_verdict"] = Question{
		Type:         "choice",
		Instructions: fmt.Sprintf("Classify overlap for duplicate pair %s.", pid),
		Criteria: map[string]string{
			"exact_dup":             "Substantially identical behavior; consolidate into one helper.",
			"partial_overlap":       "Shared core logic with distinct edges; extract common part.",
			"distinct_boundary":     "Similar shape serving distinct required boundaries.",
			"insufficient_evidence": "Not enough evidence to determine overlap.",
		},
	}
	questions[pid+"_survivor"] = Question{
		Type:         "choice",
		Instructions: fmt.Sprintf("Which side should survive if %s is consolidated?", pid),
		Criteria: map[string]string{
			"keep_a":       "Keep side A as canonical and update B to call it.",
			"keep_b":       "Keep side B as canonical and update A to call it.",
			"merge_shared": "Extract shared logic into a deeper cohesive helper.",
			"keep_both":    "Keep both; do not merge across this boundary.",
		},
	}
}

func addFileQuestions(questions map[string]Question, fid, path string) {
	questions[fid+"_fate"] = Question{
		Type:         "choice",
		Instructions: fmt.Sprintf("Choose the cleanup fate for file %s.", path),
		Criteria: map[string]string{
			"keep":   "Clean and appropriately scoped.",
			"trim":   "Keep file, remove dead or bloated helpers.",
			"split":  "Oversized or mixed concerns; split coherently.",
			"fold":   "Small or redundant; fold into an existing owner.",
			"delete": "Likely dead, redundant, or replaceable.",
		},
	}
	questions[fid+"_bloat"] = Question{
		Type:         "choice",
		Instructions: fmt.Sprintf("Identify the primary bloat cause in file %s.", path),
		Criteria: map[string]string{
			"clean":            "No significant bloat.",
			"duplication":      "Duplicated logic shared with other files.",
			"dead_code":        "Unused or obsolete code.",
			"inline_fixtures":  "Large inline binary/SQL/fixture payloads.",
			"over_abstraction": "Unnecessary wrappers or forwarding layers.",
			"mixed_concerns":   "Unrelated responsibilities in one file.",
		},
	}
	questions[fid+"_should_delete"] = Question{
		Type:         "noul",
		Instructions: fmt.Sprintf("Should file %s be deleted or eliminated outright?", path),
		Criteria: NoulCriteria{
			TrueDescription:  "File is redundant, obsolete, or fully replaceable by an existing owner.",
			FalseDescription: "File owns active required behavior.",
		},
	}
	questions[fid+"_duplicates_other"] = Question{
		Type:         "noul",
		Instructions: fmt.Sprintf("Does file %s duplicate logic present in another file?", path),
		Criteria: NoulCriteria{
			TrueDescription:  "Appears in overlapping pairs or duplicates existing logic.",
			FalseDescription: "Distinct behavior.",
		},
	}
}

func buildSnapshotJSON(pkgs []archmap.Package, files []fileSnapshot, pairs []duplicates.Pair) string {
	pkgData := make([]map[string]any, 0, len(pkgs))
	for i, p := range pkgs {
		pkgData = append(pkgData, map[string]any{
			"id":       fmt.Sprintf("pkg_%d", i+1),
			"path":     p.Path,
			"files":    p.Files,
			"prod_loc": p.LOC,
			"fan_in":   p.FanIn,
			"fan_out":  p.FanOut,
			"imports":  p.InternalImports,
			"terms":    p.TopTerms,
		})
	}
	fileData := make([]map[string]any, 0, len(files))
	for i, f := range files {
		fileData = append(fileData, map[string]any{
			"id":       fmt.Sprintf("file_%d", i+1),
			"path":     f.path,
			"kind":     f.kind,
			"loc":      f.loc,
			"rules":    f.rules,
			"dup_hits": f.dupHits,
		})
	}
	pairData := make([]map[string]any, 0, len(pairs))
	for i, p := range pairs {
		pairData = append(pairData, map[string]any{
			"id":         fmt.Sprintf("pair_%d", i+1),
			"class":      p.Class,
			"similarity": p.Similarity,
			"a":          fmt.Sprintf("%s:%d %s (%dL)", p.A.Path, p.A.StartLine, p.A.Name, p.A.Lines),
			"b":          fmt.Sprintf("%s:%d %s (%dL)", p.B.Path, p.B.StartLine, p.B.Name, p.B.Lines),
		})
	}
	raw, err := json.MarshalIndent(map[string]any{
		"packages": pkgData,
		"files":    fileData,
		"pairs":    pairData,
	}, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func decodePackageVerdicts(pkgs []archmap.Package, answers map[string]Answer) []PackageVerdict {
	out := make([]PackageVerdict, 0, len(pkgs))
	for i, p := range pkgs {
		ans := answers[fmt.Sprintf("pkg_%d_fate", i+1)]
		fate := ans.Choice
		if fate == "" {
			fate = "keep"
		}
		out = append(out, PackageVerdict{
			Path:       p.Path,
			Files:      p.Files,
			ProdLOC:    p.LOC,
			Fate:       fate,
			Confidence: ans.Confidence,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Fate != out[j].Fate {
			return fateRank(out[i].Fate) < fateRank(out[j].Fate)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func decodeFileVerdicts(files []fileSnapshot, answers map[string]Answer) []FileVerdict {
	out := make([]FileVerdict, 0, len(files))
	for i, f := range files {
		fid := fmt.Sprintf("file_%d", i+1)
		fateAns := answers[fid+"_fate"]
		fate := fateAns.Choice
		if fate == "" {
			fate = "keep"
		}
		bloat := answers[fid+"_bloat"].Choice
		if bloat == "" {
			bloat = "clean"
		}
		out = append(out, FileVerdict{
			Path:            f.path,
			Kind:            f.kind,
			LOC:             f.loc,
			Fate:            fate,
			BloatCause:      bloat,
			ShouldDelete:    answers[fid+"_should_delete"].NoulValue(),
			DuplicatesOther: answers[fid+"_duplicates_other"].NoulValue(),
			Confidence:      fateAns.Confidence,
			Rules:           f.rules,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		si := out[i].ShouldDelete + out[i].DuplicatesOther
		sj := out[j].ShouldDelete + out[j].DuplicatesOther
		if si != sj {
			return si > sj
		}
		return out[i].LOC > out[j].LOC
	})
	return out
}

func decodePairVerdicts(pairs []duplicates.Pair, answers map[string]Answer) []DuplicateVerdict {
	out := make([]DuplicateVerdict, 0, len(pairs))
	for i, p := range pairs {
		pid := fmt.Sprintf("pair_%d", i+1)
		vAns := answers[pid+"_verdict"]
		verdict := vAns.Choice
		if verdict == "" {
			verdict = "insufficient_evidence"
		}
		survivor := answers[pid+"_survivor"].Choice
		if survivor == "" {
			survivor = "keep_both"
		}
		out = append(out, DuplicateVerdict{
			Class:      p.Class,
			Similarity: p.Similarity,
			Verdict:    verdict,
			Survivor:   survivor,
			Confidence: vAns.Confidence,
			A:          p.A,
			B:          p.B,
		})
	}
	return out
}

func (c *Client) runDeepPass(ctx context.Context, repo string, rep *RepoReport) error {
	hotspots := selectHotspotFiles(rep.Files, constants.DecisionsMaxHotspotFiles)
	if len(hotspots) == 0 {
		return nil
	}
	var inputs []InputItem
	var funcs []hotspotFunc
	questions := make(map[string]Question)
	for _, fv := range hotspots {
		src := readFileCapped(repo, fv.Path, constants.DecisionsMaxSourceBytes)
		if src == "" {
			continue
		}
		inputs = append(inputs, InputItem{
			Type: "text",
			Text: fmt.Sprintf("=== FILE: %s ===\n%s", fv.Path, src),
		})
		extracted := extractTopFunctions(repo, fv.Path, constants.DecisionsMinFnLines, constants.DecisionsMaxFnPerFile)
		for _, fn := range extracted {
			funcs = append(funcs, fn)
			idx := len(funcs)
			questions[fmt.Sprintf("fn_%d_action", idx)] = Question{
				Type:         "choice",
				Instructions: fmt.Sprintf("Choose the refactoring action for function %s in %s (lines %d-%d).", fn.name, fn.path, fn.startLine, fn.endLine),
				Criteria: map[string]string{
					"keep":           "Clean and necessary as written.",
					"simplify":       "Overly complex; tighten or flatten control flow.",
					"extract_shared": "Duplicates logic; extract shared helper.",
					"inline":         "Thin forwarding wrapper; inline into callers.",
					"delete":         "Unused, redundant, or replaceable.",
				},
			}
			questions[fmt.Sprintf("fn_%d_score", idx)] = Question{
				Type:         "score",
				Instructions: fmt.Sprintf("Rate cleanup urgency for function %s in %s.", fn.name, fn.path),
				Criteria: ScoreCriteria{
					"Clean, leave untouched",
					"Minor cleanup opportunity",
					"Clear simplification or dedup target",
					"Urgent delete/rewrite candidate",
				},
			}
		}
	}
	if len(funcs) == 0 {
		return nil
	}
	rep.Batch2Questions = len(questions)
	resp, hit, err := c.Ask(ctx, Request{Input: inputs, Questions: questions})
	if err != nil {
		return err
	}
	recordUsage(rep, resp.Usage, hit)
	rep.Functions = decodeFunctionVerdicts(funcs, resp.Answers)
	return nil
}

func selectHotspotFiles(files []FileVerdict, limit int) []FileVerdict {
	if len(files) <= limit {
		return files
	}
	return files[:limit]
}

func extractTopFunctions(repo, rel string, minLines, maxFuncs int) []hotspotFunc {
	full := filepath.Join(repo, filepath.FromSlash(rel))
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, full, nil, 0)
	if err != nil {
		return nil
	}
	var out []hotspotFunc
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		start := fset.Position(fn.Pos()).Line
		end := fset.Position(fn.End()).Line
		lines := end - start + 1
		if lines < minLines {
			continue
		}
		out = append(out, hotspotFunc{
			path:      rel,
			name:      fn.Name.Name,
			startLine: start,
			endLine:   end,
			lines:     lines,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].lines > out[j].lines
	})
	if len(out) > maxFuncs {
		return out[:maxFuncs]
	}
	return out
}

func decodeFunctionVerdicts(funcs []hotspotFunc, answers map[string]Answer) []FunctionVerdict {
	out := make([]FunctionVerdict, 0, len(funcs))
	for i, fn := range funcs {
		aAns := answers[fmt.Sprintf("fn_%d_action", i+1)]
		sAns := answers[fmt.Sprintf("fn_%d_score", i+1)]
		action := aAns.Choice
		if action == "" {
			action = "keep"
		}
		out = append(out, FunctionVerdict{
			Path:       fn.path,
			Name:       fn.name,
			StartLine:  fn.startLine,
			EndLine:    fn.endLine,
			Lines:      fn.lines,
			Action:     action,
			Score:      sAns.ScoreValue(),
			Confidence: aAns.Confidence,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Lines > out[j].Lines
	})
	return out
}

func fateRank(fate string) int {
	switch fate {
	case "eliminate":
		return 0
	case "fold_into_neighbor":
		return 1
	case "split":
		return 2
	default:
		return 3
	}
}

func recordUsage(rep *RepoReport, u Usage, hit bool) {
	if hit {
		rep.CacheHits++
		return
	}
	inTok := u.TotalInputTokens
	if inTok == 0 {
		inTok = u.TextInputTokens
	}
	rep.TotalInputTokens += inTok
	rep.TotalOutputToks += u.TotalOutputToks
}

func readFileCapped(repo, rel string, limit int) string {
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	if len(data) > limit {
		return string(data[:limit])
	}
	return string(data)
}

func readLines(repo, rel string, start, end, limit int) string {
	f, err := os.Open(filepath.Join(repo, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if start < 1 {
		start = 1
	}
	var b strings.Builder
	sc := bufio.NewScanner(f)
	for lineNo := 1; sc.Scan() && (end <= 0 || lineNo <= end); lineNo++ {
		if lineNo < start {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(sc.Text())
		if limit > 0 && b.Len() >= limit {
			return b.String()[:limit]
		}
	}
	return b.String()
}
