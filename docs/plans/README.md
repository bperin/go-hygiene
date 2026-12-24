# `go-hygiene` plan index

Lightweight plan queue for `github.com/bperin/go-hygiene`. Individual plan files own scope, decisions, and receipts.

| Plan | Status | Needs | Next proof |
| --- | --- | --- | --- |
| [PLAN-001](PLAN-001-v0.5.0-archmap-and-solid.md) | **`T01` [x]** (`feat/v0.5.0@1a991ef`, `verifier-2` PASS `#201`); **`T01b` [ ] in progress** (`hyg-t01b`); **`T02` [ ] pending** | `T01b` review + Brian approval to merge/tag/push `v0.5.0` | `T01b` tests/`make fmt check build` PASS, merge/tag/push `v0.5.0`, GitHub Actions `release.yml` green. |
| [PLAN-002](PLAN-002-gemini-decisions-primary.md) | **Completed (2026-12-24)** — released `v0.6.0` | `v0.5.0@6047e55` | Stdlib-only `internal/decisions` (`gemini-decision-2` primary, `--jev` preserved), `compiled_regex` + `inline_binary_fixture` AST rules, `make check` green, live `decide --deep` on `trust`. |
