// Package report formats scan, duplicate, and Jev results as terminal text or JSON.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/bperin/go-hygiene/internal/archmap"
	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/jev"
	"github.com/bperin/go-hygiene/internal/scan"
)

// Bundle combines static hygiene, duplicate, architecture map, and optional Jev results.
type Bundle struct {
	Scan              *scan.Result           `json:"scan,omitempty"`
	Blocking          []scan.Finding         `json:"blocking,omitempty"`
	Duplicates        []duplicates.Pair      `json:"duplicates,omitempty"`
	HygieneVerdicts   []jev.HygieneVerdict   `json:"hygiene_verdicts,omitempty"`
	DuplicateVerdicts []jev.DuplicateVerdict `json:"duplicate_verdicts,omitempty"`
	Map               *archmap.Report        `json:"map,omitempty"`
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
	if len(b.Blocking) > 0 {
		fmt.Fprintf(w, "\nBlocking violations (%d):\n", len(b.Blocking))
		for _, f := range b.Blocking {
			fmt.Fprintf(w, "  %-20s %-4s %s:%d  %s\n", f.Rule, f.Kind, f.Path, f.Line, f.Message)
		}
	}
	if len(b.Duplicates) > 0 {
		writeDuplicates(w, b.Duplicates)
	}
	if len(b.HygieneVerdicts) > 0 {
		writeHygieneVerdicts(w, b.HygieneVerdicts)
	}
	if len(b.DuplicateVerdicts) > 0 {
		writeDuplicateVerdicts(w, b.DuplicateVerdicts)
	}
	if b.Map != nil {
		fmt.Fprintln(w, archmap.RenderMarkdown(*b.Map))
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
