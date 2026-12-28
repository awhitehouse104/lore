package recall_test

import (
	"context"
	"testing"

	"lore/internal/recalleval"
)

func TestCheckedInRecallBaseline(t *testing.T) {
	report, err := recalleval.Run(context.Background(), "suite.yaml")
	if err != nil {
		t.Fatalf("run recall evaluation: %v", err)
	}
	if shipped := report.Configurations[1].Overall; shipped.Positives < 100 || shipped.Negatives < 30 {
		t.Fatalf("suite is too small: %+v", shipped)
	}
	baseline, err := recalleval.LoadReport("baseline.json")
	if err != nil {
		t.Fatalf("load recall baseline: %v", err)
	}
	if differences := recalleval.DiffReports(baseline, report); len(differences) != 0 {
		for _, difference := range differences {
			t.Log(difference)
		}
		t.Fatal("recall behavior differs from baseline; review it with go run ./cmd/lore-recall-eval")
	}
}
