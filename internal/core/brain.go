package core

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"lore/internal/catalog"
	"lore/internal/config"
	"lore/internal/docs"
	"lore/internal/lint"
	"lore/internal/lock"
	"lore/internal/markdownlink"
	"lore/internal/recall"
)

// The operations in this file support a single-writer repository whose owner
// edits pages directly and wants accumulated knowledge surfaced without
// composing queries: an always-current catalog, cue-driven recall, review
// dates, an integration backlog, and a structural health report. They apply no
// sensitivity filtering, so adapters must expose them only to local callers
// with access to every sensitivity.

const (
	DefaultHealthMaxBytes  = config.DefaultHealthMaxPageBytes
	DefaultHealthStaleDays = config.DefaultHealthStaleDays
	DefaultPendingLimit    = 200
	MaximumPendingLimit    = 5000
	pendingSnippetLimit    = 160
	// maximumOpenConflicts is how many conflict blocks one page may carry
	// before Health suggests resolving some.
	maximumOpenConflicts = 3
)

type pageNode struct {
	document *docs.Document
	// outbound and inbound hold page paths; sources holds cited source paths.
	outbound []string
	inbound  []string
	sources  []string
	// successorOf holds the paths of pages whose superseded_by names this one.
	successorOf []string
}

type knowledgeGraph struct {
	documents []*docs.Document
	pages     map[string]*pageNode
	pagePaths []string
	// pageByID maps a page ID to its path.
	pageByID map[string]string
	sources  map[string]*docs.Document
	// citedBy maps a source path to the IDs of pages that link to it.
	citedBy  map[string][]string
	warnings []catalog.Warning
}

func (s *Service) scanGraph(ctx context.Context) (*knowledgeGraph, error) {
	if s == nil || s.Repo == nil {
		return nil, NewError(ExitRuntime, "service_unavailable", "repository service is not fully configured")
	}
	scanned, warnings, err := catalog.Scan(ctx, s.Repo, false)
	if err != nil {
		apiErr := NewError(ExitRuntime, "catalog_scan_failed", "could not scan managed documents")
		apiErr.Cause = err
		return nil, apiErr
	}
	graph := &knowledgeGraph{
		documents: scanned.Documents,
		pages:     map[string]*pageNode{},
		pageByID:  map[string]string{},
		sources:   map[string]*docs.Document{},
		citedBy:   map[string][]string{},
		warnings:  warnings,
	}
	for _, document := range scanned.Documents {
		if document.Page != nil {
			graph.pages[document.Path] = &pageNode{document: document}
			graph.pagePaths = append(graph.pagePaths, document.Path)
		} else if document.Source != nil {
			graph.sources[document.Path] = document
		}
	}
	sort.Strings(graph.pagePaths)
	for _, path := range graph.pagePaths {
		if id := graph.pages[path].document.Page.ID; graph.pageByID[id] == "" {
			graph.pageByID[id] = path
		}
	}
	for _, path := range graph.pagePaths {
		node := graph.pages[path]
		if successor, ok := graph.pageByID[node.document.Page.SupersededBy]; ok && successor != path {
			graph.pages[successor].successorOf = append(graph.pages[successor].successorOf, path)
		}
		seen := map[string]bool{path: true}
		for _, line := range strings.Split(string(node.document.Body), "\n") {
			for _, destination := range markdownlink.Destinations(line) {
				target, local := localLinkTarget(s.Repo, path, destination)
				if !local || seen[target] {
					continue
				}
				seen[target] = true
				if other, ok := graph.pages[target]; ok {
					node.outbound = append(node.outbound, target)
					other.inbound = append(other.inbound, path)
				} else if _, ok := graph.sources[target]; ok {
					node.sources = append(node.sources, target)
					graph.citedBy[target] = append(graph.citedBy[target], node.document.Page.ID)
				}
			}
		}
		sort.Strings(node.outbound)
		sort.Strings(node.sources)
	}
	for _, node := range graph.pages {
		sort.Strings(node.inbound)
	}
	return graph, nil
}

func (g *knowledgeGraph) pending(path string) bool {
	source := g.sources[path]
	return source != nil && source.Source.IntegratedAt == "" && len(g.citedBy[path]) == 0
}

func (g *knowledgeGraph) pendingCount() int {
	count := 0
	for path := range g.sources {
		if g.pending(path) {
			count++
		}
	}
	return count
}

func pageCurrent(page *docs.Page) bool {
	return page.Status == "active" || page.Status == "inactive"
}

func (s *Service) today() string {
	clock := s.Clock
	if clock == nil {
		clock = RealClock{}
	}
	return clock.Now().Format("2006-01-02")
}

func validISODate(value string) bool {
	parsed, err := time.Parse("2006-01-02", value)
	return err == nil && parsed.Format("2006-01-02") == value
}

// Catalog

type CatalogOptions struct {
	Kind string
	// All includes archived and superseded pages.
	All bool
}

type CatalogEntry struct {
	Path         string   `json:"path"`
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Updated      string   `json:"updated"`
	ReviewAfter  string   `json:"review_after,omitempty"`
	ExpiresAfter string   `json:"expires_after,omitempty"`
	Summary      string   `json:"summary"`
	Aliases      []string `json:"aliases"`
	Tags         []string `json:"tags"`
	Links        []string `json:"links"`
	InboundLinks int      `json:"inbound_links"`
	CitedSources int      `json:"cited_sources"`
	Bytes        int      `json:"bytes"`
}

type CatalogResult struct {
	SchemaVersion  int               `json:"schema_version"`
	Pages          []CatalogEntry    `json:"pages"`
	SourceCount    int               `json:"source_count"`
	PendingSources int               `json:"pending_sources"`
	Warnings       []catalog.Warning `json:"warnings"`
}

// Catalog returns one entry per page, ordered by kind and then title, so a
// reader can hold the repository's whole table of contents at once.
func (s *Service) Catalog(ctx context.Context, options CatalogOptions) (CatalogResult, error) {
	result := CatalogResult{SchemaVersion: SchemaVersion, Pages: []CatalogEntry{}, Warnings: []catalog.Warning{}}
	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	result.Warnings = graph.warnings
	result.SourceCount = len(graph.sources)
	result.PendingSources = graph.pendingCount()
	for _, path := range graph.pagePaths {
		node := graph.pages[path]
		page := node.document.Page
		if options.Kind != "" && page.Kind != options.Kind {
			continue
		}
		if !options.All && !pageCurrent(page) {
			continue
		}
		result.Pages = append(result.Pages, catalogEntry(graph, node))
	}
	sort.SliceStable(result.Pages, func(i, j int) bool {
		left, right := result.Pages[i], result.Pages[j]
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if !strings.EqualFold(left.Title, right.Title) {
			return strings.ToLower(left.Title) < strings.ToLower(right.Title)
		}
		return left.Path < right.Path
	})
	return result, nil
}

func catalogEntry(graph *knowledgeGraph, node *pageNode) CatalogEntry {
	page := node.document.Page
	links := make([]string, 0, len(node.outbound))
	for _, target := range node.outbound {
		links = append(links, graph.pages[target].document.Page.ID)
	}
	return CatalogEntry{
		Path:         node.document.Path,
		ID:           page.ID,
		Title:        page.Title,
		Kind:         page.Kind,
		Status:       page.Status,
		Updated:      string(page.Updated),
		ReviewAfter:  string(page.ReviewAfter),
		ExpiresAfter: string(page.ExpiresAfter),
		Summary:      strings.TrimSpace(page.Summary),
		Aliases:      append([]string{}, page.Aliases...),
		Tags:         append([]string{}, page.Tags...),
		Links:        links,
		InboundLinks: len(node.inbound),
		CitedSources: len(node.sources),
		Bytes:        len(node.document.Data),
	}
}

// Due

type DueResult struct {
	SchemaVersion int               `json:"schema_version"`
	AsOf          string            `json:"as_of"`
	Pages         []CatalogEntry    `json:"pages"`
	Warnings      []catalog.Warning `json:"warnings"`
}

// Due lists current pages whose review_after date is on or before asOf
// (default: today in the local timezone), earliest first.
func (s *Service) Due(ctx context.Context, asOf string) (DueResult, error) {
	result := DueResult{SchemaVersion: SchemaVersion, Pages: []CatalogEntry{}, Warnings: []catalog.Warning{}}
	if asOf == "" {
		asOf = s.today()
	} else if !validISODate(asOf) {
		return result, NewError(ExitUsage, "invalid_date", "--as-of must be an ISO YYYY-MM-DD date")
	}
	result.AsOf = asOf
	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	result.Warnings = graph.warnings
	for _, path := range graph.pagePaths {
		node := graph.pages[path]
		page := node.document.Page
		if page.ReviewAfter == "" || !pageCurrent(page) || string(page.ReviewAfter) > asOf {
			continue
		}
		result.Pages = append(result.Pages, catalogEntry(graph, node))
	}
	sort.SliceStable(result.Pages, func(i, j int) bool {
		if result.Pages[i].ReviewAfter != result.Pages[j].ReviewAfter {
			return result.Pages[i].ReviewAfter < result.Pages[j].ReviewAfter
		}
		return result.Pages[i].Path < result.Pages[j].Path
	})
	return result, nil
}

// Pending

type PendingOptions struct {
	Kind  string
	Limit int
}

type PendingSource struct {
	Path       string   `json:"path"`
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	CapturedAt string   `json:"captured_at"`
	Origin     string   `json:"origin"`
	OriginRef  string   `json:"origin_ref,omitempty"`
	Tags       []string `json:"tags"`
	Bytes      int      `json:"bytes"`
	Snippet    string   `json:"snippet"`
}

type PendingResult struct {
	SchemaVersion int               `json:"schema_version"`
	Total         int               `json:"total"`
	Sources       []PendingSource   `json:"sources"`
	Warnings      []catalog.Warning `json:"warnings"`
}

// Pending lists sources that no page cites and that carry no integration
// record, oldest first: the backlog of evidence not yet consolidated.
func (s *Service) Pending(ctx context.Context, options PendingOptions) (PendingResult, error) {
	result := PendingResult{SchemaVersion: SchemaVersion, Sources: []PendingSource{}, Warnings: []catalog.Warning{}}
	if options.Limit <= 0 {
		options.Limit = DefaultPendingLimit
	}
	if options.Limit > MaximumPendingLimit {
		return result, NewError(ExitUsage, "invalid_limit", fmt.Sprintf("--limit must be between 1 and %d", MaximumPendingLimit))
	}
	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	result.Warnings = graph.warnings
	paths := make([]string, 0, len(graph.sources))
	for path, document := range graph.sources {
		if graph.pending(path) && (options.Kind == "" || document.Source.Kind == options.Kind) {
			paths = append(paths, path)
		}
	}
	// Source paths embed a date partition and a ULID, so path order is capture order.
	sort.Strings(paths)
	result.Total = len(paths)
	if len(paths) > options.Limit {
		paths = paths[:options.Limit]
	}
	for _, path := range paths {
		document := graph.sources[path]
		source := document.Source
		result.Sources = append(result.Sources, PendingSource{
			Path:       path,
			ID:         source.ID,
			Kind:       source.Kind,
			CapturedAt: string(source.CapturedAt),
			Origin:     source.Origin,
			OriginRef:  source.OriginRef,
			Tags:       append([]string{}, source.Tags...),
			Bytes:      len(document.Body),
			Snippet:    firstLineSnippet(document.Body),
		})
	}
	return result, nil
}

func firstLineSnippet(body []byte) string {
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > pendingSnippetLimit {
			return string(runes[:pendingSnippetLimit]) + "…"
		}
		return line
	}
	return ""
}

// Integrate

type IntegrateResult struct {
	SchemaVersion int      `json:"schema_version"`
	IntegratedAt  string   `json:"integrated_at"`
	Sources       []string `json:"sources"`
	Into          []string `json:"into"`
}

// Integrate records that sources have been processed, optionally naming the
// pages that absorbed them. It rewrites only source frontmatter in the working
// tree; Save commits the change. Use it for sources that were read and yielded
// nothing worth citing, since Save stamps cited sources automatically.
func (s *Service) Integrate(ctx context.Context, references, pageReferences []string) (result IntegrateResult, returnErr error) {
	result = IntegrateResult{SchemaVersion: SchemaVersion, Sources: []string{}, Into: []string{}}
	if s == nil || s.Repo == nil {
		return result, NewError(ExitRuntime, "service_unavailable", "repository service is not fully configured")
	}
	if len(references) == 0 {
		return result, NewError(ExitUsage, "source_required", "at least one source reference is required")
	}
	now := s.Clock.Now().UTC()
	release, apiErr := s.lockForWrite(ctx, "integrate", now, &returnErr)
	if apiErr != nil {
		return result, apiErr
	}
	defer release()

	scanned, _, err := catalog.Scan(ctx, s.Repo, false)
	if err != nil {
		apiErr := NewError(ExitRuntime, "catalog_scan_failed", "could not scan managed documents")
		apiErr.Cause = err
		return result, apiErr
	}
	pageIDs, apiErr := s.integrationPageIDs(scanned, pageReferences)
	if apiErr != nil {
		return result, apiErr
	}
	targets := make([]*docs.Document, 0, len(references))
	for _, reference := range references {
		document, err := scanned.Resolve(s.Repo, reference)
		if err != nil {
			return result, referenceResolutionError(reference, err)
		}
		if document.Source == nil {
			return result, NewError(ExitValidation, "source_required", "only captured sources can be marked integrated")
		}
		targets = append(targets, document)
	}
	return s.stampSources(result, targets, now, pageIDs)
}

type IntegrateBeforeOptions struct {
	// Before is an ISO date; only sources captured on an earlier UTC date match.
	Before string
	// Kind optionally restricts the match to one source kind.
	Kind string
	// Into optionally names the pages that absorbed the sources.
	Into []string
}

// IntegrateBefore clears the pending backlog older than a date in one step.
// Like Integrate, it leaves the change uncommitted. With no matching source it
// succeeds, changes nothing, and reports no integration time.
func (s *Service) IntegrateBefore(ctx context.Context, options IntegrateBeforeOptions) (result IntegrateResult, returnErr error) {
	result = IntegrateResult{SchemaVersion: SchemaVersion, Sources: []string{}, Into: []string{}}
	if s == nil || s.Repo == nil || s.Clock == nil {
		return result, NewError(ExitRuntime, "service_unavailable", "repository service is not fully configured")
	}
	if !validISODate(options.Before) {
		return result, NewError(ExitUsage, "invalid_date", "--before must be an ISO YYYY-MM-DD date")
	}
	now := s.Clock.Now().UTC()
	release, apiErr := s.lockForWrite(ctx, "integrate", now, &returnErr)
	if apiErr != nil {
		return result, apiErr
	}
	defer release()

	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	pageIDs, apiErr := s.integrationPageIDs(catalog.Catalog{Documents: graph.documents}, options.Into)
	if apiErr != nil {
		return result, apiErr
	}
	targets := []*docs.Document{}
	for path, document := range graph.sources {
		if !graph.pending(path) || (options.Kind != "" && document.Source.Kind != options.Kind) {
			continue
		}
		captured, err := time.Parse(time.RFC3339, string(document.Source.CapturedAt))
		if err != nil || captured.UTC().Format("2006-01-02") >= options.Before {
			continue
		}
		targets = append(targets, document)
	}
	if len(targets) == 0 {
		result.Into = pageIDs
		return result, nil
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].Path < targets[j].Path })
	return s.stampSources(result, targets, now, pageIDs)
}

func (s *Service) integrationPageIDs(scanned catalog.Catalog, references []string) ([]string, *APIError) {
	pageIDs := []string{}
	for _, reference := range references {
		document, err := scanned.Resolve(s.Repo, reference)
		if err != nil {
			return nil, referenceResolutionError(reference, err)
		}
		if document.Page == nil {
			return nil, NewError(ExitValidation, "page_required", "--into must name a synthesized page")
		}
		pageIDs = append(pageIDs, document.Page.ID)
	}
	return pageIDs, nil
}

func (s *Service) stampSources(result IntegrateResult, targets []*docs.Document, now time.Time, pageIDs []string) (IntegrateResult, error) {
	for _, document := range targets {
		if apiErr := s.stampSource(document, now, pageIDs); apiErr != nil {
			return result, apiErr
		}
		result.Sources = append(result.Sources, document.Path)
	}
	result.IntegratedAt = now.Format(time.RFC3339Nano)
	result.Into = pageIDs
	return result, nil
}

func (s *Service) stampSource(document *docs.Document, now time.Time, pageIDs []string) *APIError {
	updated, err := docs.MarkSourceIntegrated(document.Path, document.Data, now, pageIDs)
	if err != nil {
		apiErr := NewError(ExitValidation, "source_update_failed", "could not update source integration metadata")
		apiErr.Details = map[string]any{"path": document.Path}
		apiErr.Cause = err
		return apiErr
	}
	if err := s.Repo.AtomicApply(document.Path, updated, document.Data, true); err != nil {
		apiErr := NewError(ExitRuntime, "source_write_failed", "could not write source integration metadata")
		apiErr.Details = map[string]any{"path": document.Path}
		apiErr.Cause = err
		return apiErr
	}
	return nil
}

func (s *Service) lockForWrite(ctx context.Context, command string, now time.Time, returnErr *error) (func(), *APIError) {
	handle, apiErr := s.acquireWriteLock(ctx, command, now)
	if apiErr != nil {
		return nil, apiErr
	}
	if apiErr := s.requireNoRecovery(); apiErr != nil {
		_ = handle.Release()
		return nil, apiErr
	}
	return func() {
		if releaseErr := handle.Release(); releaseErr != nil && *returnErr == nil {
			apiErr := NewError(ExitRuntime, "lock_release_failed", command+" completed but the repository write lock could not be released")
			apiErr.Details = map[string]any{"lock_path": lock.Path(s.Repo.Root)}
			apiErr.Cause = releaseErr
			*returnErr = apiErr
		}
	}, nil
}

// Save

type SaveOptions struct {
	Message string
}

type SaveResult struct {
	SchemaVersion  int         `json:"schema_version"`
	Committed      bool        `json:"committed"`
	Commit         string      `json:"commit"`
	Paths          []string    `json:"paths"`
	UpdatedBumped  []string    `json:"updated_bumped"`
	SourcesStamped []string    `json:"sources_stamped"`
	Lint           lint.Result `json:"lint"`
	Warnings       []string    `json:"warnings"`
}

// Save is the single-writer alternative to preview and commit. The owner edits
// pages directly; Save then makes the working tree consistent and commits it:
//
//  1. every page whose content differs from HEAD gets today's UTC updated date
//     if its own date is older;
//  2. every source cited by a page is stamped integrated into the citing pages;
//  3. full lint runs, and any error stops the save with nothing committed;
//  4. all changes under pages/ and sources/ become one Git commit.
//
// Files outside pages/ and sources/ are never staged.
func (s *Service) Save(ctx context.Context, options SaveOptions) (result SaveResult, returnErr error) {
	result = SaveResult{
		SchemaVersion:  SchemaVersion,
		Paths:          []string{},
		UpdatedBumped:  []string{},
		SourcesStamped: []string{},
		Lint:           lint.Result{SchemaVersion: 1, Valid: true, Findings: []lint.Finding{}},
		Warnings:       []string{},
	}
	if s == nil || s.Repo == nil || s.Clock == nil {
		return result, NewError(ExitRuntime, "service_unavailable", "save service is not fully configured")
	}
	message := strings.TrimSpace(options.Message)
	if strings.ContainsAny(message, "\n\r\x00") {
		return result, NewError(ExitUsage, "invalid_message", "save message must be a single line")
	}
	isRepository, err := s.TxGit.IsRepository(ctx, s.Repo.Root)
	if err != nil || !isRepository {
		apiErr := NewError(ExitValidation, "git_required", "save requires a Git-backed Lore repository")
		apiErr.Cause = err
		return result, apiErr
	}
	now := s.Clock.Now().UTC()
	release, apiErr := s.lockForWrite(ctx, "save", now, &returnErr)
	if apiErr != nil {
		return result, apiErr
	}
	defer release()

	managed := []string{"pages", "sources"}
	changes, err := s.TxGit.Changes(ctx, s.Repo.Root, managed)
	if err != nil {
		return result, saveGitError("could not inspect working-tree changes", err)
	}
	head, hasHead, err := s.TxGit.HeadOptional(ctx, s.Repo.Root)
	if err != nil {
		return result, saveGitError("could not resolve HEAD", err)
	}
	today := now.Format("2006-01-02")
	for _, change := range changes {
		if !strings.HasPrefix(change.Path, "pages/") || !strings.HasSuffix(change.Path, ".md") {
			continue
		}
		bumped, apiErr := s.bumpUpdated(ctx, change.Path, head, hasHead, today)
		if apiErr != nil {
			return result, apiErr
		}
		if bumped {
			result.UpdatedBumped = append(result.UpdatedBumped, change.Path)
		}
	}

	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	sourcePaths := make([]string, 0, len(graph.citedBy))
	for path := range graph.citedBy {
		sourcePaths = append(sourcePaths, path)
	}
	sort.Strings(sourcePaths)
	for _, path := range sourcePaths {
		document := graph.sources[path]
		missing := []string{}
		for _, pageID := range graph.citedBy[path] {
			if !containsString(document.Source.IntegratedInto, pageID) && !containsString(missing, pageID) {
				missing = append(missing, pageID)
			}
		}
		if len(missing) == 0 {
			continue
		}
		if apiErr := s.stampSource(document, now, missing); apiErr != nil {
			return result, apiErr
		}
		result.SourcesStamped = append(result.SourcesStamped, path)
	}

	lintResult, err := s.Lint(ctx)
	if err != nil {
		return result, err
	}
	// Save is about to commit every managed change and refresh the index, so
	// warnings that a source is uncommitted or the index is stale are expected
	// here and would only be noise.
	lintResult.Findings, lintResult.Warnings = withoutFinding(lintResult.Findings, "uncommitted_source_change", "index_stale")
	result.Lint = lintResult
	if lintResult.Errors > 0 {
		apiErr := NewError(ExitValidation, "lint_failed", fmt.Sprintf("save stopped: lint reported %d error(s); nothing was committed", lintResult.Errors))
		apiErr.Details = map[string]any{"errors": lintResult.Errors}
		return result, apiErr
	}

	changes, err = s.TxGit.Changes(ctx, s.Repo.Root, managed)
	if err != nil {
		return result, saveGitError("could not inspect working-tree changes", err)
	}
	if len(changes) == 0 {
		return result, nil
	}
	roots := []string{}
	for _, change := range changes {
		result.Paths = append(result.Paths, change.Path)
		root := strings.SplitN(change.Path, "/", 2)[0]
		if !containsString(roots, root) {
			roots = append(roots, root)
		}
	}
	sort.Strings(result.Paths)
	sort.Strings(roots)
	if message == "" {
		message = fmt.Sprintf("save: %d path(s)", len(result.Paths))
	}
	commit, err := s.TxGit.CommitPaths(ctx, s.Repo.Root, roots, message)
	if err != nil {
		return result, saveGitError("changes are intact in the working tree but the Git commit failed", err)
	}
	result.Committed = true
	result.Commit = commit
	result.Warnings = append(result.Warnings, s.bestEffortIndexRefresh(ctx)...)
	return result, nil
}

func withoutFinding(findings []lint.Finding, codes ...string) ([]lint.Finding, int) {
	kept := make([]lint.Finding, 0, len(findings))
	warnings := 0
	for _, finding := range findings {
		if containsString(codes, finding.Code) {
			continue
		}
		kept = append(kept, finding)
		if finding.Severity != lint.SeverityError {
			warnings++
		}
	}
	return kept, warnings
}

func saveGitError(message string, cause error) *APIError {
	apiErr := NewError(ExitRuntime, "git_failed", message)
	apiErr.Cause = cause
	return apiErr
}

// bumpUpdated sets a page's updated date to today when its content differs
// from HEAD and its own date is older. Unparseable pages are left for lint.
func (s *Service) bumpUpdated(ctx context.Context, path, head string, hasHead bool, today string) (bool, *APIError) {
	absolute, err := s.Repo.SafeContentPath(path)
	if err != nil {
		return false, nil
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		return false, nil // deleted pages have nothing to bump
	}
	current, err := docs.Parse(path, data)
	if err != nil || current.Page == nil || string(current.Page.Updated) >= today {
		return false, nil
	}
	if hasHead {
		previous, exists, err := s.TxGit.BlobAtCommitOptional(ctx, s.Repo.Root, head, path)
		if err != nil {
			return false, saveGitError("could not read the committed page", err)
		}
		if exists {
			if committed, err := docs.Parse(path, previous); err == nil && !docs.PageChangedExceptUpdated(committed, current) {
				return false, nil
			}
		}
	}
	updated, err := docs.SetPageUpdated(data, today)
	if err != nil {
		return false, nil
	}
	if err := s.Repo.AtomicApply(path, updated, data, true); err != nil {
		apiErr := NewError(ExitRuntime, "page_write_failed", "could not write the page updated date")
		apiErr.Details = map[string]any{"path": path}
		apiErr.Cause = err
		return false, apiErr
	}
	return true, nil
}

// Recall

type RecallOptions struct {
	PageLimit   int
	SourceLimit int
	MinScore    float64
	// Neighbors bounds linked pages added around the direct page matches.
	Neighbors int
	// NoSources and NoNeighbors omit those sections; a zero limit instead
	// selects its default.
	NoSources   bool
	NoNeighbors bool
	// All includes archived and superseded pages.
	All bool
}

const (
	DefaultRecallNeighbors = 4
	MaximumRecallCueBytes  = 1 << 20
)

// RecallMatch is one recalled page or source. Updated, the review and expiry
// fields, EvidenceThrough, SupersededBy, and the conflict fields describe
// pages; CapturedAt, Origin, and the integration fields describe sources.
type RecallMatch struct {
	Path     string   `json:"path"`
	ID       string   `json:"id"`
	Title    string   `json:"title,omitempty"`
	Kind     string   `json:"kind"`
	Status   string   `json:"status,omitempty"`
	Updated  string   `json:"updated,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Score    float64  `json:"score"`
	Mentions []string `json:"mentions"`
	Terms    []string `json:"terms"`
	Line     int      `json:"line"`
	Snippet  string   `json:"snippet"`

	ReviewAfter  string `json:"review_after,omitempty"`
	ReviewDue    bool   `json:"review_due,omitempty"`
	ExpiresAfter string `json:"expires_after,omitempty"`
	Expired      bool   `json:"expired,omitempty"`
	// EvidenceThrough is the latest UTC capture date among the cited sources.
	EvidenceThrough string           `json:"evidence_through,omitempty"`
	SupersededBy    string           `json:"superseded_by,omitempty"`
	OpenConflicts   int              `json:"open_conflicts,omitempty"`
	Conflicts       []RecallConflict `json:"conflicts,omitempty"`

	CapturedAt     string   `json:"captured_at,omitempty"`
	Origin         string   `json:"origin,omitempty"`
	IntegratedAt   string   `json:"integrated_at,omitempty"`
	IntegratedInto []string `json:"integrated_into,omitempty"`
}

// RecallConflict is an unresolved disagreement recorded on a recalled page.
type RecallConflict struct {
	Claim       string `json:"claim"`
	Line        int    `json:"line"`
	CurrentUse  string `json:"current_use,omitempty"`
	ReviewAfter string `json:"review_after,omitempty"`
}

type RecallNeighbor struct {
	Path    string `json:"path"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
	Via     string `json:"via"`
}

type RecallResult struct {
	SchemaVersion int `json:"schema_version"`
	// Abstained is true when the result holds no pages and no sources.
	Abstained bool `json:"abstained"`
	// PagesAbstained and SourcesAbstained report that no page or no source had
	// sufficient evidence. SourcesAbstained is false when sources matched but
	// the caller asked to omit them.
	PagesAbstained   bool              `json:"pages_abstained"`
	SourcesAbstained bool              `json:"sources_abstained"`
	CueTerms         []string          `json:"cue_terms"`
	Pages            []RecallMatch     `json:"pages"`
	Neighbors        []RecallNeighbor  `json:"neighbors"`
	Sources          []RecallMatch     `json:"sources"`
	Warnings         []catalog.Warning `json:"warnings"`
}

// Recall surfaces what the repository already holds about a passage of text.
// Abstained is true when nothing cleared the evidence threshold.
func (s *Service) Recall(ctx context.Context, cue string, options RecallOptions) (RecallResult, error) {
	result := RecallResult{
		SchemaVersion: SchemaVersion,
		CueTerms:      []string{},
		Pages:         []RecallMatch{},
		Neighbors:     []RecallNeighbor{},
		Sources:       []RecallMatch{},
		Warnings:      []catalog.Warning{},
	}
	if strings.TrimSpace(cue) == "" {
		return result, NewError(ExitUsage, "cue_required", "recall requires cue text")
	}
	if len(cue) > MaximumRecallCueBytes {
		return result, NewError(ExitValidation, "cue_too_large", fmt.Sprintf("recall cue exceeds %d bytes", MaximumRecallCueBytes))
	}
	for _, limit := range []int{options.PageLimit, options.SourceLimit, options.Neighbors} {
		if limit < 0 || limit > recall.MaximumLimit {
			return result, NewError(ExitUsage, "invalid_limit", fmt.Sprintf("recall limits must be between 0 and %d", recall.MaximumLimit))
		}
	}
	if options.MinScore <= 0 {
		options.MinScore = recall.DefaultMinScore
	}
	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	result.Warnings = graph.warnings
	documents := graph.documents
	if !options.All {
		documents = make([]*docs.Document, 0, len(graph.documents))
		for _, document := range graph.documents {
			if document.Page == nil || pageCurrent(document.Page) {
				documents = append(documents, document)
			}
		}
	}
	ranked := recall.Rank(documents, cue, recall.Options{
		PageLimit:   options.PageLimit,
		SourceLimit: options.SourceLimit,
		MinScore:    options.MinScore,
	})
	result.CueTerms = ranked.CueTerms
	result.PagesAbstained = len(ranked.Pages) == 0
	result.SourcesAbstained = len(ranked.Sources) == 0
	today := s.today()
	included := map[string]bool{}
	for _, hit := range ranked.Pages {
		included[hit.Document.Path] = true
		result.Pages = append(result.Pages, graph.recallMatch(hit, today))
	}
	if !options.NoSources {
		for _, hit := range ranked.Sources {
			result.Sources = append(result.Sources, graph.recallMatch(hit, today))
		}
	}
	neighbors := options.Neighbors
	if neighbors == 0 {
		neighbors = DefaultRecallNeighbors
	}
	if options.NoNeighbors {
		neighbors = 0
	}
	for _, hit := range ranked.Pages {
		node := graph.pages[hit.Document.Path]
		for _, target := range append(append([]string{}, node.outbound...), node.inbound...) {
			if len(result.Neighbors) >= neighbors {
				break
			}
			page := graph.pages[target].document.Page
			if included[target] || (!options.All && !pageCurrent(page)) {
				continue
			}
			included[target] = true
			result.Neighbors = append(result.Neighbors, RecallNeighbor{
				Path:    target,
				ID:      page.ID,
				Title:   page.Title,
				Kind:    page.Kind,
				Status:  page.Status,
				Summary: strings.TrimSpace(page.Summary),
				Via:     hit.Document.Page.ID,
			})
		}
	}
	result.Abstained = len(result.Pages) == 0 && len(result.Sources) == 0
	return result, nil
}

// recallMatch describes a hit with everything a reader needs to judge its age
// and lineage. It names related documents without checking their sensitivity,
// so it is only for callers that may read every sensitivity.
func (g *knowledgeGraph) recallMatch(hit recall.Hit, today string) RecallMatch {
	match := RecallMatch{
		Path:     hit.Document.Path,
		ID:       hit.Document.ID(),
		Kind:     hit.Document.Kind(),
		Score:    hit.Score,
		Mentions: append([]string{}, hit.Mentions...),
		Terms:    append([]string{}, hit.Terms...),
		Line:     hit.Line,
		Snippet:  hit.Snippet,
	}
	if page := hit.Document.Page; page != nil {
		match.Title = page.Title
		match.Status = page.Status
		match.Updated = string(page.Updated)
		match.Summary = strings.TrimSpace(page.Summary)
		match.ReviewAfter = string(page.ReviewAfter)
		match.ReviewDue = page.ReviewAfter != "" && string(page.ReviewAfter) <= today
		match.ExpiresAfter = string(page.ExpiresAfter)
		match.Expired = page.ExpiresAfter != "" && string(page.ExpiresAfter) <= today
		match.EvidenceThrough = g.evidenceThrough(match.Path)
		match.SupersededBy = page.SupersededBy
		for _, conflict := range pageConflicts(hit.Document) {
			match.Conflicts = append(match.Conflicts, RecallConflict{
				Claim: conflict.Claim, Line: conflict.Line, CurrentUse: conflict.CurrentUse, ReviewAfter: conflict.ReviewAfter,
			})
		}
		match.OpenConflicts = len(match.Conflicts)
	}
	if source := hit.Document.Source; source != nil {
		match.CapturedAt = string(source.CapturedAt)
		match.Origin = source.Origin
		match.IntegratedAt = string(source.IntegratedAt)
		match.IntegratedInto = append([]string(nil), source.IntegratedInto...)
	}
	return match
}

// evidenceThrough returns the latest UTC capture date among a page's cited
// sources, or an empty string when it cites none.
func (g *knowledgeGraph) evidenceThrough(path string) string {
	latest := ""
	for _, source := range g.pages[path].sources {
		captured, err := time.Parse(time.RFC3339, string(g.sources[source].Source.CapturedAt))
		if err != nil {
			continue
		}
		latest = max(latest, captured.UTC().Format("2006-01-02"))
	}
	return latest
}

// pageConflicts returns a page's conflict blocks with file line numbers.
func pageConflicts(document *docs.Document) []docs.Conflict {
	conflicts := docs.ParseConflicts(document.Body)
	offset := strings.Count(string(document.Data[:document.BodyOffset]), "\n")
	for index := range conflicts {
		conflicts[index].Line += offset
	}
	return conflicts
}

// Health

// HealthOptions overrides the repository's health configuration. Zero values
// and a nil RootKinds use the configured value.
type HealthOptions struct {
	MaxBytes  int
	StaleDays int
	// RootKinds are page kinds that legitimately have no inbound links.
	RootKinds []string
}

type HealthFinding struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

type HealthResult struct {
	SchemaVersion int    `json:"schema_version"`
	AsOf          string `json:"as_of"`
	PageCount     int    `json:"page_count"`
	// TotalPageBytes counts current (active and inactive) pages only.
	TotalPageBytes    int `json:"total_page_bytes"`
	ActivePageCount   int `json:"active_page_count"`
	InactivePageCount int `json:"inactive_page_count"`
	// ArchivedPageCount counts archived and superseded pages.
	ArchivedPageCount int               `json:"archived_page_count"`
	ExpiredPageCount  int               `json:"expired_page_count"`
	SourceCount       int               `json:"source_count"`
	PendingSources    int               `json:"pending_sources"`
	Findings          []HealthFinding   `json:"findings"`
	Warnings          []catalog.Warning `json:"warnings"`
}

// Health reports structural signs that knowledge is rotting: pages nothing
// links to, pages past review or expiration, pages with no summary or no
// evidence, pages too large to stay coherent, pages untouched with no review
// date, conflict blocks that pile up or are due for review, and a repository over its configured budgets. It never fails on
// findings; lint remains the integrity gate.
func (s *Service) Health(ctx context.Context, options HealthOptions) (HealthResult, error) {
	result := HealthResult{SchemaVersion: SchemaVersion, Findings: []HealthFinding{}, Warnings: []catalog.Warning{}}
	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	settings := s.Repo.Config.Health
	if options.MaxBytes <= 0 {
		options.MaxBytes = settings.MaxPageBytes
	}
	if options.StaleDays <= 0 {
		options.StaleDays = settings.StaleDays
	}
	if options.RootKinds == nil {
		options.RootKinds = settings.RootKinds
	}
	now := s.Clock.Now()
	result.AsOf = now.Format("2006-01-02")
	staleBefore := now.AddDate(0, 0, -options.StaleDays).Format("2006-01-02")
	result.Warnings = graph.warnings
	result.SourceCount = len(graph.sources)
	result.PendingSources = graph.pendingCount()
	for _, path := range graph.pagePaths {
		node := graph.pages[path]
		page := node.document.Page
		if !pageCurrent(page) {
			result.ArchivedPageCount++
			continue
		}
		result.PageCount++
		result.TotalPageBytes += len(node.document.Data)
		if page.Status == "active" {
			result.ActivePageCount++
		} else {
			result.InactivePageCount++
		}
		add := func(code, message string) {
			result.Findings = append(result.Findings, HealthFinding{Code: code, Path: path, ID: page.ID, Title: page.Title, Message: message})
		}
		if len(node.inbound) == 0 && !containsString(options.RootKinds, page.Kind) {
			add("orphan_page", "no other page links here")
		}
		if page.ReviewAfter != "" && string(page.ReviewAfter) <= result.AsOf {
			add("review_due", "review_after "+string(page.ReviewAfter)+" has arrived")
		}
		if pageExpired(page, result.AsOf) {
			result.ExpiredPageCount++
			add("expired_page", "expires_after "+string(page.ExpiresAfter)+" has passed; delete or extend")
		}
		conflicts := pageConflicts(node.document)
		if len(conflicts) > maximumOpenConflicts {
			add("too_many_conflicts", fmt.Sprintf("%d open conflict blocks exceeds %d; resolve or drop some", len(conflicts), maximumOpenConflicts))
		}
		for _, conflict := range conflicts {
			if conflict.ReviewAfter != "" && conflict.ReviewAfter <= result.AsOf {
				add("conflict_review_due", fmt.Sprintf("conflict on line %d is due for review since %s", conflict.Line, conflict.ReviewAfter))
			}
		}
		if strings.TrimSpace(page.Summary) == "" {
			add("missing_summary", "no summary frontmatter for the catalog")
		}
		if len(node.sources) == 0 && !containsString(options.RootKinds, page.Kind) &&
			!containsString(settings.UncitedExemptKinds, page.Kind) {
			add("uncited_page", "cites no captured source")
		}
		if len(node.document.Data) > options.MaxBytes {
			add("oversized_page", fmt.Sprintf("%d bytes exceeds %d; compress, prune stale detail, or archive superseded content (avoid splitting into history shards)", len(node.document.Data), options.MaxBytes))
		}
		if page.ReviewAfter == "" && string(page.Updated) < staleBefore {
			add("stale_page", fmt.Sprintf("not updated since %s and has no review_after", page.Updated))
		}
	}
	addRepository := func(code, message string) {
		result.Findings = append(result.Findings, HealthFinding{Code: code, Path: "pages/", Title: "Repository", Message: message})
	}
	if settings.MaxTotalBytes > 0 && result.TotalPageBytes > settings.MaxTotalBytes {
		addRepository("repo_oversized", fmt.Sprintf("%d total page bytes exceeds the %d budget; compress or prune pages", result.TotalPageBytes, settings.MaxTotalBytes))
	}
	if settings.MaxActivePages > 0 && result.ActivePageCount > settings.MaxActivePages {
		addRepository("too_many_pages", fmt.Sprintf("%d active pages exceeds the %d budget; consolidate, archive, or prune pages", result.ActivePageCount, settings.MaxActivePages))
	}
	sort.SliceStable(result.Findings, func(i, j int) bool {
		if result.Findings[i].Code != result.Findings[j].Code {
			return result.Findings[i].Code < result.Findings[j].Code
		}
		return result.Findings[i].Path < result.Findings[j].Path
	})
	return result, nil
}
