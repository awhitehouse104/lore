package lint_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"lore/internal/gitx"
	"lore/internal/initrepo"
	"lore/internal/lint"
)

func TestLintSupersessionAndConflictDates(t *testing.T) {
	root := filepath.Join(t.TempDir(), "knowledge")
	if _, err := initrepo.Initialize(context.Background(), initrepo.Options{Path: root, NoGit: true}, gitx.New()); err != nil {
		t.Fatal(err)
	}
	write := func(name, status, successor, body string) {
		t.Helper()
		if successor != "" {
			successor = "superseded_by: page_" + successor + "\n"
		}
		data := fmt.Sprintf("---\nid: page_%s\ntitle: %s\nkind: note\ncreated: \"2026-07-01\"\nupdated: \"2026-07-01\"\nstatus: %s\nsensitivity: normal\n%s---\n%s", name, name, status, successor, body)
		if err := os.WriteFile(filepath.Join(root, "pages", name+".md"), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("current", "active", "", "> [!conflict] Fine\n> Review after: 2026-08-01\n\n> [!conflict] Bad date\n> anything goes here\n> Review after: soon\n")
	write("older", "superseded", "current", "Old.\n")
	write("oldest", "superseded", "older", "Older.\n")
	write("dangling", "superseded", "gone", "Lost.\n")
	write("cycle_a", "superseded", "cycle_b", "A.\n")
	write("cycle_b", "superseded", "cycle_a", "B.\n")
	write("into_cycle", "superseded", "cycle_a", "C.\n")

	result, err := lint.RunRoot(context.Background(), root, gitx.New())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, finding := range result.Findings {
		got[string(finding.Severity)+" "+finding.Code+" "+finding.Path] = finding.Line
	}
	want := map[string]int{
		"error superseded_by_missing pages/dangling.md":         2,
		"error supersession_cycle pages/cycle_a.md":             2,
		"error supersession_cycle pages/cycle_b.md":             2,
		"warning invalid_conflict_review_date pages/current.md": 15,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
}
