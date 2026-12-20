// Package config is the sole owner of environment-variable reads and runtime
// defaults for go-hygiene.
package config

import (
	"bufio"
	"os"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

// Options holds resolved runtime flags for a go-hygiene command.
type Options struct {
	TargetDir       string
	ConfigDir       string
	ConstantsDir    string
	SkipDirs        []string
	AllowRawSQL     []string
	AllowConstFiles []string
	MaxLOC          int
	MinDupLines     int
	MinSimilarity   float64
	IncludeTests    bool
	FailTestSQL     bool
	JSONOutput      bool
	UseJev          bool
	EnvFile         string
}

// Default returns baseline command options derived from package constants.
func Default() Options {
	return Options{
		TargetDir:     ".",
		ConfigDir:     constants.DefaultConfigDir,
		ConstantsDir:  constants.DefaultConstantsDir,
		MaxLOC:        constants.DefaultMaxLOC,
		MinDupLines:   constants.DefaultMinDupLines,
		MinSimilarity: constants.DefaultMinSimilarity,
	}
}

// TypeSafeAPIKey returns TYPESAFE_API_KEY from the process environment, falling
// back to envFile when provided. The key is never logged or persisted.
func TypeSafeAPIKey(envFile string) string {
	if val := strings.TrimSpace(os.Getenv(constants.EnvTypeSafeAPIKey)); val != "" {
		return val
	}
	if envFile == "" {
		return ""
	}
	return readKeyFromEnvFile(envFile, constants.EnvTypeSafeAPIKey)
}

func readKeyFromEnvFile(path, key string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	prefix := key + "="
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || !strings.HasPrefix(line, prefix) {
			continue
		}
		return unquote(strings.TrimSpace(strings.TrimPrefix(line, prefix)))
	}
	return ""
}

func unquote(val string) string {
	if len(val) >= 2 && val[0] == val[len(val)-1] && (val[0] == '"' || val[0] == '\'') {
		return val[1 : len(val)-1]
	}
	return val
}
