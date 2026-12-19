# Architecture

`go-hygiene` is a zero-dependency Go CLI built exclusively with the standard library.

## Dependency direction

```
cmd/go-hygiene
   ├── internal/config
   ├── internal/constants
   ├── internal/scan        ── internal/constants
   ├── internal/duplicates  ── internal/constants
   ├── internal/jev         ── internal/constants, internal/scan, internal/duplicates
   └── internal/report      ── internal/scan, internal/duplicates, internal/jev
```

## Package ownership

| Package | Owner |
| --- | --- |
| `cmd/go-hygiene` | Thin CLI composition root: flag parsing, command dispatch (`check`, `duplicates`, `audit`, `version`), exit codes. |
| `internal/config` | Sole owner of environment-variable reads (`TYPESAFE_API_KEY`) and optional `.env` file loading. |
| `internal/constants` | Shared compile-time rule IDs, skipped directories/suffixes, similarity thresholds, and Jev endpoint/model constants. |
| `internal/scan` | Repository walker and `go/ast` hygiene rule evaluator (`prod`, `test`, `mock`). |
| `internal/duplicates` | Normalized Go AST token-shingle duplicate finder (`exact_clone`, `structural_overlap`). |
| `internal/jev` | Optional TypeSafe System One (`/v1/systemone`) HTTP client, batching, SHA-256 temp cache, and truth-table verdicts. |
| `internal/report` | Terminal table and JSON output formatting. |
