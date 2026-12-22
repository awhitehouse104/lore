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

func withStatus(frontmatter, status string) string {
	return strings.Replace(frontmatter, "status: active", "status: "+status, 1)
}

func TestRecallDefaultsToCurrentPages(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	captureBrainSource(t, service, "Zeppelin tourism forecast mentions helium pricing.")
	writePage(t, root, "zeppelin.md", pageFrontmatter("page_zeppelin", "Zeppelin tourism", "note", "2026-07-22", ""),
		"See [old](old.md), [replaced](replaced.md) and [paused](paused.md). Helium pricing forecast.\n")
	writePage(t, root, "old.md", withStatus(pageFrontmatter("page_old", "Helium pricing", "note", "2026-07-22", ""), "archived"), "Old.\n")
	writePage(t, root, "replaced.md", withStatus(pageFrontmatter("page_replaced", "Replaced", "note", "2026-07-22", ""), "superseded"), "Old.\n")
	writePage(t, root, "paused.md", withStatus(pageFrontmatter("page_paused", "Paused", "note", "2026-07-22", ""), "inactive"), "Paused.\n")
	cue := "Zeppelin tourism forecast and helium pricing"

	current, err := service.Recall(ctx, cue, core.RecallOptions{MinScore: 0.1})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(current.Pages) != 1 || current.Pages[0].ID != "page_zeppelin" ||
		len(current.Neighbors) != 1 || current.Neighbors[0].ID != "page_paused" || len(current.Sources) != 1 {
		t.Fatalf("default recall = %+v", current)
	}
	all, err := service.Recall(ctx, cue, core.RecallOptions{All: true})
	if err != nil {
		t.Fatalf("Recall all: %v", err)
	}
	if len(all.Pages) != 2 || len(all.Neighbors) != 2 {
		t.Fatalf("--all recall = %+v", all)
	}
	bare, err := service.Recall(ctx, cue, core.RecallOptions{MinScore: 0.1, NoSources: true, NoNeighbors: true})
	if err != nil || len(bare.Pages) != 1 || bare.Sources == nil || len(bare.Sources) != 0 || bare.Neighbors == nil || len(bare.Neighbors) != 0 {
		t.Fatalf("suppressed recall = %+v, %v", bare, err)
	}
}

func expiring(id, title, date string) string {
	return pageFrontmatter(id, title, "note", "2026-07-22", "expires_after: \""+date+"\"\n")
}

func expiredPaths(pages []core.ExpiredPage) string {
	paths := []string{}
	for _, page := range pages {
		paths = append(paths, strings.TrimSuffix(strings.TrimPrefix(page.Path, "pages/"), ".md"))
	}
	return strings.Join(paths, ",")
}

func TestPruneExpiredRemovesOnlySafePages(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	source := captureBrainSource(t, service, "See [cycle](../../../pages/cycle-a.md).")
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", ""), "See [linked](linked.md).\n")
	writePage(t, root, "cycle-a.md", expiring("page_cycle_a", "Cycle A", "2026-07-22"), "[b](cycle-b.md) [source](../"+source.Path+")\n")
	writePage(t, root, "cycle-b.md", expiring("page_cycle_b", "Cycle B", "2026-07-01"), "[a](cycle-a.md)\n")
	writePage(t, root, "linked.md", expiring("page_linked", "Linked", "2026-07-02"), "[next](chained.md)\n")
	writePage(t, root, "chained.md", expiring("page_chained", "Chained", "2026-07-02"), "Only an expired page links here.\n")
	writePage(t, root, "edited.md", expiring("page_edited", "Edited", "2026-07-03"), "Committed.\n")
	writePage(t, root, "future.md", expiring("page_future", "Future", "2026-07-23"), "Later.\n")
	writePage(t, root, "archived.md", withStatus(expiring("page_archived", "Archived", "2026-07-02"), "archived"), "Out of scope.\n")
	if _, err := service.Save(ctx, core.SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	writePage(t, root, "edited.md", expiring("page_edited", "Edited", "2026-07-03"), "New uncommitted work.\n")
	writePage(t, root, "draft.md", expiring("page_draft", "Draft", "2026-07-03"), "Never committed.\n")

	dry, err := service.PruneExpired(ctx, core.PruneExpiredOptions{})
	if err != nil {
		t.Fatalf("PruneExpired dry run: %v", err)
	}
	if dry.Applied || dry.AsOf != "2026-07-22" || len(dry.Removed) != 0 || expiredPaths(dry.WouldRemove) != "cycle-a,cycle-b" {
		t.Fatalf("dry run = %+v", dry)
	}
	blocked := map[string]string{}
	for _, page := range dry.Blocked {
		blocked[page.ID] = strings.Join(page.Reasons, ",") + "<" + strings.Join(page.LinkedFrom, ",")
	}
	want := map[string]string{
		"page_linked":  "linked_from_surviving_page<pages/map.md",
		"page_chained": "linked_from_surviving_page<pages/linked.md",
		"page_edited":  "uncommitted_changes<",
		"page_draft":   "uncommitted_changes<",
	}
	if !reflect.DeepEqual(blocked, want) {
		t.Fatalf("blocked = %v, want %v", blocked, want)
	}
	if _, err := os.Stat(filepath.Join(root, "pages", "cycle-a.md")); err != nil {
		t.Fatalf("dry run changed the working tree: %v", err)
	}

	applied, err := service.PruneExpired(ctx, core.PruneExpiredOptions{Apply: true})
	if err != nil {
		t.Fatalf("PruneExpired apply: %v", err)
	}
	if !applied.Applied || expiredPaths(applied.Removed) != "cycle-a,cycle-b" || len(applied.WouldRemove) != 0 || len(applied.Blocked) != 4 {
		t.Fatalf("applied = %+v", applied)
	}
	for name, exists := range map[string]bool{"cycle-a": false, "cycle-b": false, "linked": true, "chained": true, "edited": true, "draft": true, "future": true, "archived": true} {
		if _, err := os.Stat(filepath.Join(root, "pages", name+".md")); (err == nil) != exists {
			t.Errorf("%s exists = %v, want %v", name, err == nil, exists)
		}
	}
	saved, err := service.Save(ctx, core.SaveOptions{})
	if err != nil || !saved.Committed || saved.Lint.Errors != 0 {
		t.Fatalf("Save after prune: %+v, %v", saved, err)
	}

	if _, err := service.PruneExpired(ctx, core.PruneExpiredOptions{AsOf: "soon"}); err == nil {
		t.Fatal("an invalid date must be rejected")
	}
	if err := os.WriteFile(filepath.Join(root, "pages", "broken.md"), []byte("no frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	var apiErr *core.APIError
	if _, err := service.PruneExpired(ctx, core.PruneExpiredOptions{Apply: true}); !errors.As(err, &apiErr) || apiErr.Code != "unreadable_pages" {
		t.Fatalf("apply with an unreadable page = %v", err)
	}
}

func TestHealthUsesConfiguredBudgetsAndExemptions(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", ""), "[p](play.md) [n](note.md) [q](quiet.md)\n")
	writePage(t, root, "play.md", pageFrontmatter("page_play", "Play", "playbook", "2026-07-22", ""), "Steps.\n")
	writePage(t, root, "note.md", expiring("page_note", "Note", "2026-07-22"), strings.Repeat("x", 600)+"\n")
	writePage(t, root, "quiet.md", withStatus(pageFrontmatter("page_quiet", "Quiet", "playbook", "2026-07-22", ""), "inactive"), "Paused.\n")
	writePage(t, root, "gone.md", withStatus(pageFrontmatter("page_gone", "Gone", "note", "2026-07-22", ""), "superseded"), "Gone.\n")
	messages := func(result core.HealthResult) map[string]string {
		found := map[string]string{}
		for _, finding := range result.Findings {
			found[finding.Code+" "+finding.Path] = finding.Message
		}
		return found
	}

	before, err := service.Health(ctx, core.HealthOptions{})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if before.PageCount != 4 || before.ActivePageCount != 3 || before.InactivePageCount != 1 || before.ArchivedPageCount != 1 || before.ExpiredPageCount != 1 {
		t.Fatalf("counts = %+v", before)
	}
	found := messages(before)
	if found["expired_page pages/note.md"] != "expires_after 2026-07-22 has passed; delete or extend" {
		t.Fatalf("findings = %v", found)
	}
	for _, key := range []string{"uncited_page pages/play.md", "uncited_page pages/note.md"} {
		if _, ok := found[key]; !ok {
			t.Fatalf("missing %s in %v", key, found)
		}
	}
	for _, key := range []string{"repo_oversized pages/", "too_many_pages pages/", "oversized_page pages/note.md"} {
		if _, ok := found[key]; ok {
			t.Fatalf("unexpected %s in %v", key, found)
		}
	}

	settings := &service.Repo.Config.Health
	settings.MaxPageBytes, settings.UncitedExemptKinds = 500, []string{"playbook"}
	settings.MaxTotalBytes, settings.MaxActivePages = before.TotalPageBytes-1, 2
	after, err := service.Health(ctx, core.HealthOptions{})
	if err != nil {
		t.Fatalf("configured Health: %v", err)
	}
	found = messages(after)
	if _, ok := found["uncited_page pages/play.md"]; ok {
		t.Fatalf("exempt kind reported: %v", found)
	}
	for _, key := range []string{"uncited_page pages/note.md", "repo_oversized pages/", "too_many_pages pages/"} {
		if _, ok := found[key]; !ok {
			t.Fatalf("missing %s in %v", key, found)
		}
	}
	if message := found["oversized_page pages/note.md"]; !strings.Contains(message, "exceeds 500; compress") || strings.Contains(message, "consider splitting") {
		t.Fatalf("oversized message = %q", message)
	}
	override, err := service.Health(ctx, core.HealthOptions{MaxBytes: 5000, RootKinds: []string{"note"}})
	if err != nil {
		t.Fatalf("overridden Health: %v", err)
	}
	found = messages(override)
	if _, ok := found["oversized_page pages/note.md"]; ok {
		t.Fatalf("option did not override config: %v", found)
	}
	if _, ok := found["orphan_page pages/map.md"]; !ok {
		t.Fatalf("root kinds were not overridden: %v", found)
	}
}

func TestCaptureIntegratedAndIntegrateBefore(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	body := "Reference material.\r\nNo trailing newline"
	reference, err := service.Capture(ctx, core.CaptureOptions{
		Kind: "finding", Origin: "test", Sensitivity: "normal", Body: []byte(body), MarkIntegrated: true,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, reference.Path))
	document, err := docs.Parse(reference.Path, data)
	if err != nil {
		t.Fatal(err)
	}
	if string(document.Source.IntegratedAt) != reference.CapturedAt || !strings.Contains(string(data), "integrated_into: []") ||
		string(document.Body) != body || document.Source.RawSHA256 != docs.SHA256([]byte(body)) || reference.Revision != docs.Revision(data) {
		t.Fatalf("integrated capture = %q", data)
	}
	if pending, _ := service.Pending(ctx, core.PendingOptions{}); pending.Total != 0 {
		t.Fatalf("integrated capture is pending: %+v", pending)
	}

	old := captureBrainSource(t, service, "Old finding.")
	service.Clock = fixedClock{value: time.Date(2026, 7, 22, 23, 59, 59, 0, time.UTC)}
	other, err := service.Capture(ctx, core.CaptureOptions{Kind: "note", Origin: "test", Sensitivity: "normal", Body: []byte("Old note.")})
	if err != nil {
		t.Fatal(err)
	}
	service.Clock = fixedClock{value: time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)}
	fresh := captureBrainSource(t, service, "Fresh finding.")

	if none, err := service.IntegrateBefore(ctx, core.IntegrateBeforeOptions{Before: "2026-07-22"}); err != nil || len(none.Sources) != 0 || none.IntegratedAt != "" {
		t.Fatalf("boundary date must be exclusive: %+v, %v", none, err)
	}
	if _, err := service.IntegrateBefore(ctx, core.IntegrateBeforeOptions{Before: "July"}); err == nil {
		t.Fatal("an invalid date must be rejected")
	}
	kind, err := service.IntegrateBefore(ctx, core.IntegrateBeforeOptions{Before: "2026-07-23", Kind: "finding"})
	if err != nil || !reflect.DeepEqual(kind.Sources, []string{old.Path}) {
		t.Fatalf("kind-limited integrate = %+v, %v", kind, err)
	}
	rest, err := service.IntegrateBefore(ctx, core.IntegrateBeforeOptions{Before: "2026-07-23"})
	if err != nil || !reflect.DeepEqual(rest.Sources, []string{other.Path}) {
		t.Fatalf("integrate = %+v, %v", rest, err)
	}
	pending, err := service.Pending(ctx, core.PendingOptions{})
	if err != nil || pending.Total != 1 || pending.Sources[0].ID != fresh.ID {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	if saved, err := service.Save(ctx, core.SaveOptions{}); err != nil || saved.Lint.Errors != 0 || len(saved.Paths) != 2 {
		t.Fatalf("Save = %+v, %v", saved, err)
	}
}
