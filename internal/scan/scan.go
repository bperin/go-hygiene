// Package scan walks Go repositories and runs AST-based hygiene rules.
package scan

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

// Options configures repository scanning paths and thresholds.
type Options struct {
	ConfigDir       string
	ConstantsDir    string
	SkipDirs        []string
	AllowRawSQL     []string
	AllowConstFiles []string
	MaxLOC          int
}

// Finding represents a single rule hit in a source file or directory.
type Finding struct {
	Rule    string `json:"rule"`
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// FileSummary aggregates metadata and findings for one scanned Go file.
type FileSummary struct {
	Path      string    `json:"path"`
	Kind      string    `json:"kind"`
	LOC       int       `json:"loc"`
	Oversized bool      `json:"oversized"`
	Findings  []Finding `json:"findings,omitempty"`
}

// Counts tracks finding counts broken down by prod, test, and mock files.
type Counts struct {
	Prod int `json:"prod"`
	Test int `json:"test"`
	Mock int `json:"mock"`
}

// Result holds the complete static scan report for a repository.
type Result struct {
	Repo         string            `json:"repo"`
	ScannedFiles int               `json:"scanned_files"`
	DDDLayerDirs []string          `json:"ddd_layer_dirs,omitempty"`
	Counts       map[string]Counts `json:"counts"`
	Files        []FileSummary     `json:"files,omitempty"`
	Findings     []Finding         `json:"findings,omitempty"`
}

// Scan traverses repo and evaluates all AST hygiene rules.
func Scan(repo string, opts Options) (Result, error) {
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return Result{}, err
	}
	opts = normalizeOptions(opts)
	res := Result{
		Repo:   absRepo,
		Counts: map[string]Counts{},
	}
	skipper := constants.NewDirSkipper(opts.SkipDirs)
	allowRawSQL := buildPathSet(opts.AllowRawSQL)
	allowConstFiles := buildPathSet(opts.AllowConstFiles)
	skipSuffixes := constants.SkipSuffixes()
	dddDirs := constants.DDDLayerDirs()
	modPath := readModulePath(absRepo)
	solidIdx := newSolidIndex()
	fset := token.NewFileSet()

	err = filepath.WalkDir(absRepo, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return visitDir(absRepo, path, d, skipper, dddDirs, &res)
		}
		if !shouldScanFile(d.Name(), skipSuffixes) {
			return nil
		}
		return scanGoFile(absRepo, path, modPath, fset, opts, allowRawSQL, allowConstFiles, solidIdx, &res)
	})
	if err != nil {
		return Result{}, err
	}
	for _, f := range solidIdx.producerFindings() {
		addFinding(&res, f)
	}
	sort.Strings(res.DDDLayerDirs)
	return res, nil
}

// BlockingFindings returns violations that fail `go-hygiene check`.
// When failSOLID is true, structural SOLID rules (excluding concrete_type_switch)
// are promoted to blocking for production files.
func (r Result) BlockingFindings(failTestSQL, failSOLID bool) []Finding {
	return r.BlockingFindingsWithFlags(failTestSQL, failSOLID, false)
}

// BlockingFindingsWithFlags returns violations that fail `go-hygiene check`,
// additionally promoting compiled_regex in production code when failRegex is true.
func (r Result) BlockingFindingsWithFlags(failTestSQL, failSOLID, failRegex bool) []Finding {
	blocking := constants.BlockingRules()
	solidBlocking := constants.SOLIDBlockingRules()
	var out []Finding
	for _, f := range r.Findings {
		if isBlockingFinding(f, blocking, solidBlocking, failTestSQL, failSOLID, failRegex) {
			out = append(out, f)
		}
	}
	return out
}

func isBlockingFinding(f Finding, blocking, solidBlocking map[string]bool, failTestSQL, failSOLID, failRegex bool) bool {
	if promotedByFlag(f.Rule, solidBlocking, failSOLID, failRegex) && f.Kind == constants.KindProd {
		return true
	}
	if !blocking[f.Rule] {
		return false
	}
	if f.Rule == constants.RuleMockgen || f.Rule == constants.RuleDDDLayerDir {
		return true
	}
	if f.Rule == constants.RuleRawSQL {
		return f.Kind == constants.KindProd || failTestSQL
	}
	return f.Kind == constants.KindProd
}

func promotedByFlag(rule string, solidBlocking map[string]bool, failSOLID, failRegex bool) bool {
	if failSOLID && solidBlocking[rule] {
		return true
	}
	return failRegex && rule == constants.RuleCompiledRegex
}

func normalizeOptions(opts Options) Options {
	if opts.ConfigDir == "" {
		opts.ConfigDir = constants.DefaultConfigDir
	}
	if opts.ConstantsDir == "" {
		opts.ConstantsDir = constants.DefaultConstantsDir
	}
	if opts.MaxLOC <= 0 {
		opts.MaxLOC = constants.DefaultMaxLOC
	}
	return opts
}

func buildPathSet(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		if clean := constants.NormalizeRelPath(p); clean != "" {
			set[clean] = true
		}
	}
	return set
}

func visitDir(repo, path string, d fs.DirEntry, skipper constants.DirSkipper, dddDirs map[string]bool, res *Result) error {
	name := d.Name()
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		return err
	}
	slashRel := filepath.ToSlash(rel)
	if path != repo && skipper.Skip(slashRel, name) {
		return filepath.SkipDir
	}
	if strings.HasPrefix(slashRel, "internal/") && dddDirs[strings.ToLower(name)] {
		res.DDDLayerDirs = append(res.DDDLayerDirs, slashRel)
		addFinding(res, Finding{
			Rule:    constants.RuleDDDLayerDir,
			Kind:    constants.KindProd,
			Path:    slashRel,
			Message: "generic DDD layer directory under internal/",
		})
	}
	return nil
}

func shouldScanFile(name string, skipSuffixes []string) bool {
	if !strings.HasSuffix(name, ".go") {
		return false
	}
	for _, sfx := range skipSuffixes {
		if strings.HasSuffix(name, sfx) {
			return false
		}
	}
	return true
}

func scanGoFile(repo, path, modPath string, fset *token.FileSet, opts Options, allowRawSQL, allowConstFiles map[string]bool, solidIdx *solidIndex, res *Result) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	relPath, err := filepath.Rel(repo, path)
	if err != nil {
		return err
	}
	rel := filepath.ToSlash(relPath)
	kind := classifyFile(rel, src)
	loc := countLines(src)
	oversized := kind != constants.KindMock && loc > opts.MaxLOC
	res.ScannedFiles++

	file, parseErr := parser.ParseFile(fset, path, src, parser.ParseComments)
	if parseErr != nil {
		return parseErr
	}

	ctx := fileContext{
		rel:         rel,
		kind:        kind,
		modPath:     modPath,
		inConfig:    isUnderDir(rel, opts.ConfigDir),
		inConsts:    isUnderDir(rel, opts.ConstantsDir),
		inCmd:       isCmdEntrypoint(rel),
		inSQLC:      strings.Contains(rel, "/sqlc/"),
		allowRawSQL: allowRawSQL[rel],
		allowConst:  allowConstFiles[rel],
		fset:        fset,
		file:        file,
	}
	solidIdx.recordFile(ctx)
	findings := evaluateFile(ctx)
	if kind == constants.KindMock {
		findings = append(findings, Finding{
			Rule:    constants.RuleMockgen,
			Kind:    kind,
			Path:    rel,
			Line:    1,
			Message: "generated mock file",
		})
	}
	if oversized {
		findings = append(findings, Finding{
			Rule:    constants.RuleOversizedFile,
			Kind:    kind,
			Path:    rel,
			Line:    loc,
			Message: "file exceeds max LOC limit",
		})
	}
	for _, f := range findings {
		addFinding(res, f)
	}
	if len(findings) > 0 || oversized {
		res.Files = append(res.Files, FileSummary{
			Path:      rel,
			Kind:      kind,
			LOC:       loc,
			Oversized: oversized,
			Findings:  findings,
		})
	}
	return nil
}

func classifyFile(rel string, src []byte) string {
	base := filepath.Base(rel)
	isTest := strings.HasSuffix(base, "_test.go")
	if isTest && (strings.HasPrefix(base, "mocks_") || bytes.Contains(src, []byte("Code generated by MockGen"))) {
		return constants.KindMock
	}
	if isTest || HasPathSegment(rel, "integrationtest") {
		return constants.KindTest
	}
	return constants.KindProd
}

// HasPathSegment reports whether rel contains target as a path segment.
func HasPathSegment(rel, target string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == target {
			return true
		}
	}
	return false
}

func isCmdEntrypoint(rel string) bool {
	return strings.HasPrefix(rel, "cmd/") || rel == "main.go"
}

func isUnderDir(rel, dir string) bool {
	clean := strings.TrimSuffix(filepath.ToSlash(dir), "/")
	return rel == clean || strings.HasPrefix(rel, clean+"/")
}

func countLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	n := bytes.Count(src, []byte{'\n'})
	if src[len(src)-1] != '\n' {
		n++
	}
	return n
}

func addFinding(res *Result, f Finding) {
	res.Findings = append(res.Findings, f)
	c := res.Counts[f.Rule]
	switch f.Kind {
	case constants.KindTest:
		c.Test++
	case constants.KindMock:
		c.Mock++
	default:
		c.Prod++
	}
	res.Counts[f.Rule] = c
}
