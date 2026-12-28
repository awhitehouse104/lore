# Lore v0.6 Upgrade Spec — Recall Quality, Temporal/Lineage Metadata, Separate Lanes, Impact & Supersession

**Target repo:** `/home/adam/Repos/lore` (baseline: `single-writer-commands` branch after v0.5 commit `cf190c7`)  
**Authoring context:** Grounded in our Dec 27, 2026 empirical audit of live `lore recall` on `~/lore-brief` (`18` living pages / `78.7 KB` vs. `382` archival sources / `7.82 MB` — a `99.4×` byte / `111.0×` token asymmetry) and late-2026 primary agentic-memory literature (`StaleBench`, `BRIDGE`, `MemUse`, `Surfacing Disagreement`, `Ask, Forget, Repair`, `Descendant Repair`).  
**Engineering invariants:** Strictly preserve every rule in [`AGENTS.md`](../AGENTS.md) — plain UTF-8 Markdown + Git remain authoritative, `.lore/index.sqlite` remains strictly disposable, **zero LLM calls, zero embeddings, zero new Go dependencies**, JSON schema version 1 stays backward-compatible (additive fields only), and HTTP MCP security/sensitivity boundaries remain completely untouched.

---

## Summary of Work Items (Ordered by Priority)

| # | Priority | Area | Goal |
| --- | --- | --- | --- |
| 0 | **Prereq** | `eval/recall/`, `cmd/lore-recall-eval/` | Build a deterministic synthetic `lore recall` benchmark (`≥100` positive, `≥30` negative incl. near-domain unanswerable, source relevance labels, held-out split) to ablate recall changes individually before shipping. |
| 1 | **P0** | `internal/recall/recall.go` | Fix recall admission, morphology, safe short acronyms, and digit-safe `DL≤1` OOV fuzzy matching (reusing `internal/search/fuzzy.go` primitives). |
| 2 | **P0** | `internal/core/brain.go`, `internal/app/brain.go`, `internal/mcpserver/knowledge.go` | Expose timestamps, freshness, and lineage on every `RecallMatch` (closes the `87/87` undated-source gap; adds `captured_at`, `origin`, `integrated_at`, `integrated_into`, `review_after`, `expires_after`, `review_due`, `expired`, and computed `evidence_through`). |
| 3 | **P0** | `internal/recall/recall.go`, `internal/core/brain.go`, `internal/app/brain.go` | Separate Page vs. Source scoring lanes (independent IDF, `averageLength`, thresholds, per-lane `abstained`) + within-window source abstention to stop long archival sources from matching scattered incidental words. |
| 4 | **P1** | `internal/core/brain.go`, `internal/app/brain.go`, `internal/mcpserver/knowledge.go` | Add read-only `lore impact <source_id|page_id>` (and local stdio `lore_impact`) returning `integrated_into`, citing pages, possible link-reachable downstream pages, and integration/citation ledger mismatches — never auto-invalidating. |
| 5 | **P1** | `internal/docs/docs.go`, `internal/lint/`, `internal/core/expire.go`, `internal/core/brain.go`, `internal/recall/` | Add optional `superseded_by` frontmatter (validated by lint, protected in `prune-expired`, surfaced on `RecallMatch`) and parseable claim-level conflict blocks (`> [!conflict]`) surfaced as `open_conflicts` on `RecallMatch`. |

### Explicit Non-Goals (Do Not Build in v0.6)
- **No LLM calls, embeddings, vector DB, or automated knowledge graph** in Lore core.
- **No Ebbinghaus access-frequency reinforcement** and **no global recency score weighting** (our `V4` local ablation showed zero gain from recency weighting / supersession demotion).
- **No `--as-of` historical Git-tree page reads** and **no SQLite-indexed `recall` backend** yet (current disk scan is `116.1 ms` mean / `127.8 ms` p95 at 400 files; defer indexed recall until tokenization stabilizes and p95 `>250 ms` or `~1,000` sources).
- **No automatic descendant invalidation** on source updates (`lore impact` is strictly read-only).
- **No page-level `conflicts_with` frontmatter** (pages cover multiple claims; claim-level conflict blocks are the right granularity).
- **Zero changes to HTTP MCP (`lore mcp serve`)** — all new MCP fields/tools stay strictly gated behind `s.allowsKnowledgeTools()` (local stdio, full sensitivity).

---

## Item 0 (Prerequisite): Deterministic `eval/recall` Benchmark Suite

### Why First
Our local 24-query spike on `~/lore-brief` showed promising `V0 → V3` gains (`Page Hit@3: 81.0% → 95.2%`, `Page Recall@6: 69.8% → 86.5%`), **but** also revealed:
- `V3` introduced a rank-1 regression on one multi-term query (`B4`).
- `V1` (decoupled BM25 alone) and `V4` (recency + integrated-source demotion) yielded zero page-recall gain.
- `21` positive / `3` negative queries is too small (`p = 0.25` two-sided; `~63%` 95% upper bound on false-positive rate) and lacked source-relevance labels to tune thresholds safely.

### Requirements
1. **Synthetic corpus + suite (`eval/recall/`):** Mirror the clean design of `eval/retrieval/` (synthetic, zero private data, no Git required, deterministic JSON baseline checked by `go test ./eval/recall`):
   - Include a realistic **page-vs-source asymmetry** in the synthetic corpus (compact living pages ~0.5–4 KB alongside much longer multi-section sources ~5–25 KB, including superseded/archived pages, sources already integrated into pages, and dated updated facts).
   - **`≥100` positive queries** split cleanly into **dev** and **held-out** subsets covering:
     - Direct title/alias mentions,
     - Natural conceptual questions without exact title/alias phrasing,
     - Morphological variants (`consolidating`/`consolidation`, `expiring`/`expires`, plurals, `-ed`/`-ing`),
     - Typos on long words (`DL=1`) AND **version/number traps** (`GPT-6.3` vs. `GPT-6.1`, `v2.4` vs. `v2.5`, `2026` vs. `2027` — must NOT false-match!),
     - Short 2-char uppercase acronyms (`GP`, `BC`, `AI`, `ML`, `DB`, `PR`) alongside domain terms,
     - Explicit source-relevance labels (not just page labels!) so source-lane precision/recall and windowed abstention can be measured.
   - **`≥30` negative (abstention) queries**, where **at least half are near-domain unanswerable probes** (using corpus-adjacent vocabulary or scattered words that appear across different sections of long sources without answering the cue).
2. **Runner (`cmd/lore-recall-eval` + `Makefile` target `eval-recall`):**
   - Report overall and per-category `Page Hit@1`, `Page Hit@3`, `Page MRR`, `Page Recall@3`, `Page Recall@6`, `Zero-Page Misses`, `Source Precision/Recall`, `Page Abstention`, `Source Abstention`, and **individual ablation deltas** (testing gate, metadata boost, stemming, fuzzy, acronyms, and windowed source abstention *one by one* rather than only bundled).
   - Check deterministic parity against `eval/recall/baseline.json` in `go test ./eval/recall`.

---

## Item 1 (P0): Recall Admission, Morphology, Safe Short Acronyms & Digit-Safe Fuzzy (`internal/recall/recall.go`)

### Observed Gaps in Live `internal/recall/recall.go`
- Hard gate `required := 3` on exact lowercase tokens of length `>= minimumTermLen` (`3`) caused **4/21** positive queries on `~/lore-brief` to return zero pages (`pages: []`) even when living pages directly answered the cue.
- No stemming (`consolidating` ≠ `consolidation`, `expiring` ≠ `expires`).
- No bounded OOV fuzzy fallback (even though `internal/search/fuzzy.go` already ships bounded Unicode Damerau-Levenshtein matching).
- Length `< 3` drops short domain acronyms (`GP`, `BC`, `AI`, `DB`).
- Flat `documentText()` weights title, aliases, summary, and headings identically to body lines.

### Requirements
1. **Adaptive admission gate (for page matches without a verbatim title/alias mention):**
   - Lower the base required distinctive match count from `3` to **`2`** (or `len(weights)` when the cue has `< 2` distinctive terms, still requiring `>= 1` distinctive term and `hit.Score >= minScore`).
   - Allow **1 rare high-signal metadata match** (a distinctive cue term occurring in `Title`, `Aliases`, or `Summary` with high IDF above a calibrated threshold) to clear admission on pages when `hit.Score >= minScore` — verify via `eval/recall` that this does not increase near-domain false positives.
2. **Structured field boosting (pages):**
   - Weight matches in `Title`, `Aliases`, and `Summary` (and optionally Markdown `#`/`##` headings) modestly above body text (e.g., `1.5×`, calibrated on `eval/recall` dev split so broad hub pages do not hijack rank 1 on specific queries).
3. **Lightweight symmetric stemming:**
   - Add a small, deterministic, zero-dependency English suffix stemmer (plurals `-s`/`-es`/`-ies`, `-ing`, `-ed`, `-ly`, `-tion`/`-ation`/`-ment` with safe minimum stem length `>= 4` runes to avoid collisions like `red`/`re` or `king`/`k`).
   - Index both exact tokens and stemmed forms symmetrically; **score exact token matches strictly above stem-only matches** (e.g., stem-only discount `0.80×`) so exact lexical matches always win ties and avoid rank-1 regressions.
4. **Digit-safe bounded `DL≤1` OOV fuzzy fallback:**
   - For distinctive cue tokens of length `>= 6` runes (`search.MinimumAutoFuzzyTokenRunes`) that have **zero exact AND zero stem hits** in the corpus (`OOV`), run a bounded Damerau-Levenshtein `distance <= 1` check against the corpus vocabulary (reusing or sharing the clean distance helper from `internal/search/fuzzy.go`), discounted below stem matches (e.g., `0.65×`).
   - **Hard safety invariant:** **NEVER fuzzy-match any token containing a Unicode digit (`unicode.IsDigit`)** on either the query or document side! (`GPT-6.3` must NEVER fuzzy-match `GPT-6.1`; `2026` must NEVER match `2027`; `v0.5` must NEVER match `v0.6`). Add explicit unit tests asserting this invariant.
5. **Safe 2-character uppercase acronyms:**
   - Preserve 2-letter **all-uppercase ASCII/Unicode-letter tokens** from the original surface text (e.g., `GP`, `BC`, `AI`, `ML`, `DB`, `PR`, `OS`, excluding common 2-letter uppercase stopwords like `IN`, `ON`, `TO`, `OF`, `BY`, `OR`, `AS`, `IS`, `AT`, `IT`, `NO`, `US`? Keep `US` if needed or keep a tiny explicit exclusion list of `AM/AN/AS/AT/BE/BY/DO/IF/IN/IS/IT/ME/MY/NO/OF/ON/OR/SO/TO/UP/WE`).
   - Match preserved 2-char acronyms strictly against uppercase surface occurrences in documents (or explicit `aliases` — e.g., `Go` continues to work via declared aliases without matching lowercase `"go"`).
   - **Guardrail:** 2-char acronyms contribute to scoring and count toward `2+` matches, **but MUST NOT satisfy the admission gate alone** (require at least one `>= 3`-char distinctive term or a verbatim mention).
6. **Ship Gate:** Verify every sub-feature individually in `eval/recall` dev + held-out splits; ship only configurations that improve held-out `Page Hit@3` / `Recall@6` without worsening near-domain page abstention or introducing net rank-1 regressions.

---

## Item 2 (P0): Timestamps, Freshness & Lineage on Every `RecallMatch`

### Observed Failure
In `internal/core/brain.go` (`recallMatch`, lines 791–808), `match.Updated` is populated only when `hit.Document.Page != nil`. On `~/lore-brief`, **87 of 87** live source hits returned by `lore recall` carried **no date at all**. In `StaleBench`, hiding dates caused a **65.6-point** reader accuracy drop (`0.327 → 0.983` when years were shown).

### Requirements
1. **Additive schema-v1 fields on `core.RecallMatch` (`internal/core/brain.go`):**
   - **For source matches (`hit.Document.Source != nil`):**
     - `CapturedAt string` (`json:"captured_at,omitempty"`) — verbatim `source.CapturedAt` (RFC 3339 UTC).
     - `Origin string` (`json:"origin,omitempty"`) — `source.Origin`.
     - `IntegratedAt string` (`json:"integrated_at,omitempty"`) — `source.IntegratedAt` when present.
     - `IntegratedInto []string` (`json:"integrated_into,omitempty"`) — copy of `source.IntegratedInto` when non-empty.
     - *(Leave `Updated` empty for sources so page-vs-source semantics stay unambiguous, OR keep `Updated` strictly for pages as documented — prefer keeping `Updated` for pages and `CapturedAt` for sources, and print `captured YYYY-MM-DD` clearly in CLI human output!)*
   - **For page matches (`hit.Document.Page != nil`):**
     - `ReviewAfter string` (`json:"review_after,omitempty"`)
     - `ExpiresAfter string` (`json:"expires_after,omitempty"`)
     - `ReviewDue bool` (`json:"review_due,omitempty"`) — `true` when `page.ReviewAfter != "" && string(page.ReviewAfter) <= today`.
     - `Expired bool` (`json:"expired,omitempty"`) — `true` when `page.ExpiresAfter != "" && string(page.ExpiresAfter) <= today`.
     - `EvidenceThrough string` (`json:"evidence_through,omitempty"`) — computed max `YYYY-MM-DD` UTC date across `source.CapturedAt` of all currently cited sources (`graph.pages[path].sources`); omitted if the page cites no sources.
     - `SupersededBy string` (`json:"superseded_by,omitempty"`) — populated from Item 5 when set.
     - `OpenConflicts int` (`json:"open_conflicts,omitempty"`) — populated from Item 5 when `> 0`.
2. **CLI human formatting (`internal/app/brain.go`):**
   - Display dates and freshness flags crisply on every printed page and source hit (e.g., `[updated 2026-12-27; evidence 2026-12-27; review due]` on pages; `[captured 2026-12-27; origin local; integrated into 2 page(s)]` on sources).
3. **MCP (`internal/mcpserver/knowledge.go`):**
   - `lore_recall` wraps `core.RecallResult`, so the new fields flow through automatically on local stdio (`allowsKnowledgeTools()`). Ensure no sensitivity leaks if future filtered adapters ever call `recallMatch` (keep `recallMatch` accepting allowed/visible IDs or assert full-sensitivity gate as currently documented).
4. **Tests:**
   - Assert **100%** of returned source hits include `captured_at` and `origin`, integrated sources include `integrated_at`/`integrated_into`, and pages include `evidence_through`, `review_due`, and `expired` accurately relative to `s.Clock.Now()`.

---

## Item 3 (P0): Separate Page vs. Source Lanes & Within-Window Source Abstention

### Observed Failure
In `internal/recall/recall.go`, pages and sources are pooled into one BM25 corpus (`corpus`, `frequency`, `averageLength`). On `~/lore-brief`, `382` sources (`7.82 MB`, mean `3,308` tokens) outsize `18` pages (`78.7 KB`, mean `632` tokens) by **`99.4×` bytes / `111.0×` tokens**:
- Pooled `averageLength` inflates `5.0×` (`3,188` vs. `632` tokens) and page IDF is distorted by historical source counts.
- Worse, `3,300+`-token archival sources accumulate scattered incidental cue matches across unrelated sections, causing **2/3** out-of-corpus negative probes (`Kubernetes`, `Byzantine mosaics`) to return false source hits (`neg_full_abstention: 1/3`) even while `pages/` abstained `3/3`.

### Requirements
1. **Separate lane ranking (`internal/recall/recall.go`):**
   - Partition input documents into `pageDocs` and `sourceDocs` and rank each lane against its **own** document frequency map, IDF weights, `averageLength`, and admission threshold (`PageMinScore` / `SourceMinScore`, defaulting to `MinScore` when unset).
   - Never compare raw BM25 scores across lanes.
   - Return per-lane abstention flags on `recall.Result` and `core.RecallResult`:
     - Keep `Abstained bool` (`json:"abstained"`) as `len(Pages) == 0 && len(Sources) == 0` for backward compatibility.
     - Add additive `PagesAbstained bool` (`json:"pages_abstained"`) and `SourcesAbstained bool` (`json:"sources_abstained"`).
     - Expose separate `PageCueTerms` / `SourceCueTerms` (or keep `CueTerms` populated from the page lane with fallback to source lane so existing JSON consumers stay intact).
2. **Within-window source abstention (structural fix for long archival files):**
   - A source hit must NOT pass admission merely because cue terms A, B, and C each appeared once 800 lines apart in a 3,300-token capture!
   - Partition each source body into overlapping windows or Markdown sections (e.g., sliding windows of `~160` tokens with `50%` overlap, or paragraph/heading chunks bounded to `~200` tokens).
   - Require a source to clear both the distinct-term gate (`>= required`) AND an IDF-weighted score/coverage threshold **within at least one single window/section** (using the best-scoring window to also pick `Line` and `Snippet`!).
3. **Tests & Evaluation:**
   - Verify on `eval/recall` that long multi-topic archival sources abstain cleanly on near-domain and out-of-corpus negative probes while preserving high recall when a section genuinely discusses the cue.

---

## Item 4 (P1): Read-Only Lineage Query — `lore impact <source_id|page_id>`

### Motivation
When a primary source is corrected, retracted, or superseded (e.g., an updated benchmark, pricing change, or reversed assumption), agents need a deterministic finite review queue of **every living page that may have depended on it**—without automatically invalidating pages based on structural links (`Ask, Forget, Repair`, `Descendant Repair`).

### Requirements
1. **Core (`internal/core/brain.go`):**
   - Add `Service.Impact(ctx context.Context, target string, options ImpactOptions) (ImpactResult, error)`:
     - Accept either a **source ID / source path** (`src_...` or `sources/...`) OR a **page ID / page path** (`page_...` or `pages/...`). Return clean `not_found` (`ExitNotFound`) if absent.
     - **When target is a source:** return three explicitly labeled deterministic sets (sorted by path, deduplicated):
       1. `IntegratedPages` (`[]ImpactPage`) — current pages listed in `source.IntegratedInto` (plus flag if an ID in `IntegratedInto` no longer exists or is archived/superseded!).
       2. `CitingPages` (`[]ImpactPage`) — current pages whose Markdown body links directly to the source (`graph.citedBy[sourcePath]`).
       3. `DownstreamPages` (`[]ImpactPage`) — *possible* transitively linked current pages reachable from `IntegratedPages ∪ CitingPages` via page links (bounded by `MaxDepth`, default `2`, with `Via` and `Depth` so the caller knows they are indirect candidates, not proven semantic dependencies).
       4. `LedgerMismatches` (`[]ImpactMismatch`) — explicit warnings when a page cites the source without appearing in `integrated_into`, or appears in `integrated_into` without citing the source (or points to a deleted/archived page).
     - **When target is a page:**
       1. `DirectInbound` (`[]ImpactPage`) — current pages linking directly to this page (`node.inbound`).
       2. `DirectOutbound` (`[]ImpactPage`) — current pages this page links to (`node.outbound`).
       3. `DownstreamPages` (`[]ImpactPage`) — current pages transitively linking into this page up to `MaxDepth` (default `2`).
       4. `CitedSources` (`[]ImpactSource`) — sources cited by this page (`node.sources`) with `captured_at`.
     - **Strictly read-only:** `lore impact` NEVER modifies or invalidates any file.
2. **CLI (`internal/app/brain.go` + command router in `internal/app/run.go`):**
   ```text
   lore [--repo PATH] impact <source-id-or-path|page-id-or-path> [--depth N] [--all] [--json]
   ```
   - Human output prints each labeled group cleanly (`Integrated into`, `Cited by`, `Possible downstream (depth <= 2)`, `Ledger mismatches`).
3. **Local Stdio MCP (`internal/mcpserver/knowledge.go`):**
   - Register read-only `lore_impact` tool strictly behind `s.allowsKnowledgeTools() && s.principal.Has(auth.PermissionQuery)` (local stdio full-sensitivity ONLY — NEVER over HTTP!).
4. **Tests:**
   - Unit + CLI + MCP tests covering source impact, page impact, `MaxDepth`, ledger drift detection (cited-but-not-in-`integrated_into`, in-`integrated_into`-but-uncited, deleted target ID), `--all` vs. current-only filtering, and confirmation that `lore_impact` is absent on HTTP MCP.

---

## Item 5 (P1): Explicit `superseded_by` & Claim-Level Conflict Blocks

### Motivation
Lore has `status: superseded` but no pointer to *what replaced it*, and no structured way to keep bounded claim-level disagreements visible to recall (`Surfacing Disagreement` gained `+0.340` F1 by surfacing ranked competing claims rather than collapsing them silently).

### Requirements
1. **Whole-page supersession (`superseded_by`):**
   - **Frontmatter (`internal/docs/docs.go`):** Add optional `SupersededBy string` (`yaml:"superseded_by,omitempty"`) to `docs.Page` storing a target **page ID** (`page_...`).
   - **Validation (`docs.ValidatePage` & `internal/lint/lint.go`):**
     - `ValidatePage`: if `SupersededBy != ""`, validate with `ValidatePageID`, reject self-supersession (`SupersededBy == page.ID`), and warn/error if `SupersededBy != ""` while `Status != "superseded"` (make `Status != "superseded"` an error so state never contradicts metadata!).
     - `lint`: verify `SupersededBy` resolves to an existing page ID in `pages/`, and reject **supersession cycles** (`A → B → A`).
   - **Prune protection (`internal/core/expire.go`):**
     - A surviving page's `superseded_by` target MUST be protected from `lore prune-expired` just like an inbound Markdown link (add `PruneBlockedBySupersession = "superseded_by_target"` or include in link-safety closure so `lore save` lint never fails after `--apply`).
   - **Recall (`internal/core/brain.go`):**
     - When `--all` returns a `superseded` page, include `superseded_by` on `RecallMatch` (and optionally include its live successor path/title if current).
2. **Parseable claim-level conflict blocks (`> [!conflict]`):**
   - Support a compact, human-readable Markdown callout block inside any page body:
     ```markdown
     > [!conflict] Short claim summary
     > A: claim A — source, date, trust tier
     > B: claim B — source, date, trust tier
     > Current use: A | B | abstain
     > Resolve when: observable evidence
     > Review after: YYYY-MM-DD
     ```
   - **Parser (`internal/docs/` helper, e.g., `ParseConflicts(body []byte) []Conflict`):**
     - Deterministic line-oriented parser matching `^>\s*\[!conflict\]\s*(.*)$` (case-insensitive) followed by contiguous `>` lines, extracting `Claim` (heading text), `Line`, `ReviewAfter` (if present and valid ISO date), and `CurrentUse` (if present).
     - Strictly read-only & non-breaking: pages without conflict blocks are unaffected, and malformed extra lines inside a block do not fail `lore lint` unless a declared `Review after:` line is an invalid date (emit a lint warning!).
   - **Integration with `recall`, `due`, and `health` (`internal/core/brain.go`):**
     - `RecallMatch` includes additive `OpenConflicts int` (`json:"open_conflicts,omitempty"`) and `Conflicts []RecallConflict` (`json:"conflicts,omitempty"`, compact `{claim, line, current_use, review_after}`) on page matches so calling agents immediately see active disagreements!
     - `Service.Health` surfaces a soft finding (`too_many_conflicts` if a single page has `> 3` open conflict blocks, or `conflict_review_due` if a conflict block's `Review after:` date `<= asOf`).
3. **Tests & Docs:**
   - Frontmatter, lint (dangling target, cycle, status mismatch), `prune-expired` protection, conflict-block parsing, recall exposure, and health findings tests.
   - Update `docs/data-model.md`, `docs/cli.md`, `docs/mcp.md`, and `STATUS.md`.

---

## Verification & Definition of Done

Before finishing, run every required check from `AGENTS.md`:
```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
go test ./eval/retrieval ./eval/recall
go build ./cmd/lore
```
And verify against a **disposable clone** of `~/lore-brief` (never mutating the real repo during development):
1. Run `lore --repo <clone> recall --text "agentic memory recall consolidation"` and `"Dynamics GP BC migration wedge status"` and verify dated source metadata (`0` undated source hits), per-lane abstention on out-of-corpus probes, and clean page recall.
2. Run `lore --repo <clone> impact <recent-source-id>` and verify `IntegratedPages`, `CitingPages`, and `DownstreamPages`.
3. Confirm HTTP MCP (`internal/mcpserver/http_test.go`) exposes **zero** new knowledge tools.
4. Leave changes clean for review (or summarize exact metrics & baseline diffs from `eval/recall` before committing).
