// Package deadcode wraps the Go deadcode reachability tool, parses its output,
// filters allowlisted path prefixes, and groups unreachable functions by package.
package deadcode

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

// Options configures deadcode execution and filtering.
type Options struct {
	TargetDir     string
	EntryPackages []string
	AllowPrefixes []string
	Tags          string
	Test          bool
}

// UnreachableFunc represents a dead/unreachable function identified by deadcode.
type UnreachableFunc struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Name    string `json:"name"`
	Package string `json:"package"`
}

// PackageGroup groups unreachable functions under their containing package.
type PackageGroup struct {
	Package string            `json:"package"`
	Funcs   []UnreachableFunc `json:"funcs"`
}

// Result holds the complete deadcode analysis results.
type Result struct {
	Repo             string            `json:"repo"`
	Entry            []string          `json:"entry"`
	AllowPrefixes    []string          `json:"allow_prefixes,omitempty"`
	Unreachable      []UnreachableFunc `json:"unreachable,omitempty"`
	FilteredOut      int               `json:"filtered_out,omitempty"`
	TotalUnreachable int               `json:"total_unreachable"`
	Packages         []PackageGroup    `json:"packages,omitempty"`
}

// Run executes the deadcode tool against target packages in opts.TargetDir.
func Run(ctx context.Context, opts Options) (Result, error) {
	absRepo, err := filepath.Abs(opts.TargetDir)
	if err != nil {
		return Result{}, fmt.Errorf("deadcode: resolve repo path: %w", err)
	}

	entries := opts.EntryPackages
	if len(entries) == 0 {
		entries = []string{"./cmd/..."}
	}
	var normalizedEntries []string
	for _, e := range entries {
		normalizedEntries = append(normalizedEntries, normalizeEntry(absRepo, e))
	}

	var cmd *exec.Cmd
	if exe, lookErr := exec.LookPath("deadcode"); lookErr == nil {
		args := buildDeadcodeArgs(normalizedEntries, opts)
		cmd = exec.CommandContext(ctx, exe, args...)
	} else {
		goArgs := append([]string{"run", "golang.org/x/tools/cmd/deadcode@latest"}, buildDeadcodeArgs(normalizedEntries, opts)...)
		cmd = exec.CommandContext(ctx, "go", goArgs...)
	}

	cmd.Dir = absRepo
	cmd.Env = os.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	execErr := cmd.Run()
	output := stdout.String()
	errOutput := stderr.String()

	// Parse lines from stdout and stderr combined
	parsed := ParseOutput(output+"\n"+errOutput, absRepo, opts.AllowPrefixes)
	parsed.Repo = absRepo
	parsed.Entry = normalizedEntries

	if execErr != nil && len(parsed.Unreachable) == 0 && parsed.FilteredOut == 0 {
		errMsg := strings.TrimSpace(errOutput)
		if errMsg == "" {
			errMsg = strings.TrimSpace(output)
		}
		if errMsg != "" {
			return parsed, fmt.Errorf("deadcode execution failed: %s", errMsg)
		}
		return parsed, fmt.Errorf("deadcode execution failed: %w", execErr)
	}

	return parsed, nil
}

func buildDeadcodeArgs(entries []string, opts Options) []string {
	var args []string
	if opts.Tags != "" {
		args = append(args, "-tags", opts.Tags)
	}
	if opts.Test {
		args = append(args, "-test")
	}
	args = append(args, entries...)
	return args
}

func normalizeEntry(repo, entry string) string {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return "./..."
	}
	if strings.HasSuffix(entry, "...") {
		return entry
	}
	dirPath := filepath.Join(repo, filepath.FromSlash(entry))
	fi, err := os.Stat(dirPath)
	if err == nil && fi.IsDir() {
		entries, rerr := os.ReadDir(dirPath)
		if rerr == nil {
			hasGo := false
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
					hasGo = true
					break
				}
			}
			if !hasGo {
				if strings.HasSuffix(entry, "/") {
					return entry + "..."
				}
				return entry + "/..."
			}
		}
	}
	return entry
}

// ParseOutput parses raw line-oriented output from the deadcode tool,
// filters out paths matching allowPrefixes, and groups unreachable functions.
func ParseOutput(raw, repoDir string, allowPrefixes []string) Result {
	var cleanPrefixes []string
	for _, p := range allowPrefixes {
		if cp := constants.NormalizeRelPath(p); cp != "" {
			cleanPrefixes = append(cleanPrefixes, cp)
		}
	}

	lines := strings.Split(raw, "\n")
	var unreachable []UnreachableFunc
	filteredOut := 0

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		const marker = "unreachable func:"
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}

		posPart := strings.TrimSpace(line[:idx])
		posPart = strings.TrimSuffix(posPart, ":")
		namePart := strings.TrimSpace(line[idx+len(marker):])

		path, lineNum, colNum := parsePos(posPart)
		if path == "" {
			continue
		}

		// Normalize path relative to repoDir
		if filepath.IsAbs(path) && repoDir != "" {
			if rel, err := filepath.Rel(repoDir, path); err == nil {
				path = rel
			}
		}
		slashPath := filepath.ToSlash(path)
		pkgPath := filepath.ToSlash(filepath.Dir(slashPath))
		if pkgPath == "." {
			pkgPath = filepath.Base(slashPath)
		}

		if isAllowlisted(slashPath, pkgPath, cleanPrefixes) {
			filteredOut++
			continue
		}

		unreachable = append(unreachable, UnreachableFunc{
			Path:    slashPath,
			Line:    lineNum,
			Col:     colNum,
			Name:    namePart,
			Package: pkgPath,
		})
	}

	sort.Slice(unreachable, func(i, j int) bool {
		if unreachable[i].Path != unreachable[j].Path {
			return unreachable[i].Path < unreachable[j].Path
		}
		if unreachable[i].Line != unreachable[j].Line {
			return unreachable[i].Line < unreachable[j].Line
		}
		return unreachable[i].Name < unreachable[j].Name
	})

	pkgMap := make(map[string][]UnreachableFunc)
	for _, fn := range unreachable {
		pkgMap[fn.Package] = append(pkgMap[fn.Package], fn)
	}

	var pkgs []string
	for p := range pkgMap {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)

	var groups []PackageGroup
	for _, p := range pkgs {
		groups = append(groups, PackageGroup{
			Package: p,
			Funcs:   pkgMap[p],
		})
	}

	return Result{
		Repo:             repoDir,
		AllowPrefixes:    cleanPrefixes,
		Unreachable:      unreachable,
		FilteredOut:      filteredOut,
		TotalUnreachable: len(unreachable),
		Packages:         groups,
	}
}

func parsePos(posPart string) (path string, line, col int) {
	lastColon := strings.LastIndex(posPart, ":")
	if lastColon < 0 {
		return posPart, 0, 0
	}
	secondColon := strings.LastIndex(posPart[:lastColon], ":")
	if secondColon < 0 {
		lineVal, _ := strconv.Atoi(posPart[lastColon+1:])
		return posPart[:lastColon], lineVal, 0
	}
	colVal, _ := strconv.Atoi(posPart[lastColon+1:])
	lineVal, _ := strconv.Atoi(posPart[secondColon+1 : lastColon])
	return posPart[:secondColon], lineVal, colVal
}

func isAllowlisted(slashPath, pkgPath string, cleanPrefixes []string) bool {
	for _, prefix := range cleanPrefixes {
		if slashPath == prefix || strings.HasPrefix(slashPath, prefix+"/") || strings.HasPrefix(slashPath, prefix) {
			return true
		}
		if pkgPath == prefix || strings.HasPrefix(pkgPath, prefix+"/") {
			return true
		}
	}
	return false
}
