# Lore

Lore is a private, deterministic personal-knowledge layer backed by Markdown
and Git. It preserves exact raw source material, finds and reads evidence,
validates repository integrity, applies reviewed synthesized-page transactions
as recoverable exact-path Git commits, and can accelerate lexical retrieval
with a disposable local SQLite FTS5 index.

The Markdown knowledge repository is authoritative. Search results, runtime state, agent sessions, and future adapters are replaceable.

> Raw source material is append-oriented and preserved. Synthesized pages are mutable. Git records both.

Lore does not call an LLM, answer natural-language questions, maintain a
canonical database, or generate pages autonomously. Its index is derived and
safely rebuildable from Markdown. v0.4 can expose bounded operations through
local stdio or authenticated stateless Streamable HTTP using the official MCP
SDK. An agent such as Codex or Claude Code remains a separate client and
disclosure boundary.

## Requirements and installation

Building requires Go 1.26 and Git. The installed Lore binary requires Git for
Git-backed operations and has no external SQLite or CGo runtime requirement.

```bash
make check
make test-race
make build
sudo install -m 0755 lore /usr/local/bin/lore
```

`make build` injects the current commit and UTC build time. Override its defaults for a release build:

```bash
make build VERSION=0.4.0 COMMIT="$(git rev-parse HEAD)" BUILD_DATE=2026-07-29T00:00:00Z
```

Development builds made with `go build ./cmd/lore` safely report `0.4.0-dev`,
`unknown`, and `unknown`.

## Five-minute quickstart

Initialize a separate knowledge repository:

```bash
lore init "$HOME/lore-home"
```

In a clone shared through Git with another agent or machine, begin each
writable session with one fail-closed synchronization operation:

```bash
lore --repo "$HOME/lore-home" preflight --sync --json
```

It checks local safety, fetches once, fast-forwards only when strictly behind,
and reconciles the derived index. See the [CLI reference](docs/cli.md#preflight)
for blocker behavior and the optional deep audit.

Capture exact source bytes through stdin. Stdin is preferred for private material because `--text` values may appear in shell history or process listings.

```bash
printf '%s' 'Project Foo should remain deployable without Kubernetes.' \
  | lore --repo "$HOME/lore-home" capture \
      --kind user_statement \
      --origin codex \
      --json
```

Use the returned source ID or path with `read`, and search for lexical evidence:

```bash
lore --repo "$HOME/lore-home" search deploy Foo Kubernetes
lore --repo "$HOME/lore-home" read src_01ARZ3NDEKTSV4RRFFQ69G5FAV --lines 1:120
lore --repo "$HOME/lore-home" lint
lore --repo "$HOME/lore-home" recent --limit 20
```

To use the same operations from an MCP client, start with a local query-only
profile:

```bash
codex mcp add lore -- \
  /usr/local/bin/lore mcp stdio \
  --repo "$HOME/lore-home" --profile local-query
```

See [the MCP guide](docs/mcp.md) for current Codex and Claude Code stdio and
remote HTTP configurations, permissions, resources, and troubleshooting.

Search works directly from Markdown. To add the optional derived index:

```bash
lore --repo "$HOME/lore-home" index build
lore --repo "$HOME/lore-home" index status --verify
lore --repo "$HOME/lore-home" search deploy --backend auto
```

For normal page maintenance, prepare a strict transaction request, preview its complete diff and prospective lint result, then commit the exact preview using its returned digest:

```bash
lore --repo "$HOME/lore-home" preview --input request.json --json
lore --repo "$HOME/lore-home" commit tx_01ARZ3NDEKTSV4RRFFQ69G5FAV \
  --preview-digest sha256:0123456789abcdef... --json
```

The request can create, patch, update, or delete direct children of `pages/`
and can update supported source metadata. Exact revision-guarded patches are
useful for small localized edits; whole-page updates remain available for broad
rewrites. Preview never changes canonical files or
Git. A changed branch, HEAD, target revision, target Git status, artifact, or
digest is a conflict; re-read the current documents and make a new preview
rather than forcing it. Keep preview and commit on the same interface and
actor: CLI uses `local-cli`, while each MCP principal is separate.

## Commands

Every data-returning command supports `--json`, and every JSON response contains `"schema_version": 1`.

### Initialize

```bash
lore init [PATH] [--no-git] [--json]
```

`init` creates the repository contract without overwriting existing files. Unless `--no-git` is used, it initializes a `main` branch and makes an initial commit when Git author identity is available.

### Capture

```bash
printf '%s' 'exact bytes' | lore --repo PATH capture \
  --kind user_statement --origin codex --sensitivity normal \
  --tag project-foo --json

lore --repo PATH capture --kind note --origin import \
  --file ./note.md --sensitivity sensitive --no-commit
```

Every capture requires an explicit `--sensitivity`; Lore does not infer one or
default to `normal`. `--text`, `--file`, and piped stdin are mutually exclusive
input sources. Capture preserves input bytes without trimming, newline
insertion, newline conversion, Unicode normalization, or Markdown escaping.
Use `--allow-empty` for an intentional empty body. `--push` and `--no-push`
override repository push configuration.

### Search

```bash
lore --repo PATH search 'Project Foo'
lore --repo PATH search deployment --scope pages --kind project \
  --backend auto --matching auto --include-sensitivity normal --limit 25 --json
```

Search is deterministic Unicode-aware lexical ranking over current Markdown.
The default `auto` backend uses a fresh compatible index when it can preserve
the filesystem semantics and otherwise falls back safely. `index` requires a
usable index; `filesystem` bypasses it. Results contain evidence metadata, a
best-line snippet, Lore URI, line range, score, and SHA-256 revision. Search
rewards exact phrases, exact metadata/body terms, rarer terms, and distinct
query-term coverage while bounding repeated body occurrences. It never
synthesizes an answer or mutates canonical knowledge.

The default adaptive matching mode typo-expands only longer query terms absent
from the authorized filtered corpus. `--matching lexical` disables expansion;
`--matching fuzzy` expands every eligible term for a deliberate broader pass.
Fuzzy results identify the exact correction and edit distance so an agent can
judge the evidence rather than treating a silent spell correction as fact.

Agents should treat retrieval as a short loop: start with automatic matching,
inspect snippets and read likely documents, then retry weak searches with a few
distinctive terms learned from the evidence and useful metadata filters. Use
explicit fuzzy matching for uncertain spelling and lexical matching for exact
verification; never infer absence from one zero-result query. An authorized
local agent may also search the authoritative `pages/` and `sources/` Markdown
with `rg` when that is simpler than an API round trip.

MCP clients can use `lore_read_many` to fetch a selective ordered batch of up
to eight likely documents in one tool call. Per-item line and byte limits plus
an aggregate response limit preserve the same bounded-read model; authorization
and not-found masking apply to every item.

The repository includes a deterministic agent-retrieval evaluation corpus,
graded query suite, and checked-in behavioral baseline. Run
`make eval-retrieval` before and after changing search. See
[`eval/retrieval/README.md`](eval/retrieval/README.md) for metrics, fixture
conventions, and the intentional baseline-update workflow.

### Read

```bash
lore --repo PATH read pages/project-foo.md
lore --repo PATH read page_project_foo --lines 10:40 --json
```

A reference may be an exact managed path, document ID, filename stem, page title, or page alias, in that priority order. Ambiguous references fail with candidate paths. Human-mode content is written unchanged to stdout; its identifying header goes to stderr.

### Page references

```bash
lore --repo PATH references page_project_foo
lore --repo PATH references pages/project-foo.md --json
```

Reference discovery separates live backlinks in synthesized pages from
historical links in immutable source bodies and additive source-integration
records. Inspect it before changing a page path or ID, consolidating pages, or
deleting a page. Structural maintenance belongs in one atomic preview that
repairs every live page backlink; historical source links remain exact.

### Lint

```bash
lore --repo PATH lint
lore --repo PATH lint --json
```

Lint validates configuration, structure, UTF-8, frontmatter, global IDs,
page-name ambiguity, source hashes and paths, synthesized-page relative
Markdown links, and selected Git state. It also warns when an existing derived index is unhealthy,
tracked, symlinked, or too broadly readable. Derived warnings do not invalidate
otherwise-valid canonical Markdown. Findings are deterministic. Errors return
exit code 1; warnings do not.

### Preview and commit

```bash
lore --repo PATH preview [--input PATH|-] [--json]
lore --repo PATH commit TRANSACTION_ID \
  --preview-digest sha256:... [--push | --no-push] [--json]
```

`preview` accepts a bounded schema-version-1 JSON request from a file or non-terminal stdin. It validates exact target revisions, constructs resulting bytes in memory, runs full lint over that prospective view, generates a full unified diff, and stores a private proposal under `.lore/transactions/`. A lint-invalid preview returns exit code 1 and is not persisted as committable.

`commit` revalidates every artifact and precondition, writes a durable recovery journal, applies exact bytes, lints the real tree, and creates one Git commit containing every and only the transaction paths. Unrelated staged and unstaged changes remain untouched. Repeating a successful commit is idempotent.

Commit subjects are retained in Git. Keep transaction `message` values short and descriptive; never put private source text, medical details, credentials, or other unnecessary sensitive content in them.

### Transaction inspection

```bash
lore --repo PATH transaction list [--status STATUS] [--limit N] [--json]
lore --repo PATH transaction show TRANSACTION_ID [--diff] [--json]
lore --repo PATH transaction discard TRANSACTION_ID [--json]
lore --repo PATH transaction prune \
  --older-than 30d [--limit N] [--dry-run] [--json]
```

Inspection verifies stored hashes before returning metadata. Discard is allowed only for previewed or failed transactions; it removes content, diff, and full lint artifacts while retaining a metadata receipt and lint summary.

Prune is an explicit local maintenance operation for old committed
transactions. It proves that each commit remains reachable with the exact
recorded paths and present bytes or absent deletions, then removes content,
diff, and full lint payloads while retaining proposal, state, and retention receipts. Start with
`--dry-run`; there is no repository-configured automatic retention policy.

### Recovery

```bash
lore --repo PATH recover [--json]
lore --repo PATH recover --rollback [--json]
lore --repo PATH recover --finalize [--json]
```

An active recovery journal blocks all content writers. Plain `recover` reports its durable phase and exact recommended action. Rollback first proves that every target is either original or Lore-applied and never overwrites an unexpected edit. Finalize changes no canonical files: it proves the exact direct-child Git commit and its blob hashes, reconciles transaction state, and removes the journal. See [the recovery guide](docs/recovery.md).

### Derived index

```bash
lore --repo PATH index build [--force] [--json]
lore --repo PATH index update [--json]
lore --repo PATH index status [--verify] [--json]
lore --repo PATH index clear [--json]
```

Build constructs and verifies a private temporary database before atomic
replacement. Update reconciles the current canonical scan in one verified SQL
transaction. Status classifies the index as missing, fresh, stale, uncertified,
building, corrupt, or incompatible. Clear removes only known derived files and
is idempotent.

Capture and transaction commit refresh an already-existing compatible index
after canonical durability and push handling. Refresh is best effort: failure
returns a warning but never undoes Markdown or Git. See [the index lifecycle
guide](docs/index.md).

### Recent

```bash
lore --repo PATH recent --limit 20
lore --repo PATH recent --all --json
```

By default, recent history includes only commits touching `pages/` or `sources/`. `--all` includes every repository commit. The command never contacts a remote.

### Single-writer commands

```bash
lore --repo PATH save -m "consolidate grant research"
lore --repo PATH catalog
printf '%s' "$FINDING" | lore --repo PATH recall
lore --repo PATH impact SOURCE_OR_PAGE
lore --repo PATH due
lore --repo PATH pending
lore --repo PATH health
lore --repo PATH prune-expired
```

A repository with one writer can skip transactions: edit pages directly and
run `save`, which sets `updated` dates, records which pages cite each source,
lints, and commits. `catalog` prints every page with its `summary`; `recall`
takes a passage of text as the cue and returns what the repository already
knows about it, with dates and lineage, or nothing when evidence is weak;
`impact` lists the pages to review when a source or page is corrected; `due` lists pages past their
`review_after` date; `pending` lists sources no page has absorbed; `health`
reports orphaned, stale, oversized, and unsummarized pages. See the
[CLI reference](docs/cli.md#single-writer-commands).

### Version

```bash
lore version
lore version --json
```

### MCP gateway

```bash
lore mcp stdio --repo PATH --profile local-full
lore mcp stdio --repo PATH --profile local-query
lore mcp check-config --config /etc/lore/mcp.yaml
lore mcp serve --config /etc/lore/mcp.yaml
```

Stdio uses a fixed local launcher profile. HTTP uses a strict external
configuration and independently authenticates every request with a protected
bearer-token file. Tool discovery and invocation are both permission-filtered;
direct unauthorized reads are masked as not found, and `local-only` content
never crosses HTTP. Neither transport exposes arbitrary shell, Git, SQL, or
filesystem operations.

## Sources and pages

Sources live at `sources/YYYY/MM/src_<ULID>-<kind>.md`. Their body is the exact
captured input, and `raw_sha256` protects it against later modification. Source
bodies are immutable by policy; corrections are new captures. Revision-guarded
transactions may update integration metadata or correct a source sensitivity
without changing its body.

Pages are flat files under `pages/`. They are mutable synthesis maintained by a human or agent, with stable IDs and citations to sources. Git records page evolution. See [the data model](docs/data-model.md) for both schemas.

## Repository selection and configuration

Commands resolve the knowledge repository in this order:

1. `--repo PATH`
2. `LORE_REPO`
3. Walk upward from the current directory to the first `lore.yaml`
4. Otherwise fail with an actionable error

`lore init` instead uses its positional path, or the current directory.

The v0.4 knowledge-repository configuration remains schema version 1 and
strict:

```yaml
version: 1

git:
  auto_commit_captures: true
  auto_push_captures: false
  auto_push_transactions: false
  remote: origin
  require_push: false

capture:
  max_bytes: 4194304

index:
  backend: auto
  auto_refresh_existing: true
  candidate_multiplier: 20
  minimum_candidates: 200
  maximum_candidates: 2000
```

Unknown configuration keys are rejected. Capture and transaction commits preserve unrelated staged or working-tree changes. A transaction push failure never rolls back its local commit. Optional push failure is a warning; when `require_push` is true, it returns exit code 3 while reporting that the canonical update is safely committed locally.

Git invocations are noninteractive and sanitized, with 30-second local and
two-minute push deadlines. Lore disables repository hooks and other common
execution extensions and rejects active Git content filters on managed paths.
Configure an unlocked SSH deploy key or agent, or a trusted noninteractive
HTTPS credential helper, before enabling push. See
[configuration.md](docs/configuration.md#git) for the supported environment
and authentication contract.

The `index` block is optional and receives the displayed defaults. Existing
v0.2 repositories therefore work without configuration edits. Strict v0.2
binaries reject the new block; omit it during mixed-version use. The complete
field and bound reference is in [configuration.md](docs/configuration.md).

HTTP MCP configuration is deliberately separate from `lore.yaml`; a knowledge
repository cannot grant itself network access or permissions. Start with
[the Tailscale Serve example](docs/examples/mcp-tailscale-serve.yaml) for the
recommended private deployment, or the
[loopback example](docs/examples/mcp-loopback.yaml) with the
[Caddyfile](docs/examples/Caddyfile) for a custom domain. Read the
[deployment guide](docs/deployment.md) before enabling either edge.

## Backup and security

Back up both the current knowledge repository and its Git history. A remote can provide another copy, but remote hosting is a separate disclosure boundary and is not configured by `lore init`.

Lore does not encrypt data. Filesystem permissions and the Unix account remain
the local access boundary. The local index may contain every sensitivity level,
Git can retain deleted content indefinitely, and an MCP client/model is a
separate disclosure boundary. Read [the security guide](docs/security.md)
before storing sensitive material.

## Current limitations

Lore intentionally has no semantic/vector search, authoritative database,
arbitrary file-write command, source-body edit, automatic
synthesis, URL fetching, import pipeline, web interface, server-side LLM call,
OAuth provider, multi-repository routing, encryption, secret manager, or
automatic transaction-retention policy. The HTTP gateway has configured
principals, not a general multi-user account system. Hosted ChatGPT
availability is not promised because its networking, authentication,
connector, and workspace support are independent of Lore.

There is no single-purpose rename command. Page reorganization uses the generic
atomic transaction primitives: create or rekey a replacement, update live
backlinks, optionally add successor source-integration IDs, and delete the old
page. Transaction artifacts and the search index are derived state and can
contain private document bytes. Use explicit transaction pruning to compact old
committed payloads; it is not secure erasure and does not alter Git or backups.
Markdown and Git remain authoritative. See the [v0.4 release
notes](docs/release-notes-v0.4.0.md), [MCP guide](docs/mcp.md), and
[dependency audit](docs/dependencies.md).
