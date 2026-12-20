# PLAN-001: `go-hygiene v0.5.0` AST architecture map, cache, duplicates precision, and pure-AST SOLID rules

**Version:** 1 · **Target:** `feat/v0.5.0` → `main` tag `v0.5.0` (`github.com/bperin/go-hygiene@v0.5.0`) · **Authority:** `T01` completed (`feat/v0.5.0@1a991ef`, `verifier-2` PASS `#201`); `T01b` is **in progress** (`hyg-t01b`); `T02` (merge/tag/push `v0.5.0` + wait for `release.yml`) is pending `T01b` review and approval.

**Outcome:** A zero-dependency, LLM-agnostic `go-hygiene v0.5.0` ships a content-addressed AST manifest powering `map --write/--check docs/ARCHITECTURE.md`, IDF-weighted `duplicates --min-dup-lines 4`, optional SHA-256-cached `/v1/embeddings` triage, adapter→parent `misplaced_file` refinement, and warning-first pure-AST SOLID checks (`--fail-solid` opt-in).

**Plan index:** [README.md](README.md). Downstream consumer rollout lives in `strataproof/strata-backend/docs/plans/PLAN-190-go-hygiene-v05-map-and-static-docs.md`.

## Decisions

- **Gap & owners:** `go-hygiene v0.4.0` (`1d067aa`) enforces oversized-file, `raw_sql`, `type_alias_shim`, and literal `var` checks, but lacked a deterministic AST architecture map generator (`--check`), IDF-weighted call/type duplicate scoring, a shared content-addressed cache for optional embedding triage, and pure-AST structural SOLID checks.
- **Architecture & invariants:**
  - Pure stdlib / zero external dependencies (`go.mod` stays at 0 `require` lines).
  - Content-addressed `internal/cache` keys on normalized AST body + sorted call targets + referenced type identifiers + model ID so formatting/comment edits hit cache cleanly while real field/call changes bust it.
  - `internal/embed` is strictly opt-in via `--embed-url` (`/v1/embeddings`), never a hard CI gate, and fails explicitly/degraded when unreachable rather than emitting silent zero-overlap.
  - Adapter→parent subpackages (`<parent>/{http,postgres,gcs,grpc,cli,worker}`) referencing their direct `<parent>` feature package are expected boundary references, not `misplaced_file` envy.
  - Pure-AST SOLID rules are warning-first with opt-in `--fail-solid` so existing repos triage before blocking. Pure Go AST cannot prove behavioral substitutability (`L`), so scope is structural `S`/`I`/`D` plus advisory `O`.
  - Release publishes via GitHub Actions `.github/workflows/release.yml` on tag `v0.5.0`.
- **Net shape delta:**
  - `T01`: `+4` internal packages/updates (`internal/cache`, `internal/archmap`, `internal/embed`, `internal/duplicates` IDF helper), 20 files, `+2423/-55` LOC, `0` external deps.
  - `T01b`: `+1` file (`internal/scan/solid.go` + test), `0` new packages, `0` new deps.
- **Planning receipt:** Referenced from `strata-backend/docs/plans/PLAN-190-go-hygiene-v05-map-and-static-docs.md` (`p189-adhd-helium`, single-worker planning adaptation):
```text
ADHD receipt: worker=p189-adhd-helium | mode=single-worker planning adaptation (gen-before-critic)
Frames: inversion, competitor trying to break it, 3am on-call, logistics (code/design) + ant colony (wild)
Shortlist: ★I4 AST-normalized cache key (8.65), L2 shared content-addressed AST manifest (8.25), A1 IDF-weighted duplicate call/type scoring (8.25); runners-up O2 (8.05), L3/L4 (7.95)
Traps: god-fixture pkg for 874 raw_sql test sites; blind _test.go/handler silencing; hard CI dependency on --embed-url; over-splitting/merging intentional boundary DTOs
Recommendation: Keep PLAN-189 narrow (8 DDL directives + L3 DTO verdict table + package-local high-churn helpers only); ship PLAN-190 with I4 cache key, L2 single manifest, A1 shared TF-IDF, optional cached --embed-url
Decision: accepted by coordinator — Stage 1 Wave 1 landed; Stage 2 v0.5.0 in flight into PLAN-189/PLAN-190 (existing Stage 1 Wave 1 + kept-distinct 4-line clones preserved as constraints)
```

## Work

- [x] **T01 — Build zero-dep, LLM-agnostic `go-hygiene v0.5.0` core.** Owner: `p190-hygiene-v05` (`feat/v0.5.0@1a991ef`, not pushed/tagged), `verifier-2` PASS (`#201`).
  - `internal/cache`: shared SHA-256 disk cache (`Hash`, `Read`, `Write`, `0o700`/`0o600`), reused by `internal/jev/client.go` and `internal/embed/client.go`.
  - `internal/archmap`: AST package map generator (`split_candidate`, `misplaced_file`, `thin_wrapper`, pure-Go camelCase/snake_case TF-IDF + cosine, optional embedding centroid notes) + `map --check` validating `<!-- go-hygiene:map:start/end -->` marker block.
  - `internal/duplicates`: call/type/selector-weighted similarity (`combinedSimilarity`, generic `jaccard[T comparable]`), cutting `strata-backend` duplicate noise from `50` → `6` while retaining 4-line exact clones at `--min-dup-lines 4`.
  - `internal/embed`: optional `/v1/embeddings` client (zero network when `--embed-url` is unset, `io.LimitReader`, SHA-256 cache).
  - Verified: `go mod tidy -diff` (0 `require` lines), `make fmt check build` EXIT 0 (`go vet`, `golangci-lint` 0 issues, `go test -race -count=1 ./...` 7/7 packages, `self-check` 0 blocking / 0 `oversized_file` / 0 exact clones).
- [x] **T01b — Adapter→parent `misplaced_file` refinement and warning-first pure-AST SOLID rules.** Owner: `hyg-t01b` (`feat/v0.5.0@3354957`, 13 files, `+887/-46` LOC), `hyg-verify` PASS (`#214`).
  - **Fix `misplaced_file` false positives:** in `detectFileEnvy` (`internal/archmap/anomalies.go`), treat an adapter subpackage (`<parent>/{http,postgres,gcs,grpc,cli,worker}`) referencing its direct `<parent>` feature package as an expected boundary ref (not envy), leaving genuine cross-feature envy surfaced cleanly.
  - **Add pure-AST SOLID checks (warning-first, opt-in `--fail-solid`):**
    - `I` — **`fat_interface`**: exported interface with `> 5` methods (`DefaultMaxInterfaceMethods = 5`).
    - `D` — **`producer_interface`**: `New*` constructor returns an interface declared in the same package (accept interfaces, return concrete structs).
    - `D` — **`feature_imports_infra`**: non-composition package outside `cmd/`, `internal/api`, `internal/infra`, `internal/config` importing `internal/infra/*` directly.
    - `S` — **`fat_struct`**: struct with `> 12` fields or disjoint method clusters (complements `archmap`'s package-level `split_candidate`).
    - `O` — **`concrete_type_switch`** *(warning only)*: type-switch with `>= 4` concrete arms outside decoders/AST visitors (notes AST limits for `O`/`L`).
  - Document `L` (Liskov) honestly: pure Go AST cannot prove behavioral substitutability, so `go-hygiene` checks structural `S`/`I`/`D` (+ advisory `O`), not semantic `L`.
  - **Done when:** synthetic unit tests cover adapter→parent suppression vs cross-feature envy + every SOLID rule, `make fmt check build` exits `0` (`0` lint issues, `0` `require` lines), and independent review returns `PASS`.
- [ ] **T02 — Merge, tag, push `v0.5.0`, and wait for GitHub Actions `release.yml`.** Needs `T01b` `PASS` and explicit approval to merge/tag/push.
  - Merge `feat/v0.5.0` to `main`, create annotated tag `v0.5.0`, push `main` and `v0.5.0`.
  - Wait for `.github/workflows/release.yml` to succeed and verify published module availability for `github.com/bperin/go-hygiene@v0.5.0`.
  - Unblocks downstream `go.mod` tool pinning in `strata-backend` (`PLAN-190` `T03`) and `pdf-worker`.

## Execution record

- **T01 (`#199`, `verifier-2` PASS `#201`):** `feat/v0.5.0@1a991ef` (20 files, `+2423/-55` LOC, zero `require` lines in `go.mod`, not pushed or tagged). Preview run against `strata-backend@bef7dd9b`: `map` scanned 63 packages / 283 prod files / 47,099 prod LOC (36 anomalies: 20 `misplaced_file`, 16 `split_candidate`); `duplicates --min-dup-lines 4` dropped from 50 → 6 findings.
- **T01b (`#212`, `hyg-verify` PASS `#214`):** `feat/v0.5.0@3354957` (13 files, `+887/-46` LOC, zero `require` lines in `go.mod`, `make fmt check build` EXIT 0, `self-check` 0 blocking).
- **T02:** Releasing `v0.5.0` to `origin` now (`main` + tag `v0.5.0`).

*2026-12-20 — Version 1 created in `go-hygiene` as the canonical owner of `v0.5.0` implementation and release (split out from `strata-backend/docs/plans/PLAN-190-go-hygiene-v05-map-and-static-docs.md`).*
