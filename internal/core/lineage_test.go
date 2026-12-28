package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lore/internal/core"
	"lore/internal/docs"
)

func TestRecallReportsDatesLineageAndConflicts(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	service.Clock = fixedClock{value: brainNow.AddDate(0, 0, -5)}
	early := captureBrainSource(t, service, "Zeppelin helium pricing was 40 in spring.")
	service.Clock = fixedClock{value: brainNow}
	late := captureBrainSource(t, service, "Zeppelin helium pricing rose to 55.")
	captureBrainSource(t, service, "Zeppelin helium pricing rumor.")
	conflict := "> [!conflict] Which price holds\n> Current use: 55\n> Review after: 2026-07-20\n"
	writePage(t, root, "helium.md", pageFrontmatter("page_helium", "Helium pricing", "note", "2026-07-21",
		"review_after: \"2026-07-22\"\nexpires_after: \"2026-07-23\"\n"),
		"Zeppelin costs: [early](../"+early.Path+") [late](../"+late.Path+")\n\n"+conflict)
	writePage(t, root, "bare.md", pageFrontmatter("page_bare", "Zeppelin helium", "note", "2026-07-21",
		"review_after: \"2026-07-23\"\nexpires_after: \"2026-07-22\"\n"), "Pricing without evidence.\n")
	old := strings.Replace(pageFrontmatter("page_old", "Zeppelin pricing", "note", "2026-07-21", "superseded_by: page_helium\n"), "status: active", "status: superseded", 1)
	writePage(t, root, "old.md", old, "Helium was cheap.\n")
	if _, err := service.Save(ctx, core.SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	result, err := service.Recall(ctx, "zeppelin helium pricing", core.RecallOptions{All: true, MinScore: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	pages := map[string]core.RecallMatch{}
	for _, match := range result.Pages {
		pages[match.ID] = match
		if match.CapturedAt != "" || match.Origin != "" {
			t.Errorf("page carries source fields: %+v", match)
		}
	}
	helium, bare := pages["page_helium"], pages["page_bare"]
	if helium.EvidenceThrough != "2026-07-22" || !helium.ReviewDue || helium.Expired || helium.ExpiresAfter != "2026-07-23" ||
		helium.OpenConflicts != 1 || !reflect.DeepEqual(helium.Conflicts, []core.RecallConflict{{Claim: "Which price holds", Line: 14, CurrentUse: "55", ReviewAfter: "2026-07-20"}}) {
		t.Errorf("helium = %+v", helium)
	}
	if bare.EvidenceThrough != "" || bare.ReviewDue || !bare.Expired || bare.OpenConflicts != 0 {
		t.Errorf("bare = %+v", bare)
	}
	if pages["page_old"].SupersededBy != "page_helium" {
		t.Errorf("old = %+v", pages["page_old"])
	}
	if len(result.Sources) != 3 || result.PagesAbstained || result.SourcesAbstained || result.Abstained {
		t.Fatalf("result = %+v", result)
	}
	for _, match := range result.Sources {
		if match.CapturedAt == "" || match.Origin != "test" || match.Updated != "" {
			t.Errorf("undated source: %+v", match)
		}
		if cited := match.ID == early.ID || match.ID == late.ID; cited != (match.IntegratedAt != "" && reflect.DeepEqual(match.IntegratedInto, []string{"page_helium"})) {
			t.Errorf("source lineage: %+v", match)
		}
	}

	hidden, err := service.Recall(ctx, "zeppelin helium pricing", core.RecallOptions{MinScore: 0.1, NoSources: true})
	if err != nil || hidden.SourcesAbstained || len(hidden.Sources) != 0 {
		t.Fatalf("omitted sources still had evidence: %+v, %v", hidden, err)
	}
	none, err := service.Recall(ctx, "trucking routes across Ohio", core.RecallOptions{})
	if err != nil || !none.Abstained || !none.PagesAbstained || !none.SourcesAbstained {
		t.Fatalf("abstention = %+v, %v", none, err)
	}

	writePage(t, root, "many.md", pageFrontmatter("page_many", "Many", "note", "2026-07-22", ""), strings.Repeat("> [!conflict] Open question\n\n", 4))
	health, err := service.Health(ctx, core.HealthOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := []string{}
	for _, finding := range health.Findings {
		if strings.Contains(finding.Code, "conflict") {
			found = append(found, finding.Code+" "+finding.ID)
		}
	}
	if !reflect.DeepEqual(found, []string{"conflict_review_due page_helium", "too_many_conflicts page_many"}) {
		t.Fatalf("conflict findings = %v", found)
	}
}

func impactIDs(pages []core.ImpactPage) string {
	ids := []string{}
	for _, page := range pages {
		ids = append(ids, strings.TrimPrefix(page.ID, "page_"))
	}
	return strings.Join(ids, ",")
}

func TestImpactListsDependentsWithoutChangingAnything(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	source := captureBrainSource(t, service, "The benchmark reported 71.")
	link := "[evidence](../" + source.Path + ") "
	write := func(name, status, body string) {
		writePage(t, root, name+".md", strings.Replace(pageFrontmatter("page_"+name, name, "note", "2026-07-22", ""), "status: active", "status: "+status, 1), body+"\n")
	}
	write("both", "active", link)
	write("citing", "active", link+"[both](both.md)")
	write("archived", "archived", link)
	write("ledger", "active", "No longer cites it.")
	write("near", "active", "[both](both.md) [ledger](ledger.md)")
	write("far", "active", "[near](near.md)")
	write("farther", "active", "[far](far.md)")
	write("hidden", "archived", "[both](both.md)")
	write("behind", "active", "[hidden](hidden.md)")
	absolute := filepath.Join(root, source.Path)
	data, err := os.ReadFile(absolute)
	if err != nil {
		t.Fatal(err)
	}
	stamped, err := docs.MarkSourceIntegrated(source.Path, data, time.Now(), []string{"page_both", "page_ledger", "page_archived", "page_deleted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absolute, stamped, 0o644); err != nil {
		t.Fatal(err)
	}
	status := runGit(t, root, "status", "--porcelain")

	result, err := service.Impact(ctx, source.ID, core.ImpactOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if impactIDs(result.IntegratedPages) != "both,ledger" || impactIDs(result.CitingPages) != "both,citing" ||
		impactIDs(result.DownstreamPages) != "far,near" || result.MaxDepth != 2 || result.Target.Type != "source" || result.Target.CapturedAt == "" {
		t.Fatalf("source impact = %+v", result)
	}
	if far := result.DownstreamPages[0]; far.Depth != 2 || far.Via != "page_near" {
		t.Fatalf("far = %+v", far)
	}
	if want := []core.ImpactMismatch{
		{Code: core.ImpactCitedNotIntegrated, PageID: "page_citing", Path: "pages/citing.md"},
		{Code: core.ImpactIntegratedNotCited, PageID: "page_ledger", Path: "pages/ledger.md"},
		{Code: core.ImpactIntegratedPageMissing, PageID: "page_deleted"},
		{Code: core.ImpactIntegratedPageNotCurrent, PageID: "page_archived", Path: "pages/archived.md"},
	}; !reflect.DeepEqual(result.LedgerMismatches, want) {
		t.Fatalf("mismatches = %+v", result.LedgerMismatches)
	}
	all, err := service.Impact(ctx, source.Path, core.ImpactOptions{MaxDepth: 1, All: true})
	if err != nil || impactIDs(all.IntegratedPages) != "archived,both,ledger" || impactIDs(all.CitingPages) != "archived,both,citing" || impactIDs(all.DownstreamPages) != "hidden,near" {
		t.Fatalf("all source impact = %+v, %v", all, err)
	}

	page, err := service.Impact(ctx, "page_both", core.ImpactOptions{MaxDepth: 3})
	if err != nil || impactIDs(page.DirectInbound) != "citing,near" || len(page.DirectOutbound) != 0 || impactIDs(page.DownstreamPages) != "far,farther" ||
		len(page.CitedSources) != 1 || page.CitedSources[0].CapturedAt == "" || len(page.LedgerMismatches) != 0 {
		t.Fatalf("page impact = %+v, %v", page, err)
	}
	archived, err := service.Impact(ctx, "pages/hidden.md", core.ImpactOptions{})
	if err != nil || impactIDs(archived.DirectInbound) != "behind" || impactIDs(archived.DirectOutbound) != "both" {
		t.Fatalf("archived target = %+v, %v", archived, err)
	}

	var apiErr *core.APIError
	if _, err := service.Impact(ctx, "page_absent", core.ImpactOptions{}); !errors.As(err, &apiErr) || apiErr.Code != "reference_not_found" {
		t.Fatalf("missing target = %v", err)
	}
	if _, err := service.Impact(ctx, source.ID, core.ImpactOptions{MaxDepth: core.MaximumImpactDepth + 1}); !errors.As(err, &apiErr) || apiErr.Code != "invalid_depth" {
		t.Fatalf("excessive depth = %v", err)
	}
	if after := runGit(t, root, "status", "--porcelain"); after != status {
		t.Fatalf("impact changed the working tree: %q", after)
	}
}

func TestPruneExpiredKeepsSuccessorsOfSurvivingPages(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	writePage(t, root, "successor.md", expiring("page_successor", "Successor", "2026-07-02"), "[detail](detail.md)\n")
	writePage(t, root, "detail.md", expiring("page_detail", "Detail", "2026-07-02"), "Linked from the successor.\n")
	writePage(t, root, "loose.md", expiring("page_loose", "Loose", "2026-07-02"), "Nothing refers to it.\n")
	writePage(t, root, "old.md", withStatus(pageFrontmatter("page_old", "Old", "note", "2026-07-22", "superseded_by: page_successor\n"), "superseded"), "Replaced.\n")
	if _, err := service.Save(ctx, core.SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	result, err := service.PruneExpired(ctx, core.PruneExpiredOptions{Apply: true})
	if err != nil || expiredPaths(result.Removed) != "loose" || len(result.Blocked) != 2 {
		t.Fatalf("prune = %+v, %v", result, err)
	}
	if blocked := result.Blocked[1]; blocked.ID != "page_successor" || !reflect.DeepEqual(blocked.Reasons, []string{core.PruneBlockedBySupersession}) ||
		!reflect.DeepEqual(blocked.SuccessorOf, []string{"pages/old.md"}) || len(blocked.LinkedFrom) != 0 {
		t.Fatalf("blocked = %+v", blocked)
	}
	if saved, err := service.Save(ctx, core.SaveOptions{}); err != nil || saved.Lint.Errors != 0 {
		t.Fatalf("Save after prune = %+v, %v", saved, err)
	}
}
