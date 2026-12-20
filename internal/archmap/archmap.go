// Package archmap analyzes Go package structure, internal dependencies,
// intra-package cohesion clusters, feature envy, thin wrappers, and
// identifier TF-IDF vectors, and renders deterministic Markdown maps.
package archmap

import (
	"bufio"
	"context"
	"fmt"
	"go/ast"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
	"github.com/bperin/go-hygiene/internal/embed"
)

// Options configures repository analysis thresholds.
type Options struct {
	SkipDirs       []string
	MinClusterSize int
	EnvyRatio      float64
}

// Report holds the complete architectural map and detected anomalies.
type Report struct {
	Module    string    `json:"module"`
	Root      string    `json:"root"`
	Files     int       `json:"files"`
	LOC       int       `json:"loc"`
	Packages  []Package `json:"packages"`
	Edges     []Edge    `json:"edges,omitempty"`
	Anomalies []Anomaly `json:"anomalies,omitempty"`
}

// Package summarizes one Go package and its internal coupling metrics.
type Package struct {
	Path               string             `json:"path"`
	ImportPath         string             `json:"import_path"`
	Name               string             `json:"name"`
	Files              int                `json:"files"`
	LOC                int                `json:"loc"`
	ExportedTypes      int                `json:"exported_types"`
	ExportedFuncs      int                `json:"exported_funcs"`
	InternalImports    []string           `json:"internal_imports,omitempty"`
	FanIn              int                `json:"fan_in"`
	FanOut             int                `json:"fan_out"`
	TopTerms           []string           `json:"top_terms,omitempty"`
	Clusters           []Cluster          `json:"clusters,omitempty"`
	CentroidSimilarity *float64           `json:"centroid_similarity,omitempty"`
	EmbeddingNote      string             `json:"embedding_note,omitempty"`
	TFIDF              map[string]float64 `json:"-"`
}

// Cluster describes a connected component inside a package's symbol graph.
type Cluster struct {
	Size    int      `json:"size"`
	Symbols []string `json:"symbols"`
}

// Edge represents a directed internal import from one package to another.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Anomaly represents a structural smell detected by archmap.
type Anomaly struct {
	Kind          string  `json:"kind"`
	Package       string  `json:"package"`
	File          string  `json:"file,omitempty"`
	TargetPackage string  `json:"target_package,omitempty"`
	Ratio         float64 `json:"ratio,omitempty"`
	Message       string  `json:"message"`
}

type fileInfo struct {
	rel     string
	pkgRel  string
	pkgName string
	loc     int
	astFile *ast.File
	imports map[string]string // alias -> target pkgRel (internal only)
	rawImps []rawImport
	decls   []declInfo
	funcs   int
	types   int
}

type rawImport struct {
	alias   string // explicit alias if non-empty
	pkgRel  string
	ignored bool
}

type declInfo struct {
	key      string
	name     string
	isType   bool
	exported bool
	fileRel  string
	node     ast.Node
	recvType string
}

type pkgWork struct {
	rel       string
	name      string
	files     []*fileInfo
	decls     map[string]declInfo
	nameToKey map[string]string
	importSet map[string]bool
	terms     map[string]int
}

// Analyze walks repo, builds the internal dependency and symbol graphs, and
// returns a deterministic architectural Report.
func Analyze(repo string, opts Options) (Report, error) {
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return Report{}, err
	}
	opts = normalizeOpts(opts)
	modPath, err := readModulePath(absRepo)
	if err != nil {
		return Report{}, err
	}
	pkgs, err := collectPackages(absRepo, modPath, opts.SkipDirs)
	if err != nil {
		return Report{}, err
	}
	pkgNames := resolvePackageNames(pkgs)
	finalizeImports(pkgs, pkgNames)

	rep := buildReport(absRepo, modPath, pkgs, opts)
	return rep, nil
}

// AttachEmbeddings optionally calls an OpenAI-compatible embeddings endpoint
// to annotate each package with its cosine similarity to the repository centroid.
func AttachEmbeddings(ctx context.Context, client *embed.Client, rep *Report) error {
	if client == nil || rep == nil || len(rep.Packages) == 0 {
		return nil
	}
	inputs := make([]string, len(rep.Packages))
	for i, pkg := range rep.Packages {
		terms := strings.Join(pkg.TopTerms, ", ")
		inputs[i] = fmt.Sprintf("package %s (%s): %s; imports: %s",
			pkg.Path, pkg.Name, terms, strings.Join(pkg.InternalImports, ", "))
	}
	vecs, err := client.Embed(ctx, inputs)
	if err != nil {
		return err
	}
	center := embed.Centroid(vecs)
	if len(center) == 0 {
		return nil
	}
	for i := range rep.Packages {
		sim := embed.CosineSimilarity(vecs[i], center)
		rep.Packages[i].CentroidSimilarity = &sim
		rep.Packages[i].EmbeddingNote = fmt.Sprintf("centroid_sim=%.2f", sim)
	}
	return nil
}

func normalizeOpts(opts Options) Options {
	if opts.MinClusterSize <= 0 {
		opts.MinClusterSize = constants.DefaultMinClusterSize
	}
	if opts.EnvyRatio <= 0 {
		opts.EnvyRatio = constants.DefaultEnvyRatio
	}
	return opts
}

func readModulePath(absRepo string) (string, error) {
	f, err := os.Open(filepath.Join(absRepo, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("archmap: open go.mod: %w", err)
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if !strings.HasPrefix(line, "module ") {
			continue
		}
		mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
		if unq, err := strconv.Unquote(mod); err == nil {
			mod = unq
		}
		if mod != "" {
			return mod, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("archmap: read go.mod: %w", err)
	}
	return "", fmt.Errorf("archmap: module directive not found in go.mod")
}

func addFileToPackage(pkgs map[string]*pkgWork, fi *fileInfo) {
	pw, ok := pkgs[fi.pkgRel]
	if !ok {
		pw = &pkgWork{
			rel:       fi.pkgRel,
			name:      fi.pkgName,
			decls:     make(map[string]declInfo),
			nameToKey: make(map[string]string),
			importSet: make(map[string]bool),
			terms:     make(map[string]int),
		}
		pkgs[fi.pkgRel] = pw
	}
	pw.files = append(pw.files, fi)
	for _, ri := range fi.rawImps {
		if ri.pkgRel != fi.pkgRel {
			pw.importSet[ri.pkgRel] = true
		}
	}
	for _, d := range fi.decls {
		pw.decls[d.key] = d
		if _, exists := pw.nameToKey[d.name]; !exists || d.recvType == "" {
			pw.nameToKey[d.name] = d.key
		}
		addTokens(pw.terms, splitIdentifier(d.name))
	}
	base := strings.TrimSuffix(path.Base(fi.rel), ".go")
	addTokens(pw.terms, splitIdentifier(base))
}

func resolvePackageNames(pkgs map[string]*pkgWork) map[string]string {
	names := make(map[string]string, len(pkgs))
	for rel, pw := range pkgs {
		names[rel] = pw.name
	}
	return names
}

func finalizeImports(pkgs map[string]*pkgWork, pkgNames map[string]string) {
	for _, pw := range pkgs {
		for _, fi := range pw.files {
			resolveFileImports(fi, pkgNames)
		}
	}
}

func resolveFileImports(fi *fileInfo, pkgNames map[string]string) {
	for _, ri := range fi.rawImps {
		if ri.ignored {
			continue
		}
		alias := ri.alias
		if alias == "" {
			alias = pkgNames[ri.pkgRel]
		}
		if alias == "" {
			alias = path.Base(ri.pkgRel)
		}
		fi.imports[alias] = ri.pkgRel
	}
}

func buildReport(absRepo, modPath string, pkgs map[string]*pkgWork, opts Options) Report {
	keys := make([]string, 0, len(pkgs))
	for k := range pkgs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	tfidf := computeTFIDF(pkgs, keys)
	fanIn := make(map[string]int, len(pkgs))
	var edges []Edge
	for _, from := range keys {
		imps := sortedKeys(pkgs[from].importSet)
		for _, to := range imps {
			if _, ok := pkgs[to]; !ok {
				continue
			}
			fanIn[to]++
			edges = append(edges, Edge{From: from, To: to})
		}
	}

	rep := Report{
		Module: modPath,
		Root:   absRepo,
		Edges:  edges,
	}
	for _, k := range keys {
		pw := pkgs[k]
		pkg, anomalies := analyzePackage(pw, modPath, fanIn[k], tfidf[k], opts)
		rep.Files += pkg.Files
		rep.LOC += pkg.LOC
		rep.Packages = append(rep.Packages, pkg)
		rep.Anomalies = append(rep.Anomalies, anomalies...)
	}
	sortAnomalies(rep.Anomalies)
	return rep
}

func analyzePackage(pw *pkgWork, modPath string, fanIn int, vec map[string]float64, opts Options) (Package, []Anomaly) {
	sort.Slice(pw.files, func(i, j int) bool { return pw.files[i].rel < pw.files[j].rel })
	loc, expTypes, expFuncs := 0, 0, 0
	for _, fi := range pw.files {
		loc += fi.loc
		for _, d := range fi.decls {
			if !d.exported {
				continue
			}
			if d.isType {
				expTypes++
			} else {
				expFuncs++
			}
		}
	}
	imps := sortedKeys(pw.importSet)
	impPath := modPath
	if pw.rel != "." {
		impPath = modPath + "/" + pw.rel
	}
	clusters := findClusters(pw, opts.MinClusterSize)
	pkg := Package{
		Path:            pw.rel,
		ImportPath:      impPath,
		Name:            pw.name,
		Files:           len(pw.files),
		LOC:             loc,
		ExportedTypes:   expTypes,
		ExportedFuncs:   expFuncs,
		InternalImports: imps,
		FanIn:           fanIn,
		FanOut:          len(imps),
		TopTerms:        topTerms(vec, constants.DefaultTopTerms),
		Clusters:        clusters,
		TFIDF:           vec,
	}
	var anomalies []Anomaly
	if len(clusters) >= 2 {
		anomalies = append(anomalies, splitAnomaly(pw.rel, clusters))
	}
	anomalies = append(anomalies, detectEnvyAndWrappers(pw, opts.EnvyRatio)...)
	return pkg, anomalies
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortAnomalies(items []Anomaly) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Package != b.Package {
			return a.Package < b.Package
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Message < b.Message
	})
}
