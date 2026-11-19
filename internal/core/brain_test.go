package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lore/internal/core"
	"lore/internal/repository"
)

var brainNow = time.Date(2026, 7, 22, 16, 30, 0, 0, time.UTC)

func newBrainService(t *testing.T) (*core.Service, string) {
	t.Helper()
	requireGit(t)
	root := initializeGitRepository(t)
	repo, err := repository.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	service := core.NewService(repo)
	service.Clock = fixedClock{value: brainNow}
	return service, root
}

func writePage(t *testing.T, root, name, frontmatter, body string) {
	t.Helper()
	data := "---\n" + strings.TrimLeft(frontmatter, "\n") + "---\n" + body
	if err := os.WriteFile(filepath.Join(root, "pages", name), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pageFrontmatter(id, title, kind, updated, extra string) string {
	return "id: " + id + "\ntitle: " + title + "\nkind: " + kind +
		"\ncreated: \"2026-07-01\"\nupdated: \"" + updated + "\"\nstatus: active\nsensitivity: normal\n" + extra
}

func captureBrainSource(t *testing.T, service *core.Service, body string) core.CaptureResult {
	t.Helper()
	result, err := service.Capture(context.Background(), core.CaptureOptions{
		Kind: "finding", Origin: "test", Sensitivity: "normal", Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	return result
}

func TestSaveBumpsDatesStampsCitedSourcesAndCommitsOnlyManagedPaths(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	source := captureBrainSource(t, service, "Phase I awards run about 305k.")
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-01", ""), "See [grants](grants.md).\n")
	writePage(t, root, "grants.md", pageFrontmatter("page_grants", "Grants", "domain", "2026-07-01", ""),
		"Awards are about 305k ([finding](../"+source.Path+")).\n")
	if err := os.WriteFile(filepath.Join(root, "unrelated.txt"), []byte("leave me"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := service.Save(ctx, core.SaveOptions{Message: "first pages"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !result.Committed || len(result.UpdatedBumped) != 2 || len(result.SourcesStamped) != 1 || result.Lint.Warnings != 0 {
		t.Fatalf("unexpected save result: %+v", result)
	}
	page, _ := os.ReadFile(filepath.Join(root, "pages", "grants.md"))
	if !strings.Contains(string(page), `updated: "2026-07-22"`) || !strings.HasSuffix(string(page), "("+"../"+source.Path+")).\n") {
		t.Fatalf("page was not bumped byte-exactly: %q", page)
	}
	stamped, _ := os.ReadFile(filepath.Join(root, source.Path))
	if !strings.Contains(string(stamped), "page_grants") || !strings.HasSuffix(string(stamped), "Phase I awards run about 305k.") {
		t.Fatalf("source was not stamped with an intact body: %q", stamped)
	}
	if status := runGit(t, root, "status", "--porcelain"); strings.TrimSpace(status) != "?? unrelated.txt" {
		t.Fatalf("save should commit pages and sources only, status=%q", status)
	}
	if subject := strings.TrimSpace(runGit(t, root, "log", "-1", "--format=%s")); subject != "first pages" {
		t.Fatalf("commit subject = %q", subject)
	}

	again, err := service.Save(ctx, core.SaveOptions{})
	if err != nil || again.Committed || len(again.Paths) != 0 {
		t.Fatalf("second save should be a no-op: %+v, %v", again, err)
	}
}

func TestSaveStopsOnLintErrorWithoutCommitting(t *testing.T) {
	service, root := newBrainService(t)
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", ""), "See [missing](missing.md).\n")
	head := runGit(t, root, "rev-parse", "HEAD")

	result, err := service.Save(context.Background(), core.SaveOptions{})
	var apiErr *core.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "lint_failed" || apiErr.ExitCode != core.ExitValidation {
		t.Fatalf("expected lint_failed, got %v", err)
	}
	if result.Committed || result.Lint.Errors == 0 || runGit(t, root, "rev-parse", "HEAD") != head {
		t.Fatalf("lint failure must not commit: %+v", result)
	}
}

func TestSaveLeavesUpdatedAloneWhenOnlyTheDateChanged(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", ""), "Body.\n")
	if _, err := service.Save(ctx, core.SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	service.Clock = fixedClock{value: brainNow.AddDate(0, 0, 3)}
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-23", ""), "Body.\n")
	result, err := service.Save(ctx, core.SaveOptions{})
	if err != nil || len(result.UpdatedBumped) != 0 || !result.Committed {
		t.Fatalf("a date-only edit should commit without a bump: %+v, %v", result, err)
	}
}

func TestCatalogDuePendingIntegrateAndHealth(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	cited := captureBrainSource(t, service, "Cited evidence.")
	loose := captureBrainSource(t, service, "\n  Unprocessed evidence.\n")
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", "summary: Orientation.\n"), "See [grants](grants.md).\n")
	writePage(t, root, "grants.md",
		pageFrontmatter("page_grants", "Grants", "domain", "2026-07-22", "summary: Grant programs.\nreview_after: \"2026-07-20\"\n"),
		"Evidence: [source](../"+cited.Path+").\n")
	writePage(t, root, "old.md", pageFrontmatter("page_old", "Old idea", "thread", "2026-07-01", ""), "Nothing links here.\n")
	archived := strings.Replace(pageFrontmatter("page_gone", "Gone", "thread", "2026-07-01", ""), "status: active", "status: archived", 1)
	writePage(t, root, "gone.md", archived, "Archived.\n")

	catalog, err := service.Catalog(ctx, core.CatalogOptions{})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.Pages) != 3 || catalog.Pages[0].ID != "page_grants" || catalog.Pages[0].Summary != "Grant programs." ||
		catalog.Pages[0].InboundLinks != 1 || catalog.Pages[0].CitedSources != 1 || catalog.SourceCount != 2 || catalog.PendingSources != 1 {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
	if all, _ := service.Catalog(ctx, core.CatalogOptions{All: true}); len(all.Pages) != 4 {
		t.Fatalf("--all should include archived pages: %+v", all.Pages)
	}

	due, err := service.Due(ctx, "")
	if err != nil || due.AsOf != "2026-07-22" || len(due.Pages) != 1 || due.Pages[0].ID != "page_grants" {
		t.Fatalf("unexpected due: %+v, %v", due, err)
	}
	if early, _ := service.Due(ctx, "2026-07-19"); len(early.Pages) != 0 {
		t.Fatalf("nothing is due before the review date: %+v", early.Pages)
	}
	if _, err := service.Due(ctx, "July"); err == nil {
		t.Fatal("an invalid --as-of date must be rejected")
	}

	pending, err := service.Pending(ctx, core.PendingOptions{})
	if err != nil || pending.Total != 1 || pending.Sources[0].ID != loose.ID || pending.Sources[0].Snippet != "Unprocessed evidence." {
		t.Fatalf("unexpected pending: %+v, %v", pending, err)
	}

	health, err := service.Health(ctx, core.HealthOptions{StaleDays: 10})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	codes := map[string][]string{}
	for _, finding := range health.Findings {
		codes[finding.Code] = append(codes[finding.Code], finding.ID)
	}
	for code, want := range map[string]string{
		"orphan_page": "page_old", "review_due": "page_grants", "missing_summary": "page_old",
		"uncited_page": "page_old", "stale_page": "page_old",
	} {
		if len(codes[code]) != 1 || codes[code][0] != want {
			t.Fatalf("health %s = %v, want [%s]; all=%+v", code, codes[code], want, health.Findings)
		}
	}
	if health.PageCount != 3 || health.PendingSources != 1 {
		t.Fatalf("unexpected health counts: %+v", health)
	}

	if _, err := service.Integrate(ctx, []string{"page_map"}, nil); err == nil {
		t.Fatal("integrating a page must be rejected")
	}
	integrated, err := service.Integrate(ctx, []string{loose.ID}, []string{"Grants"})
	if err != nil || len(integrated.Sources) != 1 || len(integrated.Into) != 1 || integrated.Into[0] != "page_grants" {
		t.Fatalf("unexpected integrate: %+v, %v", integrated, err)
	}
	if pending, _ := service.Pending(ctx, core.PendingOptions{}); pending.Total != 0 {
		t.Fatalf("integrated source is still pending: %+v", pending)
	}
	if _, err := service.Save(ctx, core.SaveOptions{}); err != nil {
		t.Fatalf("Save after integrate: %v", err)
	}
}

func TestRecallNamesPagesAddsNeighborsAndAbstains(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	captureBrainSource(t, service, "NSF Phase I solicitation lists cybersecurity awards of 305k.")
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", ""), "See [grants](grants.md).\n")
	writePage(t, root, "grants.md",
		pageFrontmatter("page_grants", "SBIR program", "domain", "2026-07-22", "aliases:\n  - America's Seed Fund\nsummary: Seed funding.\n"),
		"Phase I awards fund feasibility work.\n")
	writePage(t, root, "bread.md", pageFrontmatter("page_bread", "Sourdough", "note", "2026-07-22", ""), "Flour, water, salt.\n")

	result, err := service.Recall(ctx, "America's Seed Fund opens a Phase I window for cybersecurity startups; awards reach 305k.", core.RecallOptions{})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if result.Abstained || len(result.Pages) != 1 || result.Pages[0].ID != "page_grants" ||
		len(result.Pages[0].Mentions) != 1 || result.Pages[0].Mentions[0] != "America's Seed Fund" || result.Pages[0].Summary != "Seed funding." {
		t.Fatalf("unexpected recall pages: %+v", result)
	}
	if len(result.Neighbors) != 1 || result.Neighbors[0].ID != "page_map" || result.Neighbors[0].Via != "page_grants" {
		t.Fatalf("unexpected neighbors: %+v", result.Neighbors)
	}
	if len(result.Sources) != 1 || result.Sources[0].Line == 0 || !strings.Contains(result.Sources[0].Snippet, "305k") {
		t.Fatalf("unexpected recall sources: %+v", result.Sources)
	}

	miss, err := service.Recall(ctx, "A logistics firm is expanding its trucking routes across Ohio.", core.RecallOptions{})
	if err != nil || !miss.Abstained || len(miss.Neighbors) != 0 {
		t.Fatalf("unrelated cue should abstain: %+v, %v", miss, err)
	}
	if _, err := service.Recall(ctx, "  ", core.RecallOptions{}); err == nil {
		t.Fatal("an empty cue must be rejected")
	}
}
