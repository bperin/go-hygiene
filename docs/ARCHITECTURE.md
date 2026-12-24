# Architecture

`go-hygiene` is a pure-Go CLI built exclusively with the standard library; semantic triage is opt-in through the Gemini Decisions or TypeSafe Jev HTTP APIs.

## Dependency direction

```
cmd/go-hygiene
   ├── internal/config      ── internal/constants
   ├── internal/constants
   ├── internal/cache
   ├── internal/deadcode
   ├── internal/embed       ── internal/cache, internal/constants
   ├── internal/archmap     ── internal/constants, internal/embed
   ├── internal/scan        ── internal/constants
   ├── internal/duplicates  ── internal/constants, internal/embed
   ├── internal/decisions   ── internal/archmap, internal/cache, internal/constants, internal/duplicates, internal/scan
   ├── internal/jev         ── internal/cache, internal/constants, internal/duplicates, internal/scan
   └── internal/report      ── internal/archmap, internal/deadcode, internal/decisions, internal/duplicates, internal/jev, internal/scan
```

## Package ownership

| Package | Owner |
| --- | --- |
| `cmd/go-hygiene` | Thin CLI composition root: flag parsing, command dispatch (`check`, `duplicates`, `audit`, `map`, `decide`, `deadcode`, `version`), exit codes. |
| `internal/config` | Sole owner of environment-variable reads (`TYPESAFE_API_KEY`, `EMBED_API_KEY`, `OPENAI_API_KEY`) and optional `.env` file loading. |
| `internal/constants` | Shared compile-time rule IDs, skipped directories/suffixes, similarity thresholds, archmap defaults/markers, embedding defaults, and Jev endpoint/model constants. |
| `internal/cache` | Shared SHA-256 disk cache helper (`0o700`/`0o600` perms) used by `internal/jev` and `internal/embed`. |
| `internal/deadcode` | Reachability analyzer executing stdlib/tool `deadcode` with automatic entry normalization, `--allow-prefix` filtering, and grouped package reporting. |
| `internal/embed` | Optional, LLM-agnostic OpenAI-compatible `/v1/embeddings` HTTP client, bounded response reader, SHA-256 cache, cosine similarity, and centroid helpers. |
| `internal/archmap` | Package dependency inventory, intra-package symbol clusters (`split_candidate`), feature envy (`misplaced_file`, excluding adapter subpackage → direct parent refs), thin wrappers (`thin_wrapper`), identifier TF-IDF vectors, optional embedding centroid notes, and deterministic marker-wrapped Markdown output with `--check` drift detection. |
| `internal/scan` | Repository walker and `go/ast` hygiene + warning-first SOLID rule evaluator (`prod`, `test`, `mock`). |
| `internal/duplicates` | Normalized Go AST token-shingle duplicate finder preserving `CALL:` / `TYPE:` / `SEL:` symbols while anonymizing locals (`exact_clone`, `structural_overlap`), plus optional embedding similarity. |
| `internal/decisions` | Primary pure-stdlib Gemini Decisions (`gemini-decision-2`) HTTP client (Vertex AI service-account JWT + Gemini API key + SHA-256 cache), whole-repo Batch 1/Batch 2 (`--deep`) cleanup audit, and duplicate pair triage. |
| `internal/jev` | Optional TypeSafe System One (`/v1/systemone`) HTTP client, batching, SHA-256 temp cache, and truth-table verdicts. |
| `internal/report` | Terminal text, Markdown map, and JSON output formatting. |
