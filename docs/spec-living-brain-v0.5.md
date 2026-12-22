# Lore v0.5 Upgrade Spec — Living-Brain Maintenance, Expiration, Anti-Bloat Health & Local MCP

**Target repo:** `/home/adam/Repos/lore` (baseline: `v0.4.0` + post-v0.4 single-writer commands)  
**Authoring context:** Real-world lessons from resetting and operating `~/lore-brief` (defragmenting 94 bloated pages / 1.19 MB into 16 living pages / 49.8 KB) under an Antigravity CLI (`agy`) orchestrator.  
**Engineering invariants:** Strictly preserve every rule in [`AGENTS.md`](../AGENTS.md) — Markdown remains authoritative, `.lore/index.sqlite` remains disposable, zero LLM calls, zero embeddings, zero new Go dependencies, JSON schema version 1 stays backward-compatible, and HTTP MCP security/sensitivity boundaries remain completely untouched.

---

## Summary of Work Items (Ordered by Priority)

| # | Priority | Area | Goal |
| --- | --- | --- | --- |
| 1 | **P0 (Bug)** | `internal/index/`, `internal/core/index.go` | Fix FTS5 `checksum mismatch` on bulk `lore index update` and add clean fallback in `bestEffortIndexRefresh`. |
| 2 | **P1** | `internal/core/brain.go`, `internal/app/brain.go` | Default `lore recall` to current (`active`/`inactive`) pages + add `--all` and `--sources 0`. |
| 3 | **P1** | `internal/docs/`, `internal/core/brain.go`, `internal/app/brain.go` | Add optional `expires_after` page frontmatter + safe `lore prune-expired` command. |
| 4 | **P1** | `internal/config/`, `internal/core/brain.go`, `internal/app/brain.go` | Upgrade `lore health`: stop recommending splits, add global bloat budgets, and support configurable `uncited_exempt_kinds` in `lore.yaml`. |
| 5 | **P2** | `internal/core/`, `internal/app/` | Reduce `lore pending` busywork: `--integrated` flag on `lore capture` and `--before YYYY-MM-DD` bulk clearing on `lore integrate`. |
| 6 | **P2** | `internal/mcpserver/` | Expose read-only brain tools (`lore_catalog`, `lore_recall`, `lore_due`, `lore_health`) and opt-in `lore_save` on **local stdio MCP only**. |

---

## Item 1 (P0 Bug): FTS5 `checksum mismatch` During Bulk `lore index update`

### Observed Failure
After deleting 94 pages and writing 16 new/rewritten pages in `~/lore-brief` (leaving 377 sources unchanged), `lore save` succeeded on Git and warned:
```text
warning: existing index refresh failed; run lore index update
```
Running `lore --repo ~/lore-brief index update` then failed deterministically with exit code 3:
```text
lore: updated index verification failed: check FTS consistency: database disk image is malformed: fts5: checksum mismatch for table "documents_fts" (267)
```
Running `lore --repo ~/lore-brief index build` rebuilt `.lore/index.sqlite` cleanly in <1s with 0 errors.

### Code Locations
- `internal/index/update.go` (`Manager.Update`, `updateStatements.insert/replace/delete`)
- `internal/index/schema.go` (`documents_fts` external-content FTS5 table with `content='documents', content_rowid='rowid', prefix='2 3 4'`, plus `secure-delete = 1`)
- `internal/index/verify.go` (`INSERT INTO documents_fts(documents_fts, rank) VALUES('integrity-check', 1)`)
- `internal/core/index.go` (`bestEffortIndexRefresh`, `indexRefreshWarning`)

### Requirements
1. **Reproduce first:** Add a deterministic regression test in `internal/index/update_test.go` that:
   - Builds an index over ~100 pages + ~50 sources (diverse titles, aliases, tags, kinds, multi-paragraph bodies, Unicode).
   - In one change set, deletes ~85 pages, modifies ~10 existing pages (same paths, new content/IDs/titles), and inserts ~6 new pages.
   - Calls `Manager.Update(ctx)` and asserts full `verifyDatabase` (`documents_fts('integrity-check', 1)`) passes and search results match filesystem search.
2. **Root-cause and fix `internal/index/update.go`:**
   - Investigate why the external-content FTS5 table (`documents_fts` with `secure-delete=1` and `prefix='2 3 4'`) fails `integrity-check` after bulk mixed inserts/updates/deletes in `modernc.org/sqlite v1.54.0`. Check:
     - Operation ordering (`delete` before `insert`/`replace` so deleted rowids and `documents` rows stay strictly consistent with external-content FTS5),
     - Exact value matching between `loadStoredDocuments` and `deleteFTS`,
     - Whether SQLite FTS5 `secure-delete=1` + `prefix='2 3 4'` triggers an upstream FTS5 checksum discrepancy on bulk delete/replace (in which case either executing `INSERT INTO documents_fts(documents_fts) VALUES('rebuild')` after bulk changes or delegating high-churn updates to an atomic full rebuild cleanly avoids it while keeping `secure-delete=1` intact).
3. **Self-healing `bestEffortIndexRefresh` (`internal/core/index.go`):**
   - Since `.lore/index.sqlite` is strictly disposable, if `s.IndexMaintenance.Update(ctx)` returns a verification or corruption error (`index_verification_failed`, `index_corrupt`, `index_incompatible`), `bestEffortIndexRefresh` should attempt one automatic `s.IndexMaintenance.Build(ctx, loreindex.BuildOptions{Force: true})` fallback before emitting a warning.
   - If the fallback also fails, emit a truthful warning directing the operator to `lore index build --force` (not `lore index update`, which loops back into the same failure).
4. **Tests:** Add focused tests in `internal/index/update_test.go` and `internal/core/index_test.go` covering bulk churn update + `bestEffortIndexRefresh` automatic rebuild fallback on simulated index corruption.

---

## Item 2 (P1): Default `lore recall` to Current Pages (`--all` Opt-In)

### Current Gap
- `Service.Catalog`, `Service.Due`, and `Service.Health` (`internal/core/brain.go`) already filter to `pageCurrent(page)` (`active` or `inactive`, excluding `archived` and `superseded`).
- `Service.Recall` (`internal/core/brain.go:740-785`) passes unfiltered `graph.documents` into `recall.Rank` — even though `internal/recall/recall.go:67` explicitly documents `// Callers filter documents by access and status before calling.` — and also includes archived/superseded pages when walking `result.Neighbors`.
- Additionally, `runRecall` (`internal/app/brain.go:381-387`) passes `minimum = 1` to `parseIntFlag` for `--sources` and `--neighbors`, making it impossible to pass `--sources 0` or `--neighbors 0` to suppress source or neighbor results.

### Requirements
1. **Core (`internal/core/brain.go`):**
   - Add `All bool` (default `false`), `IncludeSources *bool` (or sentinel / explicit `NoSources bool` / `NoNeighbors bool` so `0` is distinguishable from "omitted/default") to `core.RecallOptions`.
   - When `!options.All`:
     - Exclude pages where `!pageCurrent(doc.Page)` (i.e., `archived` and `superseded`) from the slice passed to `recall.Rank`.
     - Exclude `!pageCurrent(page)` pages from `result.Neighbors`.
   - Keep `Catalog` behavior consistent (current pages by default, `--all` includes `archived` and `superseded`).
2. **CLI (`internal/app/brain.go`):**
   - Add `--all` boolean flag to `lore recall` (include `archived` and `superseded` pages).
   - Allow `--sources 0` and `--neighbors 0` cleanly (returning empty slices instead of falling back to defaults).
   - Update `lore recall --help` and `docs/cli.md`.
3. **Tests (`internal/core/brain_test.go`, `internal/app/run_test.go`):**
   - Verify archived/superseded pages are excluded from direct matches and neighbors by default, and included when `--all` is passed.
   - Verify `--sources 0` and `--neighbors 0` suppress those sections cleanly.

---

## Item 3 (P1): Page Expiration (`expires_after`) & Safe `lore prune-expired`

### Motivation
Lore currently has `review_after` (nagging agents to revisit old pages) but no first-class decay mechanism. Volatile snapshots, temporary experiments, and dated watchlists should be able to carry an explicit expiration date so the knowledge base naturally *shrinks* instead of accreting forever.

### Requirements
1. **Frontmatter Schema (`internal/docs/docs.go`):**
   - Add optional field to `docs.Page`:
     ```go
     // ExpiresAfter is an optional ISO date on or after which the page is
     // eligible for automatic pruning.
     ExpiresAfter TimestampString `yaml:"expires_after,omitempty"`
     ```
   - In `ValidatePage`: if `page.ExpiresAfter != ""`, validate with `parseDate` (`YYYY-MM-DD`). If `createdErr == nil` and `expires.Before(created)`, return validation error `expires_after must not precede created`.
   - Add `ExpiresAfter string \`json:"expires_after,omitempty"\`` to `core.CatalogEntry` (populated in `catalogEntry` and printed cleanly in `printCatalogEntry` when non-empty, e.g., `expires 2027-03-01`).
   - Ensure `lore lint` validates `expires_after` automatically via `docs.ValidatePage`.
2. **Health Integration (`internal/core/brain.go`):**
   - In `Service.Health`, if a current page has `page.ExpiresAfter != "" && string(page.ExpiresAfter) <= result.AsOf`, emit finding:
     - `Code`: `"expired_page"`
     - `Message`: `"expires_after " + string(page.ExpiresAfter) + " has passed; delete or extend"`
3. **Single-Writer Command `lore prune-expired` (`internal/core/brain.go`, `internal/app/brain.go`):**
   - CLI shape:
     ```text
     lore [--repo PATH] prune-expired [--as-of YYYY-MM-DD] [--apply] [--json]
     ```
   - **Default is dry-run** (no files deleted unless `--apply` is explicitly passed).
   - Scope: current pages (`active` / `inactive`) where `expires_after != "" && expires_after <= asOf`.
   - **Link-safety invariant (fail closed on dangling backlinks):**
     - Partition candidate expired pages into `candidates` (set of paths eligible for removal).
     - A candidate page is **safe to delete** if every inbound live page link (`node.inbound`) comes ONLY from other candidate expired pages being removed in the same run (or zero inbound links).
     - A candidate page with 1+ inbound links from a *surviving* non-expired page is placed in `Blocked` with the list of surviving linking page paths — it is **not** deleted, preserving zero-broken-links lint integrity.
     - Note: Immutable `sources/*.md` body mentions and `integrated_into` records never block deletion (matching Lore's existing living-page structural maintenance rule).
   - **When `--apply` is passed:**
     - Acquire the repository write lock (`s.lockForWrite`), re-check no active recovery, verify every target via `s.Repo.SafeContentPath`, and remove safe candidate files from `pages/` in the working tree.
     - Do **not** auto-commit (matches `lore integrate`); print `"Removed N expired page(s); run \"lore save\" to commit"` so the operator/agent can inspect `git diff` or fix any blocked backlinks before saving.
   - Return typed deterministic schema-v1 `PruneExpiredResult` (`schema_version`, `as_of`, `applied`, `removed`, `would_remove`, `blocked`, `warnings`).
4. **Tests & Docs:**
   - Frontmatter validation tests in `internal/docs/docs_test.go` (valid date, invalid format, `expires_after < created`).
   - Core + CLI tests in `internal/core/brain_test.go` and `internal/app/run_test.go`: dry-run vs `--apply`, safe deletion of mutually-linked expired pages, blocking when a surviving page links to an expired page, and confirmation that `lore save` passes lint cleanly after `--apply`.
   - Update `docs/data-model.md`, `docs/cli.md`, and `templates/knowledge/system/OPERATING_RULES.md`.

---

## Item 4 (P1): Anti-Bloat `lore health` & Optional `health:` Config in `lore.yaml`

### Current Problems Observed in Production
1. In `internal/core/brain.go:880`, `oversized_page` emits:
   `"%d bytes exceeds %d; consider splitting"`  
   This wording actively trained LLM agents to split large pages into `*-history.md` and `*-earlier-detail.md` shards, multiplying page count and token footprint without deleting stale information.
2. `uncited_page` fires unconditionally on every page whose `kind` is not in `root_kinds` (`["map"]`), producing constant false-positive findings on structural/living pages (`playbook`, `craft`, `profile`, `feeds`, `coverage`, `questions`, `log`, `capabilities`).
3. `lore health` has no repository-wide bloat metrics (total active bytes, active vs. inactive vs. archived page counts, optional repo-wide byte/page caps).

### Requirements
1. **Reword `oversized_page` (`internal/core/brain.go`):**
   - Change message to:
     `"%d bytes exceeds %d; compress, prune stale detail, or archive superseded content (avoid splitting into history shards)"`
2. **Optional `health:` block in `lore.yaml` (`internal/config/config.go`):**
   - Add an optional `Health HealthConfig \`yaml:"health"\`` field to `config.Config` while preserving strict `KnownFields(true)` and full backward compatibility when omitted:
     ```yaml
     health:
       max_page_bytes: 24576        # default 24576 (existing DefaultHealthMaxBytes)
       max_total_bytes: 0           # default 0 (disabled); positive value warns with repo_oversized
       max_active_pages: 0          # default 0 (disabled); positive value warns with too_many_pages
       stale_days: 60               # default 60 (existing DefaultHealthStaleDays)
       root_kinds: ["map"]          # default ["map"]; exempt from orphan_page (and uncited_page when uncited_exempt_kinds is omitted)
       uncited_exempt_kinds: []     # optional; when set, controls which kinds are exempt from uncited_page (root_kinds are always exempt)
     ```
   - Validate all numeric fields (`max_page_bytes > 0`, `max_total_bytes >= 0`, `max_active_pages >= 0`, `stale_days > 0`) and validate every kind token with `docs.ValidToken` (or equivalent token check in `config.go` without import cycle).
   - CLI flags (`--max-bytes`, `--stale-days`, `--root-kind`) override `lore.yaml` values when explicitly supplied.
3. **Global Metrics & Repo-Level Findings (`internal/core/brain.go`, `internal/app/brain.go`):**
   - Add additive JSON fields to `core.HealthResult` (schema v1 compatible):
     - `total_page_bytes` (`int`) — total bytes across current (`active`/`inactive`) pages
     - `active_page_count` (`int`)
     - `inactive_page_count` (`int`)
     - `archived_page_count` (`int`) — count of `archived` + `superseded` pages still in `pages/`
     - `expired_page_count` (`int`)
   - When `max_total_bytes > 0 && result.TotalPageBytes > max_total_bytes`, emit a repo-level finding (`Code: "repo_oversized"`, `Path: "pages/"`, `Title: "Repository"`, message showing total bytes vs. budget and advising compression/pruning).
   - When `max_active_pages > 0 && result.ActivePageCount > max_active_pages`, emit a repo-level finding (`Code: "too_many_pages"`, `Path: "pages/"`, `Title: "Repository"`, message showing active page count vs. budget).
   - Update human-readable summary header in `runHealth` (`internal/app/brain.go`) to include total size and breakdown, e.g.:
     `16 page(s) (49.8 KB; 15 active, 1 inactive, 0 archived), 377 source(s), 0 pending, 0 finding(s)`
4. **Tests & Docs:**
   - Config parsing/validation/default tests in `internal/config/config_test.go` (including omitted `health:` block backward compatibility and unknown-field rejection).
   - Health tests in `internal/core/brain_test.go` covering `uncited_exempt_kinds`, `max_total_bytes`, `max_active_pages`, `expired_page`, and updated `oversized_page` guidance.
   - Update `docs/configuration.md` and `docs/cli.md`.

---

## Item 5 (P2): Lighter `lore pending` Workflow

### Motivation
Requiring every captured source to be manually cleared via `lore integrate <id1> <id2> ...` creates busywork for reference/archival captures and makes clearing old backlogs tedious.

### Requirements
1. **`lore capture --integrated`:**
   - Add optional boolean flag `--integrated` to `lore capture` (`internal/app/run.go`) and `MarkIntegrated bool` to `core.CaptureOptions` (`internal/core/`).
   - When set, `Capture` stamps `IntegratedAt` to the capture UTC timestamp and `IntegratedInto: []` in the initial source frontmatter (while preserving exact body bytes and `raw_sha256`).
   - Result: the source is preserved immutably and remains searchable, without entering the `lore pending` backlog.
2. **`lore integrate --before YYYY-MM-DD`:**
   - Add optional `--before YYYY-MM-DD` flag to `lore integrate` (`internal/app/brain.go`) and a helper method (or option on `Service.Integrate`) in `internal/core/brain.go`.
   - When `--before` is given (mutually exclusive with positional `SOURCE...` arguments, or optional `--kind` filter): selects all currently pending sources whose `captured_at` UTC date is strictly before `--before` and stamps them integrated (with optional `--into` page(s), or empty `integrated_into`).
   - Works under the same write lock and does not auto-commit (follow with `lore save`).
3. **Tests:** Cover `capture --integrated` (verify `pending` count unchanged, `raw_sha256` intact, `lint` passes) and `integrate --before` (date boundary, mutually exclusive with positional args, empty match handling).

---

## Item 6 (P2): Local Stdio MCP Tools for Single-Writer Brain Operations

### Motivation
When an AI orchestrator (like `agy` / Gemini 4 Neon) operates in a workspace separate from the knowledge repository (e.g., `/home/adam/Repos/brief` talking to `~/lore-brief`), `lore mcp stdio --repo ~/lore-brief --profile local-full` already gives it sandbox-safe MCP access to `lore_search`, `lore_read`, `lore_lint`, etc., but currently lacks `catalog`, `recall`, `due`, `health`, and single-writer `save`.

### Security Boundary (Non-Negotiable)
- **Local stdio ONLY:** Gate every new tool on `s.principal.IsLocalStdio` (identical to `lore_preflight` in `internal/mcpserver/server.go:137`). **Zero new tools may ever appear on HTTP MCP (`lore mcp serve`).**
- **Preserve sensitivity isolation:** Only expose unfiltered brain commands (`lore_catalog`, `lore_recall`, `lore_due`, `lore_health`) when `s.principal.IsLocalStdio && s.discloseAggregateCounts()` (i.e., `local-full` or `local-query` with full local sensitivity access — or pass `s.principal.AccessPolicy()` if filtered; requiring `s.principal.IsLocalStdio && s.discloseAggregateCounts()` is simplest and fail-closed).
- **Keep multi-writer MCP safe by default:** `lore_save` commits direct working-tree edits and must **never** be exposed unless `lore mcp stdio` is launched with an explicit opt-in flag `--allow-single-writer-save` (default `false`) AND `s.principal.IsLocalStdio && s.principal.Has(auth.PermissionCurate)`.

### New MCP Tools (Local Stdio Only)
1. **`lore_catalog`** (read-only, requires `PermissionQuery` + `IsLocalStdio` + full sensitivity):
   - Inputs: `kind` (optional string), `all` (optional bool).
   - Returns schema-v1 structured envelope wrapping `core.CatalogResult`.
2. **`lore_recall`** (read-only, requires `PermissionQuery` + `IsLocalStdio` + full sensitivity):
   - Inputs: `cue` (required string, bounded to `MaximumRecallCueBytes`), `pages`, `sources`, `neighbors`, `min_score`, `all`.
   - Returns schema-v1 structured envelope wrapping `core.RecallResult`.
3. **`lore_due`** (read-only, requires `PermissionQuery` + `IsLocalStdio` + full sensitivity):
   - Inputs: `as_of` (optional `YYYY-MM-DD`).
   - Returns schema-v1 structured envelope wrapping `core.DueResult`.
4. **`lore_health`** (read-only, requires `PermissionInspect` + `IsLocalStdio` + full sensitivity):
   - Inputs: `max_bytes`, `stale_days`, `root_kinds`.
   - Returns schema-v1 structured envelope wrapping `core.HealthResult`.
5. **`lore_save`** (mutating, **opt-in via `--allow-single-writer-save`**, requires `PermissionCurate` + `IsLocalStdio`):
   - Inputs: `message` (optional single-line string).
   - Runs `s.service.Save(ctx, ...)` and refreshes stdio page resources (`s.refreshPageResources(ctx)`).
   - Returns schema-v1 structured envelope wrapping `core.SaveResult`.

### Tests & Docs
- Add in-process MCP SDK tests in `internal/mcpserver/server_test.go`, `authorization_test.go`, and `http_test.go` proving:
  - `lore_catalog`, `lore_recall`, `lore_due`, `lore_health` work on `local-full` stdio and return deterministic schema-v1 outputs with accurate tool annotations (`ReadOnlyHint: true`, etc.).
  - `lore_save` is **absent** by default on `local-full` stdio, and present/functional only when `--allow-single-writer-save` is explicitly enabled.
  - **None** of the five tools are registered or callable over HTTP MCP under any principal configuration.
- Update `docs/mcp.md` and `internal/app/mcp.go` (`lore mcp stdio --help`).

---

## Verification & Definition of Done

Before finishing, run all required checks from `AGENTS.md`:
```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
go build ./cmd/lore
```
And verify against a real copy of `~/lore-brief` (or disposable clone):
1. Rebuild binary and install (`go build -o ~/.local/bin/lore ./cmd/lore` if requested, or verify via `./lore`).
2. Confirm `lore --repo ~/lore-brief health`, `lore --repo ~/lore-brief catalog`, `lore --repo ~/lore-brief recall --text "2027 developer moats"`, and `lore --repo ~/lore-brief lint` all pass cleanly.
3. Update `STATUS.md` with a concise entry summarizing the completed v0.5 living-brain maintenance changes and checks run.
