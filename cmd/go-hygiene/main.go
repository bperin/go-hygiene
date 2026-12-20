// Command go-hygiene runs zero-dependency Go AST hygiene checks, duplicate-logic
// detection, and optional TypeSafe Jev semantic triage.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/bperin/go-hygiene/internal/config"
	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/jev"
	"github.com/bperin/go-hygiene/internal/report"
	"github.com/bperin/go-hygiene/internal/scan"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 2
	}
	cmd := args[0]
	if cmd == "version" {
		fmt.Printf("go-hygiene %s (commit %s, built %s)\n", version, commit, date)
		return 0
	}
	opts, err := parseFlags(cmd, args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	switch cmd {
	case "check":
		return runCheck(opts)
	case "duplicates":
		return runDuplicates(opts)
	case "audit":
		return runAudit(opts)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		printUsage()
		return 2
	}
}

type stringSliceFlag []string

func (f *stringSliceFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *stringSliceFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*f = append(*f, trimmed)
		}
	}
	return nil
}

func parseFlags(cmd string, args []string) (config.Options, error) {
	opts := config.Default()
	var skipDirs stringSliceFlag
	var allowRawSQL stringSliceFlag
	var allowConstFiles stringSliceFlag
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.StringVar(&opts.ConfigDir, "config-dir", opts.ConfigDir, "directory allowed to read env vars")
	fs.StringVar(&opts.ConstantsDir, "constants-dir", opts.ConstantsDir, "directory allowed to hold shared constants")
	fs.Var(&skipDirs, "skip-dir", "directory name or repo-relative path to skip (repeatable or comma-separated)")
	fs.Var(&allowRawSQL, "allow-raw-sql", "repo-relative file path allowed to contain raw SQL/DDL (repeatable or comma-separated)")
	fs.Var(&allowConstFiles, "allow-const-file", "repo-relative file path allowed to hold constants (repeatable or comma-separated)")
	fs.IntVar(&opts.MaxLOC, "max-loc", opts.MaxLOC, "max LOC before oversized_file warning")
	fs.IntVar(&opts.MinDupLines, "min-dup-lines", opts.MinDupLines, "minimum function lines for duplicate scan")
	fs.Float64Var(&opts.MinSimilarity, "min-similarity", opts.MinSimilarity, "minimum Jaccard similarity for overlaps")
	fs.BoolVar(&opts.IncludeTests, "include-tests", opts.IncludeTests, "include *_test.go in duplicate scan")
	fs.BoolVar(&opts.FailTestSQL, "fail-test-sql", opts.FailTestSQL, "fail check on raw SQL in test files")
	fs.BoolVar(&opts.JSONOutput, "json", opts.JSONOutput, "emit JSON output")
	fs.BoolVar(&opts.UseJev, "jev", opts.UseJev, "run optional TypeSafe Jev semantic triage")
	fs.StringVar(&opts.EnvFile, "env-file", opts.EnvFile, "optional .env file for TYPESAFE_API_KEY")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	opts.SkipDirs = skipDirs
	opts.AllowRawSQL = allowRawSQL
	opts.AllowConstFiles = allowConstFiles
	if fs.NArg() > 0 {
		opts.TargetDir = fs.Arg(0)
	}
	return opts, nil
}

func runCheck(opts config.Options) int {
	res, err := scan.Scan(opts.TargetDir, scan.Options{
		ConfigDir:       opts.ConfigDir,
		ConstantsDir:    opts.ConstantsDir,
		SkipDirs:        opts.SkipDirs,
		AllowRawSQL:     opts.AllowRawSQL,
		AllowConstFiles: opts.AllowConstFiles,
		MaxLOC:          opts.MaxLOC,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "scan failed: %v\n", err)
		return 2
	}
	pairs, err := duplicates.Find(opts.TargetDir, duplicates.Options{
		MinLines:      opts.MinDupLines,
		MinSimilarity: opts.MinSimilarity,
		IncludeTests:  false,
		SkipDirs:      opts.SkipDirs,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "duplicate scan failed: %v\n", err)
		return 2
	}
	clones := duplicates.ExactClones(pairs)
	blocking := res.BlockingFindings(opts.FailTestSQL)
	emit(opts.JSONOutput, report.Bundle{
		Scan:       &res,
		Blocking:   blocking,
		Duplicates: clones,
	})
	if len(blocking) > 0 || len(clones) > 0 {
		return 1
	}
	return 0
}

func runDuplicates(opts config.Options) int {
	pairs, err := duplicates.Find(opts.TargetDir, duplicates.Options{
		MinLines:      opts.MinDupLines,
		MinSimilarity: opts.MinSimilarity,
		IncludeTests:  opts.IncludeTests,
		SkipDirs:      opts.SkipDirs,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "duplicate scan failed: %v\n", err)
		return 2
	}
	bundle := report.Bundle{Duplicates: pairs}
	if opts.UseJev && len(pairs) > 0 {
		client := jev.NewClient(jev.Options{APIKey: config.TypeSafeAPIKey(opts.EnvFile)})
		verdicts, jerr := client.TriageDuplicates(context.Background(), opts.TargetDir, pairs)
		if jerr != nil {
			fmt.Fprintf(os.Stderr, "jev triage failed: %v\n", jerr)
			return 2
		}
		bundle.DuplicateVerdicts = verdicts
	}
	emit(opts.JSONOutput, bundle)
	return 0
}

func runAudit(opts config.Options) int {
	res, err := scan.Scan(opts.TargetDir, scan.Options{
		ConfigDir:       opts.ConfigDir,
		ConstantsDir:    opts.ConstantsDir,
		SkipDirs:        opts.SkipDirs,
		AllowRawSQL:     opts.AllowRawSQL,
		AllowConstFiles: opts.AllowConstFiles,
		MaxLOC:          opts.MaxLOC,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "scan failed: %v\n", err)
		return 2
	}
	pairs, err := duplicates.Find(opts.TargetDir, duplicates.Options{
		MinLines:      opts.MinDupLines,
		MinSimilarity: opts.MinSimilarity,
		IncludeTests:  opts.IncludeTests,
		SkipDirs:      opts.SkipDirs,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "duplicate scan failed: %v\n", err)
		return 2
	}
	bundle := report.Bundle{Scan: &res, Duplicates: pairs}
	if opts.UseJev {
		client := jev.NewClient(jev.Options{APIKey: config.TypeSafeAPIKey(opts.EnvFile)})
		hv, herr := client.TriageHygiene(context.Background(), res)
		if herr != nil {
			fmt.Fprintf(os.Stderr, "jev hygiene triage failed: %v\n", herr)
			return 2
		}
		dv, derr := client.TriageDuplicates(context.Background(), opts.TargetDir, pairs)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "jev duplicate triage failed: %v\n", derr)
			return 2
		}
		bundle.HygieneVerdicts = hv
		bundle.DuplicateVerdicts = dv
	}
	emit(opts.JSONOutput, bundle)
	return 0
}

func emit(asJSON bool, b report.Bundle) {
	if asJSON {
		if err := report.WriteJSON(os.Stdout, b); err != nil {
			fmt.Fprintf(os.Stderr, "write json: %v\n", err)
		}
		return
	}
	report.WriteText(os.Stdout, b)
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "usage: go-hygiene <check|duplicates|audit|version> [flags] [dir]")
}
