package docs

import (
	"reflect"
	"testing"
)

func TestParseConflicts(t *testing.T) {
	body := "Intro.\n\n> [!conflict] Which price holds\n> A: 10 — vendor, 2026-07-01\n> B: 12 — invoice, 2026-07-09\n> Current use: B\n> Resolve when: next invoice\n> Review after: 2026-08-01\n\n" +
		"> Current use: ignored outside a block\n\n>[!CONFLICT]\r\n> free text\r\n> review after: soon\r\n" +
		"> [!conflict] Adjacent\n\n```\n> [!conflict] Example only\n```\n> [!note] Not a conflict\n"
	want := []Conflict{
		{Claim: "Which price holds", Line: 3, CurrentUse: "B", ReviewAfter: "2026-08-01", ReviewLine: 8},
		{Line: 12, ReviewLine: 14},
		{Claim: "Adjacent", Line: 15},
	}
	got := ParseConflicts([]byte(body))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("conflicts = %+v", got)
	}
	if got[0].InvalidReviewDate() || !got[1].InvalidReviewDate() || got[2].InvalidReviewDate() {
		t.Fatal("only the second block declares an invalid date")
	}
	if none := ParseConflicts([]byte("> quoted\n")); len(none) != 0 {
		t.Fatalf("plain quote = %+v", none)
	}
}

func TestParseConflictsAcceptsEmphasizedLabels(t *testing.T) {
	for _, body := range []string{
		"> [!conflict] X\n> **Current use:** A\n> **Review after:** 2026-08-01\n",
		"> [!conflict] X\n> **Current use**: A\n> _Review after_: 2026-08-01\n",
		"> [!conflict] X\n> *Current use: A*\n> __Review after:__ 2026-08-01\n",
	} {
		got := ParseConflicts([]byte(body))
		if len(got) != 1 || got[0].CurrentUse != "A" || got[0].ReviewAfter != "2026-08-01" || got[0].InvalidReviewDate() {
			t.Errorf("%q = %+v", body, got)
		}
	}
}

func TestValidatePageSupersededBy(t *testing.T) {
	for _, test := range []struct {
		status, successor string
		problems          int
	}{
		{"superseded", "", 0}, {"superseded", "page_b", 0}, {"superseded", "page_a", 1},
		{"superseded", "pages/b.md", 1}, {"active", "page_b", 1}, {"archived", "page_a", 2},
	} {
		page := &Page{
			ID: "page_a", Title: "A", Kind: "note", Created: "2026-07-22", Updated: "2026-07-22",
			Status: test.status, Sensitivity: "normal", SupersededBy: test.successor,
		}
		if errs := ValidatePage(page); len(errs) != test.problems {
			t.Errorf("%s superseded by %q: %v", test.status, test.successor, errs)
		}
	}
}
