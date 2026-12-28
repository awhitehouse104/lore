package core

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"

	"lore/internal/catalog"
	"lore/internal/docs"
)

const (
	// PruneBlockedByBacklink marks an expired page that a page outside the
	// removal set still links to.
	PruneBlockedByBacklink = "linked_from_surviving_page"
	// PruneBlockedBySupersession marks an expired page that a page outside the
	// removal set names in superseded_by.
	PruneBlockedBySupersession = "superseded_by_target"
	// PruneBlockedByUncommitted marks an expired page whose exact content is
	// not in the HEAD commit, so removing it could lose work.
	PruneBlockedByUncommitted = "uncommitted_changes"
)

type PruneExpiredOptions struct {
	// AsOf is an ISO date; empty means today in the local timezone.
	AsOf string
	// Apply removes the safe pages. Without it nothing changes.
	Apply bool
}

type ExpiredPage struct {
	Path         string `json:"path"`
	ID           string `json:"id"`
	Title        string `json:"title"`
	ExpiresAfter string `json:"expires_after"`
}

type BlockedExpiredPage struct {
	ExpiredPage
	Reasons []string `json:"reasons"`
	// LinkedFrom lists the surviving pages that link here.
	LinkedFrom []string `json:"linked_from"`
	// SuccessorOf lists the surviving pages that name this one in superseded_by.
	SuccessorOf []string `json:"successor_of,omitempty"`
}

type PruneExpiredResult struct {
	SchemaVersion int                  `json:"schema_version"`
	AsOf          string               `json:"as_of"`
	Applied       bool                 `json:"applied"`
	Removed       []ExpiredPage        `json:"removed"`
	WouldRemove   []ExpiredPage        `json:"would_remove"`
	Blocked       []BlockedExpiredPage `json:"blocked"`
	Warnings      []catalog.Warning    `json:"warnings"`
}

func pageExpired(page *docs.Page, asOf string) bool {
	return pageCurrent(page) && page.ExpiresAfter != "" && string(page.ExpiresAfter) <= asOf
}

// PruneExpired removes current pages whose expires_after date has arrived. A
// page stays when a surviving page links to it or names it as its successor, so
// the repository keeps passing lint, or when HEAD does not hold its exact content, so every removal
// is recoverable from Git. It never commits; Save does. Without Apply it only
// reports what it would do.
func (s *Service) PruneExpired(ctx context.Context, options PruneExpiredOptions) (result PruneExpiredResult, returnErr error) {
	result = PruneExpiredResult{
		SchemaVersion: SchemaVersion,
		Removed:       []ExpiredPage{},
		WouldRemove:   []ExpiredPage{},
		Blocked:       []BlockedExpiredPage{},
		Warnings:      []catalog.Warning{},
	}
	if s == nil || s.Repo == nil || s.Clock == nil {
		return result, NewError(ExitRuntime, "service_unavailable", "repository service is not fully configured")
	}
	if options.AsOf == "" {
		options.AsOf = s.today()
	} else if !validISODate(options.AsOf) {
		return result, NewError(ExitUsage, "invalid_date", "--as-of must be an ISO YYYY-MM-DD date")
	}
	result.AsOf = options.AsOf
	if options.Apply {
		release, apiErr := s.lockForWrite(ctx, "prune-expired", s.Clock.Now().UTC(), &returnErr)
		if apiErr != nil {
			return result, apiErr
		}
		defer release()
	}

	graph, err := s.scanGraph(ctx)
	if err != nil {
		return result, err
	}
	result.Warnings = graph.warnings
	if options.Apply {
		for _, warning := range graph.warnings {
			if strings.HasPrefix(warning.Path, "pages/") {
				apiErr := NewError(ExitValidation, "unreadable_pages", "a page could not be read, so its links cannot be checked; run lore lint and fix it before pruning")
				apiErr.Details = map[string]any{"path": warning.Path}
				return result, apiErr
			}
		}
	}

	candidates := []string{}
	for _, path := range graph.pagePaths {
		if pageExpired(graph.pages[path].document.Page, options.AsOf) {
			candidates = append(candidates, path)
		}
	}
	committed, err := s.committedPages(ctx, graph, candidates)
	if err != nil {
		return result, err
	}
	// A blocked page survives, so it can in turn block the pages it refers to.
	removable := map[string]bool{}
	for _, path := range candidates {
		removable[path] = committed[path]
	}
	for changed := true; changed; {
		changed = false
		for _, path := range candidates {
			if !removable[path] {
				continue
			}
			node := graph.pages[path]
			for _, referring := range append(append([]string{}, node.inbound...), node.successorOf...) {
				if !removable[referring] {
					removable[path] = false
					changed = true
					break
				}
			}
		}
	}

	safe := []string{}
	for _, path := range candidates {
		if removable[path] {
			safe = append(safe, path)
			continue
		}
		blocked := BlockedExpiredPage{ExpiredPage: expiredPage(graph, path), Reasons: []string{}, LinkedFrom: []string{}}
		for _, linking := range graph.pages[path].inbound {
			if !removable[linking] {
				blocked.LinkedFrom = append(blocked.LinkedFrom, linking)
			}
		}
		if len(blocked.LinkedFrom) > 0 {
			blocked.Reasons = append(blocked.Reasons, PruneBlockedByBacklink)
		}
		for _, replaced := range graph.pages[path].successorOf {
			if !removable[replaced] {
				blocked.SuccessorOf = append(blocked.SuccessorOf, replaced)
			}
		}
		if len(blocked.SuccessorOf) > 0 {
			blocked.Reasons = append(blocked.Reasons, PruneBlockedBySupersession)
		}
		if !committed[path] {
			blocked.Reasons = append(blocked.Reasons, PruneBlockedByUncommitted)
		}
		sort.Strings(blocked.Reasons)
		result.Blocked = append(result.Blocked, blocked)
	}
	if !options.Apply {
		for _, path := range safe {
			result.WouldRemove = append(result.WouldRemove, expiredPage(graph, path))
		}
		return result, nil
	}
	// Check every path before removing any.
	for _, path := range safe {
		if _, err := s.Repo.SafeContentPath(path); err != nil {
			return result, pruneRemovalError(path, len(result.Removed), err)
		}
	}
	result.Applied = true
	for _, path := range safe {
		if err := s.Repo.RemoveExpected(path, graph.pages[path].document.Data); err != nil {
			return result, pruneRemovalError(path, len(result.Removed), err)
		}
		result.Removed = append(result.Removed, expiredPage(graph, path))
	}
	return result, nil
}

func expiredPage(graph *knowledgeGraph, path string) ExpiredPage {
	page := graph.pages[path].document.Page
	return ExpiredPage{Path: path, ID: page.ID, Title: page.Title, ExpiresAfter: string(page.ExpiresAfter)}
}

func pruneRemovalError(path string, removed int, cause error) *APIError {
	apiErr := NewError(ExitRuntime, "page_remove_failed", fmt.Sprintf("could not remove an expired page after removing %d; removed pages remain in Git", removed))
	apiErr.Details = map[string]any{"path": path, "removed": removed}
	apiErr.Cause = cause
	return apiErr
}

// committedPages reports which pages match their HEAD version byte for byte.
// Comparing blobs also covers ignored files, which Git status would omit.
func (s *Service) committedPages(ctx context.Context, graph *knowledgeGraph, paths []string) (map[string]bool, error) {
	committed := map[string]bool{}
	if len(paths) == 0 {
		return committed, nil
	}
	isRepository, err := s.TxGit.IsRepository(ctx, s.Repo.Root)
	if err != nil {
		return nil, saveGitError("could not inspect the Git repository", err)
	}
	if !isRepository {
		return committed, nil
	}
	head, hasHead, err := s.TxGit.HeadOptional(ctx, s.Repo.Root)
	if err != nil {
		return nil, saveGitError("could not resolve HEAD", err)
	}
	if !hasHead {
		return committed, nil
	}
	for _, path := range paths {
		data, exists, err := s.TxGit.BlobAtCommitOptional(ctx, s.Repo.Root, head, path)
		if err != nil {
			return nil, saveGitError("could not read a committed page", err)
		}
		committed[path] = exists && bytes.Equal(data, graph.pages[path].document.Data)
	}
	return committed, nil
}
