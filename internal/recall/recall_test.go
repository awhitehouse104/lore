package recall

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"lore/internal/docs"
)

func page(t *testing.T, name, title, aliases, body string) *docs.Document {
	t.Helper()
	data := fmt.Sprintf("---\nid: page_%s\ntitle: %s\nkind: note\n%screated: \"2026-07-01\"\nupdated: \"2026-07-01\"\nstatus: active\nsensitivity: normal\n---\n%s", name, title, aliases, body)
	document, err := docs.Parse("pages/"+name+".md", []byte(data))
	if err != nil {
		t.Fatalf("Parse %s: %v", name, err)
	}
	return document
}

func corpus(t *testing.T) []*docs.Document {
	return []*docs.Document{
		page(t, "pki", "Certificate automation", "aliases:\n  - ACME\n", "Short-lived TLS certificates need automated renewal.\nThe CA/Browser Forum cut maximum lifetimes to 47 days.\n"),
		page(t, "grants", "Grant programs", "", "Federal seed funding for small firms.\n"),
		page(t, "bread", "Sourdough", "", "Flour, water, salt, and patience.\n"),
		page(t, "the", "The", "", "A page whose title is a stopword.\n"),
	}
}

func TestRankFindsTitleAndAliasMentionsAsWholePhrases(t *testing.T) {
	result := Rank(corpus(t), "Vendors are racing to ship ACME support.", Options{})
	if len(result.Pages) != 1 || result.Pages[0].Document.Path != "pages/pki.md" || !reflect.DeepEqual(result.Pages[0].Mentions, []string{"ACME"}) {
		t.Fatalf("alias mention not recalled: %+v", result.Pages)
	}
	if got := Rank(corpus(t), "The acmeist poets wrote about bread.", Options{}); len(got.Pages) != 0 {
		t.Fatalf("substring and stopword titles must not count as mentions: %+v", got.Pages)
	}
}

func TestRankUsesDistinctiveTermsAndReportsTheBestLine(t *testing.T) {
	result := Rank(corpus(t), "Browser vendors voted that TLS certificates get shorter lifetimes, so renewal must be automated.", Options{})
	if len(result.Pages) != 1 || result.Pages[0].Document.Path != "pages/pki.md" {
		t.Fatalf("expected the certificate page: %+v", result.Pages)
	}
	hit := result.Pages[0]
	if len(hit.Mentions) != 0 || len(hit.Terms) < 3 || hit.Line != 12 || hit.Snippet == "" {
		t.Fatalf("unexpected evidence: %+v", hit)
	}
}

func TestRankAbstainsOnWeakOrAbsentEvidence(t *testing.T) {
	for _, cue := range []string{"", "and the of", "Trucking routes across Ohio are expanding.", "Patience is a virtue."} {
		if result := Rank(corpus(t), cue, Options{}); len(result.Pages) != 0 || len(result.Sources) != 0 {
			t.Fatalf("cue %q should recall nothing: %+v", cue, result)
		}
	}
}

func TestRankIsDeterministicAndHonorsLimits(t *testing.T) {
	documents := []*docs.Document{}
	for index := 0; index < 12; index++ {
		documents = append(documents, page(t, fmt.Sprintf("filler%d", index), fmt.Sprintf("Filler %d", index), "", "Flour, water, salt, and patience.\n"))
	}
	for index := 0; index < 5; index++ {
		documents = append(documents, page(t, fmt.Sprintf("tls%d", index), fmt.Sprintf("TLS note %d", index), "", "Automated renewal of TLS certificates and lifetimes.\n"))
	}
	cue := "Automated renewal of TLS certificates with short lifetimes."
	first := Rank(documents, cue, Options{PageLimit: 3})
	second := Rank(documents, cue, Options{PageLimit: 3})
	if len(first.Pages) != 3 || !reflect.DeepEqual(first, second) {
		t.Fatalf("ranking must be bounded and repeatable: %+v", first.Pages)
	}
	if first.Pages[0].Document.Path != "pages/tls0.md" {
		t.Fatalf("ties must break by path: %s", first.Pages[0].Document.Path)
	}
}

func source(t *testing.T, name, body string) *docs.Document {
	t.Helper()
	data := fmt.Sprintf("---\nid: src_%s\nkind: note\ncaptured_at: \"2026-07-01T00:00:00Z\"\norigin: test\nraw_sha256: %s\nsensitivity: normal\n---\n%s", name, docs.SHA256([]byte(body)), body)
	document, err := docs.Parse("sources/2026/07/"+name+".md", []byte(data))
	if err != nil {
		t.Fatalf("Parse %s: %v", name, err)
	}
	return document
}

func pagePaths(result Result) []string {
	paths := []string{}
	for _, hit := range result.Pages {
		paths = append(paths, hit.Document.Path)
	}
	return paths
}

func TestStemJoinsInflectionsButNotShortOrNumberedWords(t *testing.T) {
	for _, family := range [][]string{
		{"consolidate", "consolidated", "consolidating", "consolidation"},
		{"expire", "expires", "expired", "expiring"},
		{"migrate", "migrating", "migration", "migrations"},
		{"policy", "policies"}, {"price", "prices", "pricing"}, {"plan", "plans", "planned", "planning"},
		{"deploy", "deployed", "deployment", "deployments"}, {"install", "installed", "installing"},
		{"cache", "caches", "cached", "caching"}, {"search", "searches"}, {"index", "indexes", "indexing"},
		{"week", "weekly"},
	} {
		for _, word := range family[1:] {
			if stem(word) != stem(family[0]) {
				t.Errorf("stem(%s) = %q, stem(%s) = %q", word, stem(word), family[0], stem(family[0]))
			}
		}
	}
	for _, word := range []string{"red", "king", "ring", "string", "need", "status", "analysis", "station", "2020s", "v2ing", "élèves"} {
		if stem(word) != word {
			t.Errorf("stem(%s) = %q, want it unchanged", word, stem(word))
		}
	}
}

func TestExactSpellingOutranksInflection(t *testing.T) {
	documents := []*docs.Document{
		page(t, "a", "First", "", "Expiring certificates cause outages.\n"),
		page(t, "b", "Second", "", "Expired certificates cause outages.\n"),
	}
	result := Rank(documents, "expired certificates outages", Options{MinScore: 0.1})
	if got := pagePaths(result); !reflect.DeepEqual(got, []string{"pages/b.md", "pages/a.md"}) || result.Pages[0].Score <= result.Pages[1].Score {
		t.Fatalf("ranking = %+v", result.Pages)
	}
}

func TestInflectionsOfOneWordCountOnce(t *testing.T) {
	documents := []*docs.Document{page(t, "a", "First", "", "Consolidation, consolidated, consolidating.\n")}
	if result := Rank(documents, "consolidating consolidated consolidation migrations", Options{MinScore: 0.1}); len(result.Pages) != 0 {
		t.Fatalf("one repeated idea satisfied a two-term gate: %+v", result.Pages)
	}
}

func TestMisspellingsMatchUnlessTheyContainDigits(t *testing.T) {
	documents := []*docs.Document{
		page(t, "a", "First", "", "Consolidation drills for release7b and model2026x on schedule.\n"),
		page(t, "b", "Second", "", "Nothing relevant.\n"),
	}
	options := Options{MinScore: 0.1}
	if result := Rank(documents, "consolidaton drills", options); len(result.Pages) != 1 {
		t.Fatalf("a one-letter typo should match: %+v", result.Pages)
	}
	corpus := Prepare(documents)
	for _, token := range []string{"release6b", "release7", "releaseb", "model2027x", "modelx2026", "releas7b"} {
		if words := corpus.misspellings(&corpus.pages, token, true); len(words) != 0 {
			t.Errorf("%s matched a different numbered term", token)
		}
		if result := Rank(documents, token+" drills", options); len(result.Pages) != 0 {
			t.Errorf("%s recalled %+v", token, result.Pages[0].Terms)
		}
	}
	for _, pair := range [][2]string{{"Atlas 6.3", "Atlas 6.1"}, {"2026", "2027"}, {"v0.5", "v0.6"}} {
		numbered := []*docs.Document{page(t, "n", "Numbered", "", pair[1]+" shipped.\n")}
		for _, hit := range Rank(numbered, pair[0]+" shipped", options).Pages {
			for _, term := range hit.Terms {
				if hasDigit(term) {
					t.Errorf("%s matched %s through %q", pair[0], pair[1], term)
				}
			}
		}
	}
}

func TestAcronymsSupportButNeverSufficeAlone(t *testing.T) {
	documents := []*docs.Document{
		page(t, "erp", "Ledger exit", "", "Leaving GP for BC with a wedge offer.\n"),
		page(t, "lower", "Lowercase", "", "The gp and bc letters with a wedge.\n"),
		page(t, "lang", "Language choice", "aliases:\n  - Go\n", "Compiled services.\n"),
	}
	options := Options{MinScore: 0.1}
	if got := pagePaths(Rank(documents, "GP BC wedge", options)); !reflect.DeepEqual(got, []string{"pages/erp.md"}) {
		t.Fatalf("acronym recall = %v", got)
	}
	for _, cue := range []string{"GP BC", "GP", "gp bc", "IT IS"} {
		if got := pagePaths(Rank(documents, cue, options)); len(got) != 0 {
			t.Fatalf("cue %q recalled %v", cue, got)
		}
	}
	if got := pagePaths(Rank(documents, "services in Go", options)); !reflect.DeepEqual(got, []string{"pages/lang.md"}) {
		t.Fatalf("declared alias = %v", got)
	}
	if got := pagePaths(Rank(documents, "harbor services go", options)); len(got) != 0 {
		t.Fatalf("lowercase go matched the alias: %v", got)
	}
}

func TestPageRankingIgnoresTheSourceArchive(t *testing.T) {
	pages := corpus(t)
	mixed := append([]*docs.Document{}, pages...)
	for index := 0; index < 30; index++ {
		mixed = append(mixed, source(t, fmt.Sprintf("s%d", index), "Certificates and renewal and lifetimes. "+strings.Repeat("Unrelated archive text. ", 300)))
	}
	cue := "Automated renewal of TLS certificates with short lifetimes."
	if alone, together := Rank(pages, cue, Options{}), Rank(mixed, cue, Options{}); !reflect.DeepEqual(alone.Pages, together.Pages) || len(alone.Pages) != 1 {
		t.Fatalf("sources changed page ranking:\n%+v\n%+v", alone.Pages, together.Pages)
	}
	strict := Rank(mixed, cue, Options{SourceMinScore: 1000})
	if len(strict.Pages) != 1 || len(strict.Sources) != 0 {
		t.Fatalf("lane thresholds are not independent: %+v", strict)
	}
}

func TestSourcesNeedEvidenceWithinOnePassage(t *testing.T) {
	filler := strings.Repeat("Ordinary meeting chatter about lunch.\n", 60)
	scattered := source(t, "scattered", "A harbor walk.\n"+filler+"The mosaic arrived.\n"+filler+"Ravenna was sunny.\n")
	focused := source(t, "focused", filler+"The harbor mosaic in Ravenna is restored.\n"+filler)
	result := Rank([]*docs.Document{scattered, focused}, "harbor mosaic Ravenna", Options{})
	if len(result.Sources) != 1 || result.Sources[0].Document != focused {
		t.Fatalf("sources = %+v", result.Sources)
	}
	if hit := result.Sources[0]; hit.Line != 69 || !strings.Contains(hit.Snippet, "Ravenna") {
		t.Fatalf("best passage = L%d %q", hit.Line, hit.Snippet)
	}
	legacy := LegacyTuning()
	if before := Rank([]*docs.Document{scattered, focused}, "harbor mosaic Ravenna", Options{MinScore: 0.1, Tuning: &legacy}); len(before.Sources) != 2 {
		t.Fatalf("the scattered source should have matched before windows: %+v", before.Sources)
	}
}

func TestSnippetShowsTheMatchInALongLine(t *testing.T) {
	long := strings.Repeat("chatter ", 100) + "the harbor mosaic in Ravenna " + strings.Repeat("chatter ", 100)
	result := Rank([]*docs.Document{source(t, "long", long)}, "harbor mosaic Ravenna", Options{})
	if len(result.Sources) != 1 || !strings.Contains(result.Sources[0].Snippet, "harbor mosaic") || len([]rune(result.Sources[0].Snippet)) > snippetLimit+2 {
		t.Fatalf("snippet = %+v", result.Sources)
	}
}
