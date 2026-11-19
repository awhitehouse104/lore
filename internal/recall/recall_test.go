package recall

import (
	"fmt"
	"reflect"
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
