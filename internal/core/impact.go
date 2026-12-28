package core

import (
	"context"
	"fmt"
	"sort"

	"lore/internal/catalog"
)

const (
	DefaultImpactDepth = 2
	MaximumImpactDepth = 10

	// ImpactCitedNotIntegrated marks a page that cites the source but is
	// missing from its integrated_into record.
	ImpactCitedNotIntegrated = "cited_not_integrated"
	// ImpactIntegratedNotCited marks a page in integrated_into that no longer
	// cites the source.
	ImpactIntegratedNotCited = "integrated_not_cited"
	// ImpactIntegratedPageMissing marks an integrated_into ID with no page.
	ImpactIntegratedPageMissing = "integrated_page_missing"
	// ImpactIntegratedPageNotCurrent marks an integrated page that is archived
	// or superseded.
	ImpactIntegratedPageNotCurrent = "integrated_page_not_current"
)

type ImpactOptions struct {
	// MaxDepth bounds DownstreamPages in links; zero selects the default.
	MaxDepth int
	// All includes archived and superseded pages.
	All bool
}

type ImpactTarget struct {
	Type       string `json:"type"`
	Path       string `json:"path"`
	ID         string `json:"id"`
	Title      string `json:"title,omitempty"`
	Kind       string `json:"kind"`
	Status     string `json:"status,omitempty"`
	Updated    string `json:"updated,omitempty"`
	CapturedAt string `json:"captured_at,omitempty"`
}

type ImpactPage struct {
	Path    string `json:"path"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Updated string `json:"updated"`
	// Via and Depth are set on downstream pages: the ID of the page this one
	// links to on the shortest path, and the number of links from the target,
	// or from the pages that use a target source.
	Via   string `json:"via,omitempty"`
	Depth int    `json:"depth,omitempty"`
}

type ImpactSource struct {
	Path         string `json:"path"`
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	CapturedAt   string `json:"captured_at"`
	Origin       string `json:"origin"`
	IntegratedAt string `json:"integrated_at,omitempty"`
}

type ImpactMismatch struct {
	Code   string `json:"code"`
	PageID string `json:"page_id"`
	Path   string `json:"path,omitempty"`
}

// ImpactResult lists what may need review when a document changes. For a
// source target it fills IntegratedPages, CitingPages, and LedgerMismatches;
// for a page target, DirectInbound, DirectOutbound, and CitedSources.
type ImpactResult struct {
	SchemaVersion   int          `json:"schema_version"`
	Target          ImpactTarget `json:"target"`
	MaxDepth        int          `json:"max_depth"`
	IntegratedPages []ImpactPage `json:"integrated_pages"`
	CitingPages     []ImpactPage `json:"citing_pages"`
	DirectInbound   []ImpactPage `json:"direct_inbound"`
	DirectOutbound  []ImpactPage `json:"direct_outbound"`
	// DownstreamPages are only candidates: they link, directly or not, to an
	// affected page. A link does not prove that they depend on it.
	DownstreamPages  []ImpactPage      `json:"downstream_pages"`
	CitedSources     []ImpactSource    `json:"cited_sources"`
	LedgerMismatches []ImpactMismatch  `json:"ledger_mismatches"`
	Warnings         []catalog.Warning `json:"warnings"`
}

// Impact lists the pages that may rest on a source or page, as a finite review
// queue. It is read-only and never judges whether a page is actually affected.
func (s *Service) Impact(ctx context.Context, reference string, options ImpactOptions) (ImpactResult, error) {
	if options.MaxDepth == 0 {
		options.MaxDepth = DefaultImpactDepth
	}
	result := ImpactResult{
		SchemaVersion: SchemaVersion, MaxDepth: options.MaxDepth,
		IntegratedPages: []ImpactPage{}, CitingPages: []ImpactPage{},
		DirectInbound: []ImpactPage{}, DirectOutbound: []ImpactPage{}, DownstreamPages: []ImpactPage{},
		CitedSources: []ImpactSource{}, LedgerMismatches: []ImpactMismatch{}, Warnings: []catalog.Warning{},
	}
	if options.MaxDepth < 1 || options.MaxDepth > MaximumImpactDepth {
		return result, NewError(ExitUsage, "invalid_depth", fmt.Sprintf("impact depth must be between 1 and %d", MaximumImpactDepth))
	}
	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	result.Warnings = graph.warnings
	document, err := (catalog.Catalog{Documents: graph.documents}).Resolve(s.Repo, reference)
	if err != nil {
		return result, referenceResolutionError(reference, err)
	}
	result.Target = ImpactTarget{
		Type: string(document.Type), Path: document.Path, ID: document.ID(), Title: document.Title(), Kind: document.Kind(),
	}
	visible := func(path string) bool { return options.All || pageCurrent(graph.pages[path].document.Page) }
	list := func(paths []string) []ImpactPage {
		pages := []ImpactPage{}
		for _, path := range paths {
			if visible(path) {
				pages = append(pages, graph.impactPage(path))
			}
		}
		return pages
	}

	if source := document.Source; source != nil {
		result.Target.CapturedAt = string(source.CapturedAt)
		integrated, citing := []string{}, []string{}
		for _, path := range graph.pagePaths {
			if containsString(graph.pages[path].sources, document.Path) {
				citing = append(citing, path)
			}
		}
		mismatch := func(code, pageID, path string) {
			result.LedgerMismatches = append(result.LedgerMismatches, ImpactMismatch{Code: code, PageID: pageID, Path: path})
		}
		for _, pageID := range source.IntegratedInto {
			path, exists := graph.pageByID[pageID]
			if !exists {
				mismatch(ImpactIntegratedPageMissing, pageID, "")
				continue
			}
			integrated = append(integrated, path)
			if !pageCurrent(graph.pages[path].document.Page) {
				mismatch(ImpactIntegratedPageNotCurrent, pageID, path)
			}
			if !containsString(citing, path) {
				mismatch(ImpactIntegratedNotCited, pageID, path)
			}
		}
		for _, path := range citing {
			if !containsString(integrated, path) {
				mismatch(ImpactCitedNotIntegrated, graph.pages[path].document.Page.ID, path)
			}
		}
		sort.Strings(integrated)
		sort.Slice(result.LedgerMismatches, func(i, j int) bool {
			left, right := result.LedgerMismatches[i], result.LedgerMismatches[j]
			if left.Code != right.Code {
				return left.Code < right.Code
			}
			return left.PageID < right.PageID
		})
		affected := []string{}
		for _, path := range append(append([]string{}, integrated...), citing...) {
			if visible(path) {
				affected = append(affected, path)
			}
		}
		result.IntegratedPages = list(integrated)
		result.CitingPages = list(citing)
		result.DownstreamPages = graph.downstream(affected, options.MaxDepth, 1, visible)
		return result, nil
	}

	node := graph.pages[document.Path]
	result.Target.Status = document.Page.Status
	result.Target.Updated = string(document.Page.Updated)
	result.DirectInbound = list(node.inbound)
	result.DirectOutbound = list(node.outbound)
	// Pages one link away are already listed as direct inbound pages.
	result.DownstreamPages = graph.downstream([]string{document.Path}, options.MaxDepth, 2, visible)
	for _, path := range node.sources {
		source := graph.sources[path].Source
		result.CitedSources = append(result.CitedSources, ImpactSource{
			Path: path, ID: source.ID, Kind: source.Kind, CapturedAt: string(source.CapturedAt),
			Origin: source.Origin, IntegratedAt: string(source.IntegratedAt),
		})
	}
	return result, nil
}

func (g *knowledgeGraph) impactPage(path string) ImpactPage {
	page := g.pages[path].document.Page
	return ImpactPage{Path: path, ID: page.ID, Title: page.Title, Kind: page.Kind, Status: page.Status, Updated: string(page.Updated)}
}

// downstream follows inbound links breadth first from the start pages and
// returns the visible pages between minDepth and maxDepth, ordered by path.
// Hidden pages are neither returned nor followed; callers filter start.
func (g *knowledgeGraph) downstream(start []string, maxDepth, minDepth int, visible func(string) bool) []ImpactPage {
	reached := map[string]bool{}
	frontier := []string{}
	for _, path := range start {
		if !reached[path] {
			reached[path] = true
			frontier = append(frontier, path)
		}
	}
	sort.Strings(frontier)
	pages := []ImpactPage{}
	for depth := 1; depth <= maxDepth && len(frontier) > 0; depth++ {
		next := []string{}
		for _, path := range frontier {
			for _, linking := range g.pages[path].inbound {
				if reached[linking] || !visible(linking) {
					continue
				}
				reached[linking] = true
				next = append(next, linking)
				if depth >= minDepth {
					page := g.impactPage(linking)
					page.Via, page.Depth = g.pages[path].document.Page.ID, depth
					pages = append(pages, page)
				}
			}
		}
		sort.Strings(next)
		frontier = next
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Path < pages[j].Path })
	return pages
}
