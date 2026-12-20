// Package duplicates detects cross-file Go AST clones and structural overlaps
// using normalized token shingles and Jaccard similarity.
package duplicates

import (
	"go/ast"
	"go/parser"
	"go/token"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

// Options configures duplicate detection thresholds and scope.
type Options struct {
	MinLines      int
	MinSimilarity float64
	IncludeTests  bool
	SkipDirs      []string
}

// FuncRef identifies a single Go function declaration.
type FuncRef struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Lines     int    `json:"lines"`
}

// Pair represents two functions with overlapping normalized AST structure.
type Pair struct {
	Class      string  `json:"class"`
	Similarity float64 `json:"similarity"`
	A          FuncRef `json:"a"`
	B          FuncRef `json:"b"`
}

type funcProfile struct {
	ref      FuncRef
	shingles map[uint64]struct{}
}

// Find scans repo and returns cross-file duplicate and overlapping function pairs.
func Find(repo string, opts Options) ([]Pair, error) {
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	opts = normalizeOpts(opts)
	profiles, err := collectProfiles(absRepo, opts)
	if err != nil {
		return nil, err
	}
	return compareProfiles(profiles, opts.MinSimilarity), nil
}

// ExactClones returns only pairs classified as exact_clone.
func ExactClones(pairs []Pair) []Pair {
	var out []Pair
	for _, p := range pairs {
		if p.Class == constants.DupExactClone {
			out = append(out, p)
		}
	}
	return out
}

func normalizeOpts(opts Options) Options {
	if opts.MinLines <= 0 {
		opts.MinLines = constants.DefaultMinDupLines
	}
	if opts.MinSimilarity <= 0 {
		opts.MinSimilarity = constants.DefaultMinSimilarity
	}
	return opts
}

func collectProfiles(repo string, opts Options) ([]funcProfile, error) {
	skipper := constants.NewDirSkipper(opts.SkipDirs)
	skipSuffixes := constants.SkipSuffixes()
	fset := token.NewFileSet()
	var profiles []funcProfile

	err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			skip, skipErr := shouldSkipDir(repo, path, d.Name(), skipper)
			if skipErr != nil {
				return skipErr
			}
			if skip {
				return filepath.SkipDir
			}
			return nil
		}
		if !eligibleFile(d.Name(), skipSuffixes, opts.IncludeTests) {
			return nil
		}
		fileProfiles, parseErr := extractFileProfiles(repo, path, fset, opts.MinLines)
		if parseErr != nil {
			return parseErr
		}
		profiles = append(profiles, fileProfiles...)
		return nil
	})
	return profiles, err
}

func shouldSkipDir(repo, path, name string, skipper constants.DirSkipper) (bool, error) {
	if path == repo {
		return false, nil
	}
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		return false, err
	}
	return skipper.Skip(filepath.ToSlash(rel), name), nil
}

func eligibleFile(name string, skipSuffixes []string, includeTests bool) bool {
	if !strings.HasSuffix(name, ".go") {
		return false
	}
	if !includeTests && strings.HasSuffix(name, "_test.go") {
		return false
	}
	for _, sfx := range skipSuffixes {
		if strings.HasSuffix(name, sfx) {
			return false
		}
	}
	return true
}

func extractFileProfiles(repo, path string, fset *token.FileSet, minLines int) ([]funcProfile, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(filepath.Base(path), "mocks_") {
		return nil, nil
	}
	relPath, err := filepath.Rel(repo, path)
	if err != nil {
		return nil, err
	}
	rel := filepath.ToSlash(relPath)
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return nil, err
	}

	var out []funcProfile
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
		shingles := buildShingles(normalizeBody(fn.Body))
		if len(shingles) < constants.MinShingles {
			continue
		}
		out = append(out, funcProfile{
			ref: FuncRef{
				Path:      rel,
				Name:      funcDisplayName(fn),
				StartLine: start,
				EndLine:   end,
				Lines:     lines,
			},
			shingles: shingles,
		})
	}
	return out, nil
}

func funcDisplayName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	switch t := fn.Recv.List[0].Type.(type) {
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return "(*" + id.Name + ")." + fn.Name.Name
		}
	case *ast.Ident:
		return t.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

func normalizeBody(body *ast.BlockStmt) []string {
	var tokens []string
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		tokens = appendNodeToken(tokens, n)
		return true
	})
	return tokens
}

func appendNodeToken(tokens []string, n ast.Node) []string {
	if tok, ok := controlToken(n); ok {
		return append(tokens, tok)
	}
	if tok, ok := exprToken(n); ok {
		return append(tokens, tok)
	}
	return tokens
}

func controlToken(n ast.Node) (string, bool) {
	switch n.(type) {
	case *ast.IfStmt:
		return "IF", true
	case *ast.ForStmt:
		return "FOR", true
	case *ast.RangeStmt:
		return "RANGE", true
	case *ast.SwitchStmt:
		return "SWITCH", true
	case *ast.CaseClause:
		return "CASE", true
	case *ast.ReturnStmt:
		return "RET", true
	}
	return "", false
}

func exprToken(n ast.Node) (string, bool) {
	switch x := n.(type) {
	case *ast.AssignStmt:
		return "ASSIGN:" + x.Tok.String(), true
	case *ast.BinaryExpr:
		return "BIN:" + x.Op.String(), true
	case *ast.UnaryExpr:
		return "UN:" + x.Op.String(), true
	case *ast.CallExpr:
		return "CALL", true
	case *ast.SelectorExpr:
		return "SEL:" + x.Sel.Name, true
	case *ast.Ident:
		return "ID", true
	case *ast.BasicLit:
		return "LIT:" + x.Kind.String(), true
	}
	return "", false
}

func buildShingles(tokens []string) map[uint64]struct{} {
	set := make(map[uint64]struct{})
	if len(tokens) < constants.ShingleSize {
		return set
	}
	h := fnv.New64a()
	for i := 0; i <= len(tokens)-constants.ShingleSize; i++ {
		h.Reset()
		for j := 0; j < constants.ShingleSize; j++ {
			_, _ = h.Write([]byte(tokens[i+j]))
			_, _ = h.Write([]byte{0})
		}
		set[h.Sum64()] = struct{}{}
	}
	return set
}

func compareProfiles(profiles []funcProfile, minSim float64) []Pair {
	var pairs []Pair
	for i := 0; i < len(profiles); i++ {
		for j := i + 1; j < len(profiles); j++ {
			a, b := profiles[i], profiles[j]
			if a.ref.Path == b.ref.Path {
				continue
			}
			sim := jaccard(a.shingles, b.shingles)
			if sim < minSim {
				continue
			}
			class := constants.DupStructuralOverlap
			if sim >= constants.ExactCloneSimilarity {
				class = constants.DupExactClone
			}
			pairs = append(pairs, Pair{
				Class:      class,
				Similarity: sim,
				A:          a.ref,
				B:          b.ref,
			})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].Similarity != pairs[j].Similarity {
			return pairs[i].Similarity > pairs[j].Similarity
		}
		return pairs[i].A.Path+pairs[i].A.Name < pairs[j].A.Path+pairs[j].A.Name
	})
	if len(pairs) > constants.MaxDuplicatePairs {
		return pairs[:constants.MaxDuplicatePairs]
	}
	return pairs
}

func jaccard(a, b map[uint64]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	small, large := a, b
	if len(b) < len(a) {
		small, large = b, a
	}
	inter := 0
	for k := range small {
		if _, ok := large[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
