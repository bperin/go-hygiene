// Package constants owns shared compile-time rule IDs, default thresholds,
// skipped paths, archmap defaults, embedding defaults, and TypeSafe Jev API defaults.
package constants

import (
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultConfigDir           = "internal/config"
	DefaultConstantsDir        = "internal/constants"
	DefaultMaxLOC              = 500
	DefaultMinDupLines         = 8
	DefaultMinSimilarity       = 0.45
	ExactCloneSimilarity       = 0.85
	ShingleSize                = 5
	MinShingles                = 3
	MaxDuplicatePairs          = 50
	DefaultMaxInterfaceMethods = 5
	DefaultMaxStructFields     = 12
	DefaultMaxTypeSwitchArms   = 4

	DefaultMinClusterSize = 2
	DefaultEnvyRatio      = 0.5
	DefaultMinEnvyRefs    = 3
	DefaultMaxMermaidEdge = 40
	DefaultTopTerms       = 5
	MapMarkerStart        = "<!-- go-hygiene:map:start -->"
	MapMarkerEnd          = "<!-- go-hygiene:map:end -->"
	AnomalySplitCandidate = "split_candidate"
	AnomalyMisplacedFile  = "misplaced_file"
	AnomalyThinWrapper    = "thin_wrapper"

	RuleRawSQL              = "raw_sql"
	RuleEnvOutsideConfig    = "env_outside_config"
	RuleHiddenConst         = "hidden_const"
	RuleWiringSetter        = "wiring_setter"
	RuleInitFunc            = "init_func"
	RuleCtxBackground       = "ctx_background"
	RuleSwallowedError      = "swallowed_error"
	RuleMockgen             = "mockgen"
	RuleDDDLayerDir         = "ddd_layer_dir"
	RuleOversizedFile       = "oversized_file"
	RuleTypeAliasShim       = "type_alias_shim"
	RuleFatInterface        = "fat_interface"
	RuleProducerInterface   = "producer_interface"
	RuleFeatureImportsInfra = "feature_imports_infra"
	RuleFatStruct           = "fat_struct"
	RuleConcreteTypeSwitch  = "concrete_type_switch"
	RuleCompiledRegex       = "compiled_regex"
	RuleInlineBinaryFixture = "inline_binary_fixture"

	KindProd = "prod"
	KindTest = "test"
	KindMock = "mock"

	DupExactClone        = "exact_clone"
	DupStructuralOverlap = "structural_overlap"

	JevModel           = "jev-1.14.0"
	JevEndpoint        = "https://api.typesafe.ai/v1/systemone"
	JevMaxRequestBytes = 24000
	JevBatchSize       = 10
	JevMaxDupBatchSize = 12
	JevTimeout         = 30 * time.Second
	JevCacheDirName    = "jev-hygiene-cache"
	JevRefactorMin     = 0.70
	JevKeepMax         = 0.30
	JevExcerptLimit    = 1200

	EmbedPath             = "/v1/embeddings"
	EmbedCacheDirName     = "go-hygiene-embed-cache"
	EmbedTimeout          = 30 * time.Second
	EmbedMaxResponseBytes = 8 * 1024 * 1024
	EmbedExcerptLimit     = 2000
	EmbedErrorSnippetLen  = 300

	DecisionsModel               = "gemini-decision-2"
	DecisionsCacheDirName        = "go-hygiene-decisions-cache"
	DecisionsTimeout             = 120 * time.Second
	DecisionsDefaultMaxQuestions = 1000
	DecisionsMaxPairs            = 120
	DecisionsMaxHotspotFiles     = 18
	DecisionsMaxDeepFunctions    = 220
	DecisionsMaxSourceBytes      = 24000
	DecisionsMaxRequestBytes     = 4 * 1024 * 1024
	DecisionsMaxResponseBytes    = 8 * 1024 * 1024
	DecisionsErrorSnippetLen     = 400
	DecisionsDefaultLocation     = "global"
	DecisionsVertexTokenURL      = "https://oauth2.googleapis.com/token"
	DecisionsVertexScope         = "https://www.googleapis.com/auth/cloud-platform"
	DecisionsGeminiEndpoint      = "https://generativelanguage.googleapis.com/v1beta/decisions"
	DecisionsVertexGlobalHost    = "https://aiplatform.googleapis.com"
	DecisionsBinaryByteThreshold = 4
	DecisionsMinFnLines          = 8
	DecisionsJWTExpirySeconds    = 3600
	DecisionsTokenSkewSeconds    = 60

	EnvTypeSafeAPIKey      = "TYPESAFE_API_KEY"
	EnvEmbedAPIKey         = "EMBED_API_KEY"
	EnvOpenAIAPIKey        = "OPENAI_API_KEY"
	EnvGeminiAPIKey        = "GEMINI_API_KEY"
	EnvGoogleCloudProject  = "GOOGLE_CLOUD_PROJECT"
	EnvGoogleCloudLocation = "GOOGLE_CLOUD_LOCATION"
	EnvGoogleAppCreds      = "GOOGLE_APPLICATION_CREDENTIALS"
	EnvGoogleAccessToken   = "GOOGLE_ACCESS_TOKEN"
)

// SkipDirs lists directory names ignored during repository traversal.
func SkipDirs() map[string]bool {
	return map[string]bool{
		".git":             true,
		"node_modules":     true,
		"vendor":           true,
		".codebase-memory": true,
		"tools":            true,
	}
}

// SkipSuffixes lists generated Go file suffixes excluded from scanning.
func SkipSuffixes() []string {
	return []string{".sql.go", ".pb.go", ".gen.go"}
}

// DDDLayerDirs lists generic DDD layer directory names banned under internal/.
func DDDLayerDirs() map[string]bool {
	return map[string]bool{
		"domain":      true,
		"application": true,
		"repository":  true,
		"usecases":    true,
	}
}

// DBCallMethods lists database/sql and pgx query/exec method names.
func DBCallMethods() map[string]bool {
	return map[string]bool{
		"Query":           true,
		"QueryRow":        true,
		"Exec":            true,
		"QueryContext":    true,
		"QueryRowContext": true,
		"ExecContext":     true,
	}
}

// EnvCallNames lists os package functions restricted to the config directory.
func EnvCallNames() map[string]bool {
	return map[string]bool{
		"Getenv":    true,
		"LookupEnv": true,
		"Environ":   true,
	}
}

// SwallowedMethods lists methods whose returned error should not be discarded.
func SwallowedMethods() map[string]bool {
	return map[string]bool{
		"Close":    true,
		"Rollback": true,
		"Exec":     true,
		"Shutdown": true,
		"Flush":    true,
	}
}

// BlockingRules returns the rules that fail `go-hygiene check` when hit in prod.
func BlockingRules() map[string]bool {
	return map[string]bool{
		RuleRawSQL:           true,
		RuleEnvOutsideConfig: true,
		RuleHiddenConst:      true,
		RuleWiringSetter:     true,
		RuleInitFunc:         true,
		RuleMockgen:          true,
		RuleDDDLayerDir:      true,
		RuleTypeAliasShim:    true,
	}
}

// SOLIDBlockingRules returns the structural SOLID rules promoted to blocking when --fail-solid is set.
// concrete_type_switch remains warning-only even with --fail-solid.
func SOLIDBlockingRules() map[string]bool {
	return map[string]bool{
		RuleFatInterface:        true,
		RuleProducerInterface:   true,
		RuleFeatureImportsInfra: true,
		RuleFatStruct:           true,
	}
}

// AdapterSubpackages lists subpackage names treated as adapters over their direct parent feature package.
func AdapterSubpackages() map[string]bool {
	return map[string]bool{
		"http":     true,
		"postgres": true,
		"gcs":      true,
		"grpc":     true,
		"cli":      true,
		"worker":   true,
	}
}

// DirSkipper matches directory names and repo-relative paths to skip during traversal.
type DirSkipper struct {
	names map[string]bool
	paths map[string]bool
}

// NewDirSkipper merges the built-in skipped directory names with user-supplied entries.
func NewDirSkipper(extra []string) DirSkipper {
	s := DirSkipper{
		names: SkipDirs(),
		paths: map[string]bool{},
	}
	for _, raw := range extra {
		clean := NormalizeRelPath(raw)
		if clean == "" {
			continue
		}
		if strings.Contains(clean, "/") {
			s.paths[clean] = true
		} else {
			s.names[clean] = true
		}
	}
	return s
}

// Skip reports whether a directory with the given repo-relative slash path and base name should be skipped.
func (s DirSkipper) Skip(slashRel, baseName string) bool {
	return s.names[baseName] || s.paths[slashRel]
}

// NormalizeRelPath converts a path to forward slashes and trims leading "./" and outer slashes.
func NormalizeRelPath(p string) string {
	clean := strings.TrimSpace(p)
	clean = filepath.ToSlash(clean)
	clean = strings.TrimPrefix(clean, "./")
	clean = strings.Trim(clean, "/")
	return clean
}
