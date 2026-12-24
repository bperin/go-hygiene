# PLAN-002 — Gemini Decisions (`gemini-decision-2`) Primary Semantic Path & Missing AST Rules

- **Status:** Completed 2026-12-24 — released as `v0.6.0`
- **Repository:** `/Users/brian/code/go-hygiene` (branch `main`, base `6047e55` / `v0.5.0`)
- **Version:** 1
- **Constraint:** Keep `go-hygiene` **zero third-party dependencies** (pure Go stdlib only, `go.mod` unchanged with 0 `require`s). Keep `internal/jev` and `--jev` intact as an alternate backend; make Gemini Decisions (`--decisions` and `go-hygiene decide`) the **primary** semantic path.

## Outcome
Run a single-command, zero-Python whole-repo cleanup audit directly from `go-hygiene`:
1. **`go-hygiene decide [flags] [dir]`** — builds the compact AST package/file map + top AST-overlapping file pairs in Go, sends up to `1,000` parallel typed questions (`choice`, `score`, `noul`) to **`gemini-decision-2`** in one prefill pass (SHA-256 cached via existing `internal/cache`), and optionally runs a second verbatim-source function-level pass on the top hotspot files (`--deep`), emitting ranked Markdown or `--json`.
2. **Primary semantic flag `--decisions`** on `audit` and `duplicates` (with `--jev` preserved unchanged for TypeSafe System One compatibility).
3. **Two new warning-first AST rules in `internal/scan/`:**
   - `compiled_regex`: flags `regexp.MustCompile` / `regexp.Compile` calls (`--fail-regex` to block).
   - `inline_binary_fixture`: flags `[]byte{...}` magic-byte/hex arrays (`>= 4` literals) and inline PDF `xref`/`endobj`/`startxref` builders in `*_test.go` (suggests `testdata/` + `//go:embed`).

## Auth & Transport (Pure Go stdlib, Zero External Deps)
- Reuse existing `internal/cache` (SHA-256 keyed cache under OS temp dir `go-hygiene-decisions-cache`) and `internal/config`.
- **No `google.golang.org/genai` import.** Call the Decisions REST API directly via `net/http`:
  - **Vertex AI mode** (primary when `GOOGLE_CLOUD_PROJECT` is set + `GOOGLE_APPLICATION_CREDENTIALS` points to a service-account JSON key, or `GOOGLE_ACCESS_TOKEN` is set):
    - Sign a short-lived RS256 JWT (`crypto/rsa`, `crypto/x509`, `encoding/pem`, `crypto/sha256`) and exchange at `token_uri` (`https://oauth2.googleapis.com/token`) for an OAuth bearer token (cached in memory for the run; never printed or written to disk).
    - `POST https://aiplatform.googleapis.com/v1beta1/projects/{project}/locations/{location}/decisions` (`location` defaults to `global`).
  - **Gemini Developer API mode** (when `GEMINI_API_KEY` is set via env or `--env-file`):
    - `POST https://generativelanguage.googleapis.com/v1beta/decisions` with `x-goog-api-key`.
  - Default model: `gemini-decision-2` (overridable via `--decision-model`).

## Tasks
| Key | Scope | Owned Paths | Done When |
|---|---|---|---|
| `002-T01` | Add `internal/decisions` (`client.go`, `repo_audit.go`, `client_test.go`) | `internal/decisions/**` | Pure stdlib HTTP client (Vertex SA JWT + Gemini API key + SHA-256 cache), whole-repo snapshot builder, Batch 1 (packages + files + AST-overlapping pairs) and Batch 2 (`--deep` verbatim hotspot functions), unit tests with `httptest.Server` pass. |
| `002-T02` | Add `compiled_regex` and `inline_binary_fixture` warning-first AST rules | `internal/scan/**`, `internal/config/**` | Both rules detected accurately on test fixtures without breaking existing rules; `--fail-regex` flag wired. |
| `002-T03` | Wire `decide` command and `--decisions` flag on `audit`/`duplicates` (keeping `--jev` intact) | `cmd/go-hygiene/**`, `internal/report/**` | `go test ./...`, `go vet ./...`, and `go build ./cmd/go-hygiene` exit `0`; `go.mod` stays zero-dependency; `README.md` documents `decide` and `--decisions`. |

## Net Shape Delta
- `+1` package (`internal/decisions`, pure stdlib, zero external deps)
- `0` deleted packages (`internal/jev` preserved per Brian's explicit instruction)
- `+2` AST rules in `internal/scan`
- `go.mod` dependencies: **0 → 0**

## Verification
```sh
cd /Users/brian/code/go-hygiene
/opt/homebrew/bin/go test ./...
/opt/homebrew/bin/go vet ./...
/opt/homebrew/bin/go build ./cmd/go-hygiene
```
And live smoke test against `/Users/brian/code/strataproof/strata-backend` via the sanctioned `app-runtime` SDK wrapper (zero Python scripts):
```sh
cd /Users/brian/code/strataproof/strata-backend
"${CLOUD_WORKSPACES_ROOT}/clean-cloud-projects.sh" sdk strataproof -- /Users/brian/code/go-hygiene/go-hygiene decide --deep --json . > /tmp/go-hygiene-decisions.json
```

## Receipt (2026-12-24)

- `make check` (`vet`, `golangci-lint`, `go test -race`, self-check) exit 0; `go build ./...` exit 0.
- Live Gemini Decisions run on `/Users/brian/code/trust`: `decide --deep --json` exit 0, `gemini-decision-2` via `gemini_api`, 237 Batch 1 + 417 Batch 2 questions, 168,354 input tokens.
- Fixed the two self-check blockers (env access moved to `internal/config`; `hasPathSegment` deduplicated into `scan.HasPathSegment`) and the lint findings before release.
