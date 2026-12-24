// Package report formats scan, duplicate, and Jev results as terminal text or JSON.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/bperin/go-hygiene/internal/archmap"
	"github.com/bperin/go-hygiene/internal/deadcode"
	"github.com/bperin/go-hygiene/internal/decisions"
	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/jev"
	"github.com/bperin/go-hygiene/internal/scan"
)

// Bundle combines static hygiene, duplicate, architecture map, Decisions, and optional Jev results.
type Bundle struct {
	Scan               *scan.Result                 `json:"scan,omitempty"`
	Blocking           []scan.Finding               `json:"blocking,omitempty"`
	Duplicates         []duplicates.Pair            `json:"duplicates,omitempty"`
	HygieneVerdicts    []jev.HygieneVerdict         `json:"hygiene_verdicts,omitempty"`
	DuplicateVerdicts  []jev.DuplicateVerdict       `json:"duplicate_verdicts,omitempty"`
	DecisionDuplicates []decisions.DuplicateVerdict `json:"decision_duplicates,omitempty"`
	Decisions          *decisions.RepoReport        `json:"decisions,omitempty"`
	Map                *archmap.Report              `json:"map,omitempty"`
	Deadcode           *deadcode.Result             `json:"deadcode,omitempty"`
}

// WriteJSON emits b as formatted JSON to w.
func WriteJSON(w io.Writer, b Bundle) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(b)
}

// WriteText renders a concise human-readable report to w.
func WriteText(w io.Writer, b Bundle) {
	if b.Scan != nil {
		writeScan(w, *b.Scan)
	}
	writeBlocking(w, b.Blocking)
	if len(b.Duplicates) > 0 {
		writeDuplicates(w, b.Duplicates)
	}
	if len(b.HygieneVerdicts) > 0 {
		writeHygieneVerdicts(w, b.HygieneVerdicts)
	}
	if len(b.DuplicateVerdicts) > 0 {
		writeDuplicateVerdicts(w, b.DuplicateVerdicts)
	}
	if len(b.DecisionDuplicates) > 0 {
		writeDecisionDuplicates(w, b.DecisionDuplicates)
	}
	if b.Decisions != nil {
		writeDecisionsReport(w, *b.Decisions)
	}
	if b.Map != nil {
		fmt.Fprintln(w, archmap.RenderMarkdown(*b.Map))
	}
	if b.Deadcode != nil {
		writeDeadcodeReport(w, *b.Deadcode)
	}
}

func writeBlocking(w io.Writer, findings []scan.Finding) {
	if len(findings) == 0 {
		return
	}
	fmt.Fprintf(w, "\nBlocking violations (%d):\n", len(findings))
	for _, f := range findings {
		fmt.Fprintf(w, "  %-20s %-4s %s:%d  %s\n", f.Rule, f.Kind, f.Path, f.Line, f.Message)
	}
}

func writeScan(w io.Writer, res scan.Result) {
	fmt.Fprintf(w, "Repo: %s (%d Go files scanned)\n", res.Repo, res.ScannedFiles)
	if len(res.Counts) == 0 {
		fmt.Fprintln(w, "Counts: clean (0 findings)")
		return
	}
	keys := make([]string, 0, len(res.Counts))
	for k := range res.Counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintln(w, "\nCounts (prod / test / mock):")
	for _, k := range keys {
		c := res.Counts[k]
		fmt.Fprintf(w, "  %-20s %4d prod | %4d test | %4d mock\n", k, c.Prod, c.Test, c.Mock)
	}
}

func writeDuplicates(w io.Writer, pairs []duplicates.Pair) {
	fmt.Fprintf(w, "\nDuplicate candidates (%d):\n", len(pairs))
	for _, p := range pairs {
		embedNote := ""
		if p.EmbedSimilarity != nil {
			embedNote = fmt.Sprintf(" embed=%.2f", *p.EmbedSimilarity)
		}
		fmt.Fprintf(w, "  %-18s %.2f%s  %s:%d (%s)  <->  %s:%d (%s)\n",
			p.Class, p.Similarity, embedNote, p.A.Path, p.A.StartLine, p.A.Name, p.B.Path, p.B.StartLine, p.B.Name)
	}
}

func writeHygieneVerdicts(w io.Writer, verdicts []jev.HygieneVerdict) {
	fmt.Fprintln(w, "\nJev hygiene verdicts:")
	for _, v := range verdicts {
		fmt.Fprintf(w, "  %-9s %.2f  %-24s %s\n", v.Action, v.CleanupProb, v.SQLClass, v.Path)
	}
}

func writeDuplicateVerdicts(w io.Writer, verdicts []jev.DuplicateVerdict) {
	fmt.Fprintln(w, "\nJev duplicate verdicts:")
	for _, v := range verdicts {
		fmt.Fprintf(w, "  %-21s (conf %.2f, sim %.2f)  %s:%s  <->  %s:%s\n",
			v.Choice, v.Confidence, v.Similarity, v.A.Path, v.A.Name, v.B.Path, v.B.Name)
	}
}

func writeDecisionDuplicates(w io.Writer, verdicts []decisions.DuplicateVerdict) {
	fmt.Fprintln(w, "\nDecisions duplicate verdicts:")
	for _, v := range verdicts {
		fmt.Fprintf(w, "  %-21s %-12s (conf %.2f, sim %.2f)  %s:%s  <->  %s:%s\n",
			v.Verdict, v.Survivor, v.Confidence, v.Similarity, v.A.Path, v.A.Name, v.B.Path, v.B.Name)
	}
}

func writeDecisionsReport(w io.Writer, rep decisions.RepoReport) {
	fmt.Fprintf(w, "# Go Hygiene Decisions Report\n\n")
	fmt.Fprintf(w, "- **Repo:** `%s`\n", rep.Repo)
	fmt.Fprintf(w, "- **Model:** `%s` (`%s`)\n", rep.Model, rep.Backend)
	fmt.Fprintf(w, "- **Questions:** %d batch1 / %d batch2 (cache hits: %d)\n", rep.Batch1Questions, rep.Batch2Questions, rep.CacheHits)
	fmt.Fprintf(w, "- **Tokens:** %d input / %d output\n", rep.TotalInputTokens, rep.TotalOutputToks)

	writeDecisionsPackages(w, rep.Packages)
	writeDecisionsFiles(w, rep.Files)
	writeDecisionsPairs(w, rep.Pairs)
	writeDecisionsFunctions(w, rep.Functions)
}

func writeDecisionsPackages(w io.Writer, pkgs []decisions.PackageVerdict) {
	var interesting []decisions.PackageVerdict
	for _, p := range pkgs {
		if p.Fate != "keep" {
			interesting = append(interesting, p)
		}
	}
	if len(interesting) == 0 {
		return
	}
	fmt.Fprintf(w, "\n## Packages to Eliminate / Fold / Split (%d)\n\n", len(interesting))
	fmt.Fprintln(w, "| Package | Fate | Files | Prod LOC | Conf |")
	fmt.Fprintln(w, "| --- | --- | ---: | ---: | ---: |")
	for _, p := range interesting {
		fmt.Fprintf(w, "| `%s` | `%s` | %d | %d | %.2f |\n", p.Path, p.Fate, p.Files, p.ProdLOC, p.Confidence)
	}
}

func writeDecisionsFiles(w io.Writer, files []decisions.FileVerdict) {
	if len(files) == 0 {
		return
	}
	limit := min(len(files), 25)
	fmt.Fprintf(w, "\n## Top Files (%d of %d)\n\n", limit, len(files))
	fmt.Fprintln(w, "| File | Fate | Bloat Cause | Delete | Dup | LOC |")
	fmt.Fprintln(w, "| --- | --- | --- | ---: | ---: | ---: |")
	for _, f := range files[:limit] {
		fmt.Fprintf(w, "| `%s` | `%s` | `%s` | %.2f | %.2f | %d |\n", f.Path, f.Fate, f.BloatCause, f.ShouldDelete, f.DuplicatesOther, f.LOC)
	}
}

func writeDecisionsPairs(w io.Writer, pairs []decisions.DuplicateVerdict) {
	if len(pairs) == 0 {
		return
	}
	limit := min(len(pairs), 25)
	fmt.Fprintf(w, "\n## Duplicate Pairs (%d of %d)\n\n", limit, len(pairs))
	fmt.Fprintln(w, "| Verdict | Survivor | Sim | A | B |")
	fmt.Fprintln(w, "| --- | --- | ---: | --- | --- |")
	for _, p := range pairs[:limit] {
		fmt.Fprintf(w, "| `%s` | `%s` | %.2f | `%s:%s` | `%s:%s` |\n",
			p.Verdict, p.Survivor, p.Similarity, p.A.Path, p.A.Name, p.B.Path, p.B.Name)
	}
}

func writeDecisionsFunctions(w io.Writer, fns []decisions.FunctionVerdict) {
	if len(fns) == 0 {
		return
	}
	limit := min(len(fns), 30)
	fmt.Fprintf(w, "\n## Hotspot Functions (`--deep`, %d of %d)\n\n", limit, len(fns))
	fmt.Fprintln(w, "| File | Function | Lines | Callers | Action | Reason | Score |")
	fmt.Fprintln(w, "| --- | --- | ---: | ---: | --- | --- | ---: |")
	for _, fn := range fns[:limit] {
		reason := fn.Reason
		if reason == "" {
			reason = "none"
		}
		fmt.Fprintf(w, "| `%s:%d` | `%s` | %d | %d | `%s` | `%s` | %.2f |\n", fn.Path, fn.StartLine, fn.Name, fn.Lines, fn.Callers, fn.Action, reason, fn.Score)
	}
}

func writeDeadcodeReport(w io.Writer, res deadcode.Result) {
	fmt.Fprintf(w, "# Go Hygiene Deadcode Reachability Report\n\n")
	if res.Repo != "" {
		fmt.Fprintf(w, "- **Repo:** `%s`\n", res.Repo)
	}
	if len(res.Entry) > 0 {
		fmt.Fprintf(w, "- **Entry:** `%s`\n", strings.Join(res.Entry, ", "))
	}
	if res.TotalUnreachable == 0 {
		fmt.Fprintln(w, "- **Status:** Clean (0 unreachable functions)")
		if res.FilteredOut > 0 {
			fmt.Fprintf(w, "- **Filtered by allow-prefix:** %d\n", res.FilteredOut)
		}
		return
	}
	fmt.Fprintf(w, "- **Unreachable functions:** %d (across %d packages)\n", res.TotalUnreachable, len(res.Packages))
	if res.FilteredOut > 0 {
		fmt.Fprintf(w, "- **Filtered by allow-prefix:** %d\n", res.FilteredOut)
	}
	for _, pkg := range res.Packages {
		fmt.Fprintf(w, "\n### %s (%d)\n", pkg.Package, len(pkg.Funcs))
		for _, fn := range pkg.Funcs {
			fmt.Fprintf(w, "  %-40s %s\n", fmt.Sprintf("%s:%d:%d", fn.Path, fn.Line, fn.Col), fn.Name)
		}
	}
}
