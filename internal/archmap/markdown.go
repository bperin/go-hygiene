package archmap

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

// RenderMarkdown returns a deterministic Markdown block wrapped in go-hygiene
// map markers suitable for embedding in docs/ARCHITECTURE.md.
func RenderMarkdown(rep Report) string {
	var b strings.Builder
	b.WriteString(constants.MapMarkerStart + "\n")
	fmt.Fprintf(&b, "Module: `%s` | Packages: %d | Files: %d | Prod LOC: %d\n\n",
		rep.Module, len(rep.Packages), rep.Files, rep.LOC)
	writePackageTable(&b, rep.Packages)
	if len(rep.Edges) > 0 && len(rep.Edges) <= constants.DefaultMaxMermaidEdge {
		writeMermaid(&b, rep.Packages, rep.Edges)
	}
	writeAnomalies(&b, rep.Anomalies)
	b.WriteString(constants.MapMarkerEnd)
	return b.String()
}

func writePackageTable(b *strings.Builder, pkgs []Package) {
	b.WriteString("| Package | Files | LOC | Types | Funcs | Fan-in | Fan-out | Internal Imports | Top Terms |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |\n")
	for _, p := range pkgs {
		imps := "-"
		if len(p.InternalImports) > 0 {
			imps = strings.Join(p.InternalImports, ", ")
		}
		terms := "-"
		if len(p.TopTerms) > 0 {
			terms = strings.Join(p.TopTerms, ", ")
		}
		if p.EmbeddingNote != "" {
			terms = fmt.Sprintf("%s (%s)", terms, p.EmbeddingNote)
		}
		fmt.Fprintf(b, "| `%s` | %d | %d | %d | %d | %d | %d | %s | %s |\n",
			p.Path, p.Files, p.LOC, p.ExportedTypes, p.ExportedFuncs, p.FanIn, p.FanOut, imps, terms)
	}
	b.WriteString("\n")
}

func writeMermaid(b *strings.Builder, pkgs []Package, edges []Edge) {
	ids := make(map[string]string, len(pkgs))
	b.WriteString("```mermaid\nflowchart LR\n")
	for i, p := range pkgs {
		id := fmt.Sprintf("p%d", i)
		ids[p.Path] = id
		fmt.Fprintf(b, "  %s[\"%s\"]\n", id, p.Path)
	}
	sorted := append([]Edge(nil), edges...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].From != sorted[j].From {
			return sorted[i].From < sorted[j].From
		}
		return sorted[i].To < sorted[j].To
	})
	for _, e := range sorted {
		fromID, okF := ids[e.From]
		toID, okT := ids[e.To]
		if okF && okT {
			fmt.Fprintf(b, "  %s --> %s\n", fromID, toID)
		}
	}
	b.WriteString("```\n\n")
}

func writeAnomalies(b *strings.Builder, anomalies []Anomaly) {
	if len(anomalies) == 0 {
		b.WriteString("Anomalies: none detected.\n")
		return
	}
	fmt.Fprintf(b, "Anomalies (%d):\n", len(anomalies))
	for _, a := range anomalies {
		loc := a.Package
		if a.File != "" {
			loc = a.File
		}
		fmt.Fprintf(b, "- `%s` `%s`: %s\n", a.Kind, loc, a.Message)
	}
}

// CheckMarkdown verifies that mdPath contains the exact marker-wrapped block
// produced by RenderMarkdown(rep).
func CheckMarkdown(mdPath string, rep Report) (bool, string, error) {
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		return false, "", err
	}
	content := string(raw)
	start := strings.Index(content, constants.MapMarkerStart)
	if start < 0 {
		return false, fmt.Sprintf("missing start marker %q in %s", constants.MapMarkerStart, mdPath), nil
	}
	end := strings.Index(content[start:], constants.MapMarkerEnd)
	if end < 0 {
		return false, fmt.Sprintf("missing end marker %q in %s", constants.MapMarkerEnd, mdPath), nil
	}
	existing := content[start : start+end+len(constants.MapMarkerEnd)]
	expected := RenderMarkdown(rep)
	if existing != expected {
		return false, fmt.Sprintf("architecture map drift detected in %s", mdPath), nil
	}
	return true, fmt.Sprintf("architecture map matches %s", mdPath), nil
}
