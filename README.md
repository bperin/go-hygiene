# go-hygiene

[![CI](https://github.com/bperin/go-hygiene/actions/workflows/ci.yml/badge.svg)](https://github.com/bperin/go-hygiene/actions/workflows/ci.yml)
[![GitHub Release](https://img.shields.io/github/v/release/bperin/go-hygiene?sort=semver)](https://github.com/bperin/go-hygiene/releases)
[![Go Report Card](https://goreportcard.com/badge/github.com/bperin/go-hygiene)](https://goreportcard.com/report/github.com/bperin/go-hygiene)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go AST hygiene and duplicate-logic gate with optional Gemini Decisions semantic triage and [TypeSafe Jev](https://docs.typesafe.ai) compatibility.

- **Pure Go stdlib** — the analyzer and CLI use only the standard library, need no Python, and ship as a single static binary; semantic triage is opt-in and calls an external model API.
- **No baseline ratchet files** — enforces clean Go architectural invariants directly.
- **AST-accurate** — uses `go/parser` and `go/ast`, not brittle regexes (no `r.URL.Query()` false positives, distinguishes typed enums from magic constants, distinguishes domain `Set*(ctx, ...)` methods from DI wiring setters).
- **Optional Gemini Decisions triage** — stays offline by default; pass `--decisions` or run `decide` with `GEMINI_API_KEY` (or Vertex AI credentials) for bounded, cached typed-question triage.
- **Optional Jev triage** — pass `--jev` when you want bounded, cached typed semantic triage via TypeSafe System One (`/v1/systemone`).

## Install

### As a pinned Go tool (recommended for Go 1.24+ repos)

```sh
go get -tool github.com/bperin/go-hygiene/cmd/go-hygiene@latest
```

Then run in any Makefile or CI job:

```makefile
hygiene:
	go tool go-hygiene check .
```

### Standalone install

```sh
go install github.com/bperin/go-hygiene/cmd/go-hygiene@latest
```

### Prebuilt release binaries

Download archives for `darwin/{arm64,amd64}`, `linux/{amd64,arm64}`, and `windows/amd64` with `checksums.txt` from [GitHub Releases](https://github.com/bperin/go-hygiene/releases).

## Commands

| Command | Network | Purpose |
| --- | --- | --- |
| `go-hygiene check [flags] [dir]` | None | Fast CI gate. Fails (exit `1`) on blocking production violations and exact AST clones. |
| `go-hygiene duplicates [flags] [dir]` | Optional (`--decisions`, `--jev`, `--embed-url`) | Finds cross-file AST clones (`exact_clone`) and structural overlaps (`structural_overlap`). |
| `go-hygiene audit [flags] [dir]` | Optional (`--decisions`, `--jev`, `--embed-url`) | Runs full hygiene scan + duplicate finder + optional Gemini Decisions (`--decisions`) or Jev (`--jev`) triage and embedding similarity. |
| `go-hygiene decide [flags] [dir]` | Gemini Decisions | Runs a whole-repo cleanup audit against `gemini-decision-2` (Batch 1: packages, files, overlapping pairs; `--deep` adds Batch 2 verbatim hotspot functions). |
| `go-hygiene map [flags] [dir]` | Optional (`--embed-url`) | Emits deterministic architecture map Markdown (package table, Mermaid import graph when <= 40 edges, cohesion/envy/wrapper anomalies, TF-IDF terms). Use `--check <md>` to verify marker-wrapped output in CI (exit `1` on drift or missing markers). |
| `go-hygiene version` | None | Prints version, commit, and build date. |

### Common flags

- `--config-dir internal/config` — directory allowed to read environment variables and declare runtime config.
- `--constants-dir internal/constants` — directory allowed to declare shared compile-time constants.
- `--skip-dir <dir>` — directory name or repo-relative path to skip during scan and duplicate detection (repeatable or comma-separated).
- `--allow-raw-sql <relpath>` — repo-relative file path allowed to contain raw SQL/DDL (repeatable or comma-separated).
- `--allow-const-file <relpath>` — repo-relative file path allowed to hold constants (repeatable or comma-separated).
- `--max-loc 500` — threshold for `oversized_file` warnings.
- `--min-dup-lines 8` — minimum function body lines for duplicate detection.
- `--min-similarity 0.45` — Jaccard similarity threshold for `structural_overlap`.
- `--include-tests` — include `*_test.go` in duplicate scanning.
- `--fail-test-sql` — fail `check` on raw SQL inside test files as well as production code.
- `--fail-solid` — fail `check` on structural SOLID violations (`fat_interface`, `producer_interface`, `feature_imports_infra`, `fat_struct`). `concrete_type_switch` stays warning-only.
- `--fail-regex` — fail `check` on `regexp.MustCompile` / `regexp.Compile` calls in production code.
- `--decisions` — run primary Gemini Decisions (`gemini-decision-2`) semantic triage on `audit` and `duplicates`.
- `--decision-model <model>` — override the Gemini Decisions model (default `gemini-decision-2`).
- `--deep` — run Batch 2 verbatim-source function audit on top hotspot files in `decide`.
- `--max-questions <n>` — maximum Batch 1 questions for `decide` (default `1000`).
- `--json` — emit machine-readable JSON.
- `--check <md>` — verify `<!-- go-hygiene:map:start -->` ... `<!-- go-hygiene:map:end -->` in `<md>` matches generated `map` output verbatim.
- `--min-cluster-size 2` — minimum disconnected symbol cluster size for `split_candidate` anomalies in `map`.
- `--envy-ratio 0.5` — cross-package internal reference ratio threshold (minimum 3 refs) for `misplaced_file` anomalies in `map`.
- `--embed-url <url>` — optional OpenAI-compatible `/v1/embeddings` base URL for LLM-agnostic similarity / centroid notes on `map`, `duplicates`, and `audit`. Zero network calls when unset.
- `--embed-model <model>` — optional model name passed to `--embed-url` (omitted when empty).
- `--jev` — run optional TypeSafe Jev semantic triage (requires `TYPESAFE_API_KEY` or `--env-file`).
- `--env-file <path>` — read `GEMINI_API_KEY` / `GOOGLE_CLOUD_PROJECT` / `GOOGLE_CLOUD_LOCATION` / `GOOGLE_APPLICATION_CREDENTIALS` / `GOOGLE_ACCESS_TOKEN` / `TYPESAFE_API_KEY` / `EMBED_API_KEY` / `OPENAI_API_KEY` from a `.env` file if unset in the environment. Never printed or cached.

## AST Rules

| Rule | Blocking in `check` | What it catches |
| --- | --- | --- |
| `raw_sql` | Prod only (`--fail-test-sql` for tests) | DB `.Query`/`.QueryRow`/`.Exec` calls (excluding `.URL.Query()`, `os/exec`, and PostgreSQL `LISTEN ` / `UNLISTEN ` session commands) and SQL string literals outside `sqlc/`, generated files, `integrationtest/` packages, and `--allow-raw-sql` paths. |
| `env_outside_config` | Yes | `os.Getenv`, `os.LookupEnv`, `os.Environ` in non-test files outside `--config-dir`. |
| `hidden_const` | Yes | Non-enum `const` declarations and top-level hardcoded literal `var` declarations (`*ast.BasicLit` initializers; `errors.New`, `regexp.MustCompile`, calls, and composite literals are allowed) outside `--config-dir`, `--constants-dir`, and `--allow-const-file` paths. Typed domain enums (`type Role string; const Admin Role = "admin"`) are allowed. |
| `type_alias_shim` | Yes | Type alias declarations (`type Foo = bar.Foo`, `type chunkSize = int`) in non-test code. Use the target type directly or a defined type. |
| `wiring_setter` | Yes | Receiver `Set*` methods without `context.Context` that assign a parameter onto a receiver field (constructor DI instead). |
| `init_func` | Yes | `func init()` in non-test files. |
| `mockgen` | Yes | `//go:generate ... mockgen` directives and generated mock files (`mocks_*_test.go` or `Code generated by MockGen`). |
| `ddd_layer_dir` | Yes | Generic `domain/`, `application/`, `repository/`, or `usecases/` directories under `internal/`. |
| `ctx_background` | Warning | `context.Background()` / `context.TODO()` in non-test files outside `cmd/` and root `main.go`. |
| `swallowed_error` | Warning | `_ = x.Close/Rollback/Exec/Shutdown/Flush(...)` in non-test files. |
| `oversized_file` | Warning | Non-generated files exceeding `--max-loc` lines. |
| `fat_interface` (`I`) | Warning (`--fail-solid` to block) | Exported interfaces with `> 5` explicit methods (embedded interfaces excluded). |
| `producer_interface` (`D`) | Warning (`--fail-solid` to block) | `New` / `New*` constructors returning an interface declared in the same package (directly or as first result before `error`). |
| `feature_imports_infra` (`D`) | Warning (`--fail-solid` to block) | Non-composition packages outside `cmd/`, `internal/api`, `internal/infra`, and `internal/config` importing `<module>/internal/infra` or `<module>/internal/infra/*` directly. Skipped when `go.mod` is unreadable. |
| `fat_struct` (`S`) | Warning (`--fail-solid` to block) | Struct types with `> 12` fields. |
| `concrete_type_switch` (`O`) | Warning (always advisory) | Type switches with `>= 4` concrete arms (pure `go/ast` node switches skipped). Remains warning-only even with `--fail-solid`. |
| `compiled_regex` | Warning (`--fail-regex` to block) | `regexp.MustCompile` / `regexp.Compile` calls. |
| `inline_binary_fixture` | Warning (always advisory) | `[]byte{...}` literals with `>= 4` integer/hex elements, `\x89PNG` strings, or inline PDF `xref`/`endobj`/`startxref` builders in `*_test.go` (suggests `testdata/` + `//go:embed`). |

> **Note on `L` (Liskov Substitution Principle):** Static AST analysis cannot prove behavioral substitutability (preconditions, postconditions, invariants, or error semantics across implementations). `go-hygiene` therefore covers structural `S`, `I`, and `D` checks plus advisory `O` signals only; verify `L` with contract/interface tests and code review.

Exact cross-file AST clones (`similarity >= 0.85`) in production code also block `go-hygiene check`. Duplicate normalization preserves `CALL:<name>`, `TYPE:<name>`, and `SEL:<name>` symbols while anonymizing local variable names as `ID`, keeping short cloned helpers accurate even at `--min-dup-lines 4` without flooding `structural_overlap` on HTTP handler boilerplate.

## Architecture Map (`go-hygiene map`)

```sh
go-hygiene map .
go-hygiene map --check docs/ARCHITECTURE.md .
go-hygiene map --json --min-cluster-size 2 --envy-ratio 0.5 .
```

- Parses `go.mod` and non-test, non-generated `.go` files (reusing built-in skip rules and `--skip-dir`).
- Reports package inventory (files, prod LOC, exported types/funcs, internal imports, fan-in/fan-out) and pure-Go camelCase/snake_case identifier TF-IDF top terms.
- Flags `split_candidate` (disconnected intra-package symbol clusters >= `--min-cluster-size`), `misplaced_file` (cross-package envy ratio > `--envy-ratio` with >= 3 internal refs; adapter subpackages `<parent>/{http,postgres,gcs,grpc,cli,worker}` referencing their direct `<parent>` feature package are excluded as expected boundary refs), and `thin_wrapper` (files/packages that only forward calls to one internal package).
- Renders deterministic Markdown wrapped in `<!-- go-hygiene:map:start -->` ... `<!-- go-hygiene:map:end -->`, including a Mermaid `flowchart LR` graph when directed edges `<= 40`.

## Optional Embeddings (`--embed-url`)

Any OpenAI-compatible `/v1/embeddings` server (local Ollama/vLLM/llama.cpp or hosted) can be passed via `--embed-url` (and optional `--embed-model`, `EMBED_API_KEY` / `OPENAI_API_KEY` via env or `--env-file`). Responses are SHA-256 cached in the OS temp directory (`go-hygiene-embed-cache`). No network calls occur when `--embed-url` is unset.

## GitHub Actions Snippet

```yaml
- name: Go hygiene gate
  run: go tool go-hygiene check .
```

## Gemini Decisions Semantic Triage

```sh
GEMINI_API_KEY=... go-hygiene decide --deep .
```

- `decide` builds a compact AST snapshot and asks `gemini-decision-2` generic typed questions about packages, files, overlapping pairs, and (with `--deep`) hotspot functions; pass `--decision-model` to select another Decisions model.
- Auth uses Vertex AI when `GOOGLE_CLOUD_PROJECT` plus `GOOGLE_APPLICATION_CREDENTIALS` or `GOOGLE_ACCESS_TOKEN` are set, otherwise the Gemini Developer API with `GEMINI_API_KEY`; `--env-file` can supply either.
- Responses are SHA-256 cached in the OS temp directory (`go-hygiene-decisions-cache`). No Decisions network calls occur unless `--decisions` or `decide` is used.
- Never prints, logs, or caches `GEMINI_API_KEY` or other credentials.

## Optional Jev Semantic Triage

```sh
TYPESAFE_API_KEY=... go-hygiene audit --jev .
```

- Batches requests to stay within `24,000` bytes per call.
- Caches responses by SHA-256 request hash in the OS temp directory (`jev-hygiene-cache`).
- Hygiene triage returns `sql_class` (`prod_inline_sql`, `test_fixture_sql`, `schema_constraint_test`, `not_sql`) and `needs_cleanup` (`refactor` >= `0.70`, `keep` <= `0.30`, `review` between).
- Duplicate triage returns `same_behavior`, `partial_overlap`, `distinct_boundary`, or `insufficient_evidence`.
- Never prints, logs, or caches `TYPESAFE_API_KEY`.

## Architecture

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## License

[MIT](LICENSE) © 2026 Brian Perin
