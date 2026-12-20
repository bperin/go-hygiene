package archmap

import (
	"fmt"
	"go/ast"
	"math"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/bperin/go-hygiene/internal/constants"
)

func findClusters(pw *pkgWork, minSize int) []Cluster {
	adj := buildSymbolGraph(pw)
	keys := make([]string, 0, len(pw.decls))
	for k := range pw.decls {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	visited := make(map[string]bool, len(keys))
	var clusters []Cluster
	for _, start := range keys {
		if visited[start] {
			continue
		}
		comp := bfsComponent(start, adj, visited)
		if len(comp) < minSize {
			continue
		}
		sort.Strings(comp)
		clusters = append(clusters, Cluster{Size: len(comp), Symbols: comp})
	}
	sort.Slice(clusters, func(i, j int) bool {
		if clusters[i].Size != clusters[j].Size {
			return clusters[i].Size > clusters[j].Size
		}
		return clusters[i].Symbols[0] < clusters[j].Symbols[0]
	})
	return clusters
}

func buildSymbolGraph(pw *pkgWork) map[string]map[string]bool {
	adj := make(map[string]map[string]bool, len(pw.decls))
	for k := range pw.decls {
		adj[k] = make(map[string]bool)
	}
	for _, d := range pw.decls {
		if d.recvType != "" {
			if target, ok := pw.decls[d.recvType]; ok {
				connect(adj, d.key, target.key)
			}
		}
		for _, target := range declSamePkgRefs(d, pw) {
			connect(adj, d.key, target)
		}
	}
	return adj
}

func connect(adj map[string]map[string]bool, a, b string) {
	if a == b {
		return
	}
	adj[a][b] = true
	adj[b][a] = true
}

func bfsComponent(start string, adj map[string]map[string]bool, visited map[string]bool) []string {
	queue := []string{start}
	visited[start] = true
	var comp []string
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		comp = append(comp, cur)
		neighbors := sortedKeys(adj[cur])
		for _, next := range neighbors {
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return comp
}

func declSamePkgRefs(d declInfo, pw *pkgWork) []string {
	selIdents := collectSelectorIdents(d.node)
	var refs []string
	seen := make(map[string]bool)
	ast.Inspect(d.node, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || selIdents[id] || id.Name == "_" {
			return true
		}
		target, exists := pw.nameToKey[id.Name]
		if !exists || target == d.key || seen[target] {
			return true
		}
		seen[target] = true
		refs = append(refs, target)
		return true
	})
	return refs
}

func collectSelectorIdents(node ast.Node) map[*ast.Ident]bool {
	skip := make(map[*ast.Ident]bool)
	ast.Inspect(node, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			skip[sel.Sel] = true
		}
		return true
	})
	return skip
}

func splitAnomaly(pkgRel string, clusters []Cluster) Anomaly {
	parts := make([]string, 0, len(clusters))
	for _, c := range clusters {
		sample := c.Symbols
		if len(sample) > 3 {
			sample = sample[:3]
		}
		parts = append(parts, fmt.Sprintf("[%d: %s]", c.Size, strings.Join(sample, ", ")))
	}
	return Anomaly{
		Kind:    constants.AnomalySplitCandidate,
		Package: pkgRel,
		Message: fmt.Sprintf("%d disconnected symbol clusters: %s", len(clusters), strings.Join(parts, " ")),
	}
}

func detectEnvyAndWrappers(pw *pkgWork, envyRatio float64) []Anomaly {
	if pw.name == "main" {
		return nil
	}
	var anomalies []Anomaly
	wrapperTargets := make(map[string]bool)
	wrapperCount := 0
	for _, fi := range pw.files {
		if a, ok := detectFileEnvy(fi, pw, envyRatio); ok {
			anomalies = append(anomalies, a)
		}
		if target, ok := detectFileWrapper(fi); ok {
			wrapperCount++
			wrapperTargets[target] = true
		}
	}
	if len(pw.files) > 0 && wrapperCount == len(pw.files) && len(wrapperTargets) == 1 {
		target := sortedKeys(wrapperTargets)[0]
		anomalies = append(anomalies, Anomaly{
			Kind:          constants.AnomalyThinWrapper,
			Package:       pw.rel,
			TargetPackage: target,
			Message:       fmt.Sprintf("package only forwards calls to %s", target),
		})
		return anomalies
	}
	for _, fi := range pw.files {
		if target, ok := detectFileWrapper(fi); ok {
			anomalies = append(anomalies, Anomaly{
				Kind:          constants.AnomalyThinWrapper,
				Package:       pw.rel,
				File:          fi.rel,
				TargetPackage: target,
				Message:       fmt.Sprintf("file only forwards calls to %s", target),
			})
		}
	}
	return anomalies
}

func adapterParent(pkgRel string) string {
	base := path.Base(pkgRel)
	if !constants.AdapterSubpackages()[base] {
		return ""
	}
	parent := path.Dir(pkgRel)
	if parent == "." || parent == "" || parent == "/" {
		return ""
	}
	return parent
}

func detectFileEnvy(fi *fileInfo, pw *pkgWork, envyRatio float64) (Anomaly, bool) {
	parent := adapterParent(pw.rel)
	crossRefs := make(map[string]int)
	totalCross := 0
	ast.Inspect(fi.astFile, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if target, isInternal := fi.imports[id.Name]; isInternal && target != pw.rel && target != parent {
			crossRefs[target]++
			totalCross++
		}
		return true
	})
	sameRefs := 0
	for _, d := range fi.decls {
		sameRefs += len(declSamePkgRefs(d, pw))
	}
	total := sameRefs + totalCross
	if total < constants.DefaultMinEnvyRefs || totalCross == 0 {
		return Anomaly{}, false
	}
	bestPkg, bestCount := maxCountKey(crossRefs)
	ratio := float64(bestCount) / float64(total)
	if ratio <= envyRatio {
		return Anomaly{}, false
	}
	return Anomaly{
		Kind:          constants.AnomalyMisplacedFile,
		Package:       pw.rel,
		File:          fi.rel,
		TargetPackage: bestPkg,
		Ratio:         ratio,
		Message:       fmt.Sprintf("%d/%d (%.0f%%) internal refs point to %s", bestCount, total, ratio*100, bestPkg),
	}, true
}

func maxCountKey(counts map[string]int) (string, int) {
	bestKey := ""
	bestVal := -1
	for k, v := range counts {
		if v > bestVal || (v == bestVal && k < bestKey) {
			bestKey = k
			bestVal = v
		}
	}
	return bestKey, bestVal
}

func detectFileWrapper(fi *fileInfo) (string, bool) {
	if fi.funcs == 0 || fi.types > 0 {
		return "", false
	}
	target := ""
	for _, decl := range fi.astFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !isUserFunc(fn) {
			continue
		}
		pkg, ok := forwardedTarget(fn, fi.imports)
		if !ok {
			return "", false
		}
		if target != "" && target != pkg {
			return "", false
		}
		target = pkg
	}
	return target, target != ""
}

func isUserFunc(fn *ast.FuncDecl) bool {
	return fn.Name != nil && fn.Name.Name != "_" && fn.Name.Name != "init"
}

func forwardedTarget(fn *ast.FuncDecl, imports map[string]string) (string, bool) {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return "", false
	}
	var call *ast.CallExpr
	switch st := fn.Body.List[0].(type) {
	case *ast.ReturnStmt:
		if len(st.Results) != 1 {
			return "", false
		}
		call, _ = st.Results[0].(*ast.CallExpr)
	case *ast.ExprStmt:
		call, _ = st.X.(*ast.CallExpr)
	default:
		return "", false
	}
	if call == nil {
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	target, ok := imports[id.Name]
	return target, ok
}

// splitIdentifier splits camelCase, acronyms, and snake_case into lowercase tokens.
func splitIdentifier(raw string) []string {
	var tokens []string
	var buf []rune
	runes := []rune(raw)
	flush := func() {
		if len(buf) > 1 {
			tokens = append(tokens, strings.ToLower(string(buf)))
		}
		buf = buf[:0]
	}
	for i, r := range runes {
		if r == '_' || r == '-' || r == '.' {
			flush()
			continue
		}
		if isWordBoundary(runes, i) {
			flush()
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf = append(buf, r)
		}
	}
	flush()
	return tokens
}

func isWordBoundary(runes []rune, i int) bool {
	if i == 0 {
		return false
	}
	cur := runes[i]
	prev := runes[i-1]
	if unicode.IsUpper(cur) && unicode.IsLower(prev) {
		return true
	}
	if unicode.IsUpper(cur) && unicode.IsUpper(prev) && i+1 < len(runes) && unicode.IsLower(runes[i+1]) {
		return true
	}
	return false
}

func addTokens(dst map[string]int, tokens []string) {
	for _, tok := range tokens {
		dst[tok]++
	}
}

func computeTFIDF(pkgs map[string]*pkgWork, keys []string) map[string]map[string]float64 {
	df := make(map[string]int)
	for _, k := range keys {
		for term := range pkgs[k].terms {
			df[term]++
		}
	}
	n := float64(len(keys))
	out := make(map[string]map[string]float64, len(keys))
	for _, k := range keys {
		vec := make(map[string]float64, len(pkgs[k].terms))
		normSq := 0.0
		for term, count := range pkgs[k].terms {
			idf := math.Log((n+1.0)/(float64(df[term])+1.0)) + 1.0
			w := float64(count) * idf
			vec[term] = w
			normSq += w * w
		}
		if norm := math.Sqrt(normSq); norm > 0 {
			for term := range vec {
				vec[term] /= norm
			}
		}
		out[k] = vec
	}
	return out
}

func topTerms(vec map[string]float64, limit int) []string {
	type pair struct {
		term  string
		score float64
	}
	items := make([]pair, 0, len(vec))
	for t, s := range vec {
		items = append(items, pair{term: t, score: s})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].term < items[j].term
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.term
	}
	return out
}

// CosineSimilarity computes cosine similarity between two sparse TF-IDF vectors.
func CosineSimilarity(a, b map[string]float64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for k, va := range a {
		normA += va * va
		if vb, ok := b[k]; ok {
			dot += va * vb
		}
	}
	for _, vb := range b {
		normB += vb * vb
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}
