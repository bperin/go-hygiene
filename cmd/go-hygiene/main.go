// Command go-hygiene runs zero-dependency Go AST hygiene checks, duplicate-logic
// detection, and optional TypeSafe Jev semantic triage.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/bperin/go-hygiene/internal/archmap"
	"github.com/bperin/go-hygiene/internal/config"
	"github.com/bperin/go-hygiene/internal/deadcode"
	"github.com/bperin/go-hygiene/internal/decisions"
	"github.com/bperin/go-hygiene/internal/duplicates"
	"github.com/bperin/go-hygiene/internal/embed"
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
	case "map":
		return runMap(opts)
	case "decide":
		return runDecide(opts)
	case "deadcode":
		return runDeadcode(opts)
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
	var entryPackages stringSliceFlag
	var allowPrefixes stringSliceFlag
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.StringVar(&opts.ConfigDir, "config-dir", opts.ConfigDir, "directory allowed to read env vars")
	fs.StringVar(&opts.ConstantsDir, "constants-dir", opts.ConstantsDir, "directory allowed to hold shared constants")
	fs.Var(&skipDirs, "skip-dir", "directory name or repo-relative path to skip (repeatable or comma-separated)")
	fs.Var(&allowRawSQL, "allow-raw-sql", "repo-relative file path allowed to contain raw SQL/DDL (repeatable or comma-separated)")
	fs.Var(&allowConstFiles, "allow-const-file", "repo-relative file path allowed to hold constants (repeatable or comma-separated)")
	fs.Var(&entryPackages, "entry", "entry package pattern for deadcode reachability (repeatable or comma-separated)")
	fs.Var(&allowPrefixes, "allow-prefix", "path prefix allowed to contain unreachable functions in deadcode (repeatable or comma-separated)")
	fs.BoolVar(&opts.Fail, "fail", opts.Fail, "fail deadcode command if unreachable functions remain")
	fs.IntVar(&opts.MaxLOC, "max-loc", opts.MaxLOC, "max LOC before oversized_file warning")
	fs.IntVar(&opts.MinDupLines, "min-dup-lines", opts.MinDupLines, "minimum function lines for duplicate scan")
	fs.Float64Var(&opts.MinSimilarity, "min-similarity", opts.MinSimilarity, "minimum Jaccard similarity for overlaps")
	fs.BoolVar(&opts.IncludeTests, "include-tests", opts.IncludeTests, "include *_test.go in duplicate scan")
	fs.BoolVar(&opts.FailTestSQL, "fail-test-sql", opts.FailTestSQL, "fail check on raw SQL in test files")
	fs.BoolVar(&opts.FailSOLID, "fail-solid", opts.FailSOLID, "fail check on structural SOLID violations (concrete_type_switch remains warning)")
	fs.BoolVar(&opts.FailRegex, "fail-regex", opts.FailRegex, "fail check on regexp.MustCompile/Compile calls in production code")
	fs.BoolVar(&opts.JSONOutput, "json", opts.JSONOutput, "emit JSON output")
	fs.BoolVar(&opts.UseDecisions, "decisions", opts.UseDecisions, "run primary Gemini Decisions semantic triage")
	fs.StringVar(&opts.DecisionModel, "decision-model", opts.DecisionModel, "Gemini Decisions model name")
	fs.BoolVar(&opts.Deep, "deep", opts.Deep, "run Batch 2 verbatim-source function audit on hotspot files (decide)")
	fs.IntVar(&opts.MaxQuestions, "max-questions", opts.MaxQuestions, "maximum Batch 1 questions for decide")
	fs.BoolVar(&opts.UseJev, "jev", opts.UseJev, "run optional TypeSafe Jev semantic triage")
	fs.StringVar(&opts.EnvFile, "env-file", opts.EnvFile, "optional .env file for GEMINI_API_KEY / TYPESAFE_API_KEY / EMBED_API_KEY")
	fs.StringVar(&opts.CheckPath, "check", opts.CheckPath, "markdown file to verify against generated map markers")
	fs.IntVar(&opts.MinClusterSize, "min-cluster-size", opts.MinClusterSize, "minimum symbol cluster size for split_candidate anomalies")
	fs.Float64Var(&opts.EnvyRatio, "envy-ratio", opts.EnvyRatio, "cross-package reference ratio threshold for misplaced_file anomalies")
	fs.StringVar(&opts.EmbedURL, "embed-url", opts.EmbedURL, "optional OpenAI-compatible embeddings base URL")
	fs.StringVar(&opts.EmbedModel, "embed-model", opts.EmbedModel, "optional embeddings model name")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	opts.SkipDirs = skipDirs
	opts.AllowRawSQL = allowRawSQL
	opts.AllowConstFiles = allowConstFiles
	opts.EntryPackages = entryPackages
	opts.AllowPrefixes = allowPrefixes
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
	blocking := res.BlockingFindingsWithFlags(opts.FailTestSQL, opts.FailSOLID, opts.FailRegex)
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
	if err := attachDupEmbeddings(opts, pairs); err != nil {
		fmt.Fprintf(os.Stderr, "embeddings failed: %v\n", err)
		return 2
	}
	if opts.UseDecisions && len(pairs) > 0 {
		client := newDecisionsClient(opts)
		verdicts, derr := client.TriageDuplicates(context.Background(), opts.TargetDir, pairs)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "decisions triage failed: %v\n", derr)
			return 2
		}
		bundle.DecisionDuplicates = verdicts
	}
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
	if err := attachDupEmbeddings(opts, pairs); err != nil {
		fmt.Fprintf(os.Stderr, "embeddings failed: %v\n", err)
		return 2
	}
	if opts.UseDecisions && len(pairs) > 0 {
		client := newDecisionsClient(opts)
		dv, derr := client.TriageDuplicates(context.Background(), opts.TargetDir, pairs)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "decisions duplicate triage failed: %v\n", derr)
			return 2
		}
		bundle.DecisionDuplicates = dv
	}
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

func runMap(opts config.Options) int {
	rep, err := archmap.Analyze(opts.TargetDir, archmap.Options{
		SkipDirs:       opts.SkipDirs,
		MinClusterSize: opts.MinClusterSize,
		EnvyRatio:      opts.EnvyRatio,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "map failed: %v\n", err)
		return 2
	}
	if embClient, embErr := newEmbedClient(opts); embErr != nil {
		fmt.Fprintf(os.Stderr, "embeddings init failed: %v\n", embErr)
		return 2
	} else if embClient != nil {
		if aerr := archmap.AttachEmbeddings(context.Background(), embClient, &rep); aerr != nil {
			fmt.Fprintf(os.Stderr, "embeddings failed: %v\n", aerr)
			return 2
		}
	}
	if opts.CheckPath != "" {
		return checkMapFile(opts, rep)
	}
	emit(opts.JSONOutput, report.Bundle{Map: &rep})
	return 0
}

func checkMapFile(opts config.Options, rep archmap.Report) int {
	matched, msg, err := archmap.CheckMarkdown(opts.CheckPath, rep)
	if err != nil {
		fmt.Fprintf(os.Stderr, "map check failed: %v\n", err)
		return 2
	}
	switch {
	case opts.JSONOutput:
		emit(true, report.Bundle{Map: &rep})
	case matched:
		fmt.Fprintln(os.Stdout, msg)
	default:
		fmt.Fprintln(os.Stderr, msg)
	}
	if !matched {
		return 1
	}
	return 0
}

func runDecide(opts config.Options) int {
	client := newDecisionsClient(opts)
	rep, err := client.AuditRepo(context.Background(), opts.TargetDir, decisions.AuditOptions{
		SkipDirs:     opts.SkipDirs,
		MaxQuestions: opts.MaxQuestions,
		Deep:         opts.Deep,
		MinDupLines:  opts.MinDupLines,
		MinSim:       opts.MinSimilarity,
		IncludeTests: opts.IncludeTests,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "decide failed: %v\n", err)
		return 2
	}
	emit(opts.JSONOutput, report.Bundle{Decisions: &rep})
	return 0
}

func newDecisionsClient(opts config.Options) *decisions.Client {
	auth := config.ResolveDecisionsAuth(opts.EnvFile)
	return decisions.NewClient(decisions.Options{
		Model:           opts.DecisionModel,
		Project:         auth.Project,
		Location:        auth.Location,
		CredentialsFile: auth.CredentialsFile,
		AccessToken:     auth.AccessToken,
		APIKey:          auth.APIKey,
	})
}

func newEmbedClient(opts config.Options) (*embed.Client, error) {
	if strings.TrimSpace(opts.EmbedURL) == "" {
		return nil, nil
	}
	return embed.NewClient(embed.Options{
		BaseURL: opts.EmbedURL,
		Model:   opts.EmbedModel,
		APIKey:  config.EmbedAPIKey(opts.EnvFile),
	})
}

func attachDupEmbeddings(opts config.Options, pairs []duplicates.Pair) error {
	if len(pairs) == 0 {
		return nil
	}
	client, err := newEmbedClient(opts)
	if err != nil || client == nil {
		return err
	}
	return duplicates.AttachEmbeddings(context.Background(), opts.TargetDir, client, pairs)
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

func runDeadcode(opts config.Options) int {
	res, err := deadcode.Run(context.Background(), deadcode.Options{
		TargetDir:     opts.TargetDir,
		EntryPackages: opts.EntryPackages,
		AllowPrefixes: opts.AllowPrefixes,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "deadcode failed: %v\n", err)
		return 2
	}
	emit(opts.JSONOutput, report.Bundle{Deadcode: &res})
	if opts.Fail && len(res.Unreachable) > 0 {
		return 1
	}
	return 0
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "usage: go-hygiene <check|duplicates|audit|map|decide|deadcode|version> [flags] [dir]")
}
