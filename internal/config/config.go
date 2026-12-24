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
	FailSOLID       bool
	FailRegex       bool
	JSONOutput      bool
	UseJev          bool
	UseDecisions    bool
	DecisionModel   string
	Deep            bool
	MaxQuestions    int
	EnvFile         string
	CheckPath       string
	MinClusterSize  int
	EnvyRatio       float64
	EmbedURL        string
	EmbedModel      string
	EntryPackages   []string
	AllowPrefixes   []string
	Fail            bool
}

// Default returns baseline command options derived from package constants.
func Default() Options {
	return Options{
		TargetDir:      ".",
		ConfigDir:      constants.DefaultConfigDir,
		ConstantsDir:   constants.DefaultConstantsDir,
		MaxLOC:         constants.DefaultMaxLOC,
		MinDupLines:    constants.DefaultMinDupLines,
		MinSimilarity:  constants.DefaultMinSimilarity,
		MinClusterSize: constants.DefaultMinClusterSize,
		EnvyRatio:      constants.DefaultEnvyRatio,
		DecisionModel:  constants.DecisionsModel,
		MaxQuestions:   constants.DecisionsDefaultMaxQuestions,
	}
}

// Environ returns the current process environment for child commands.
func Environ() []string {
	return os.Environ()
}

// TypeSafeAPIKey returns TYPESAFE_API_KEY from the process environment, falling
// back to envFile when provided. The key is never logged or persisted.
func TypeSafeAPIKey(envFile string) string {
	return readEnvOrFile(envFile, constants.EnvTypeSafeAPIKey)
}

// EmbedAPIKey returns EMBED_API_KEY (falling back to OPENAI_API_KEY) from the
// process environment or envFile. The key is never logged or persisted.
func EmbedAPIKey(envFile string) string {
	if val := readEnvOrFile(envFile, constants.EnvEmbedAPIKey); val != "" {
		return val
	}
	return readEnvOrFile(envFile, constants.EnvOpenAIAPIKey)
}

// DecisionsAuth holds credential inputs resolved from environment or --env-file.
// Secrets are never logged, printed, or persisted to disk.
type DecisionsAuth struct {
	Project         string
	Location        string
	CredentialsFile string
	AccessToken     string
	APIKey          string
}

// ResolveDecisionsAuth reads Vertex AI and Gemini Developer API credentials from
// process environment variables, falling back to envFile when provided.
func ResolveDecisionsAuth(envFile string) DecisionsAuth {
	loc := readEnvOrFile(envFile, constants.EnvGoogleCloudLocation)
	if loc == "" {
		loc = constants.DecisionsDefaultLocation
	}
	return DecisionsAuth{
		Project:         readEnvOrFile(envFile, constants.EnvGoogleCloudProject),
		Location:        loc,
		CredentialsFile: readEnvOrFile(envFile, constants.EnvGoogleAppCreds),
		AccessToken:     readEnvOrFile(envFile, constants.EnvGoogleAccessToken),
		APIKey:          readEnvOrFile(envFile, constants.EnvGeminiAPIKey),
	}
}

func readEnvOrFile(envFile, key string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	if envFile == "" {
		return ""
	}
	return readKeyFromEnvFile(envFile, key)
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
