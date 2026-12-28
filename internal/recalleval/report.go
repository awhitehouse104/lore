package recalleval

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
)

func LoadReport(path string) (Report, error) {
	file, err := os.Open(path)
	if err != nil {
		return Report{}, fmt.Errorf("open recall baseline: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var report Report
	if err := decoder.Decode(&report); err != nil {
		return Report{}, fmt.Errorf("decode recall baseline: %w", err)
	}
	if report.SchemaVersion != ReportSchemaVersion {
		return Report{}, fmt.Errorf("recall baseline schema_version must equal %d", ReportSchemaVersion)
	}
	return report, nil
}

func WriteJSON(writer io.Writer, report Report) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}

// WriteBaseline replaces the baseline file.
func WriteBaseline(path string, report Report) error {
	var data strings.Builder
	if err := WriteJSON(&data, report); err != nil {
		return fmt.Errorf("encode recall baseline: %w", err)
	}
	if err := os.WriteFile(path, []byte(data.String()), 0o644); err != nil {
		return fmt.Errorf("write recall baseline: %w", err)
	}
	return nil
}

func RenderText(writer io.Writer, report Report) {
	fmt.Fprintf(writer, "Recall evaluation: %s\n", report.Suite)
	fmt.Fprintf(writer, "Corpus: %d current pages, %d sources; cases: %d\n", report.Pages, report.Sources, len(report.Cases))
	for _, split := range []struct {
		name string
		pick func(ConfigurationReport) Metrics
	}{
		{SplitDev, func(c ConfigurationReport) Metrics { return c.Dev }},
		{SplitHeldOut, func(c ConfigurationReport) Metrics { return c.HeldOut }},
		{"overall", func(c ConfigurationReport) Metrics { return c.Overall }},
	} {
		fmt.Fprintf(writer, "\n%s\n", split.name)
		header(writer)
		for _, configuration := range report.Configurations {
			row(writer, configuration.Name, split.pick(configuration))
		}
	}
	fmt.Fprintln(writer, "\nshipped, by category")
	header(writer)
	for _, category := range report.Categories {
		row(writer, category.Category, category.Metrics)
	}
	fmt.Fprintln(writer, "\nshipped, imperfect development cases")
	for _, testCase := range report.Cases {
		// Held-out failures are listed only in the JSON report, so that they do
		// not steer tuning by accident.
		if testCase.Split != SplitDev {
			continue
		}
		negative := len(testCase.Relevant) == 0
		if (negative && len(testCase.Pages)+len(testCase.Sources) > 0) || (!negative && testCase.PageRank != 1) {
			fmt.Fprintf(writer, "  %s rank=%d cue=%q pages=%s sources=%s\n",
				testCase.ID, testCase.PageRank, testCase.Cue, ids(testCase.Pages), ids(testCase.Sources))
		}
	}
}

func header(writer io.Writer) {
	fmt.Fprintf(writer, "  %-24s %6s %6s %6s %6s %6s %5s %6s %6s %9s %8s %8s\n",
		"", "hit@1", "hit@3", "MRR", "rec@3", "rec@6", "zero", "srcP", "srcR", "rank1 +/-", "abst.pg", "abst.src")
}

func row(writer io.Writer, name string, m Metrics) {
	fmt.Fprintf(writer, "  %-24s %6s %6s %6.3f %6.3f %6.3f %5d %6.3f %6.3f %9s %8s %8s\n", name,
		fmt.Sprintf("%d/%d", m.PageHitAt1, m.Positives), fmt.Sprintf("%d/%d", m.PageHitAt3, m.Positives),
		m.PageMRR, m.PageRecallAt3, m.PageRecallAt6, m.ZeroPageMisses, m.SourcePrecision, m.SourceRecall,
		fmt.Sprintf("+%d/-%d", m.Rank1Gained, m.Rank1Lost),
		fmt.Sprintf("%d/%d", m.PageAbstentions, m.Negatives), fmt.Sprintf("%d/%d", m.SourceAbstentions, m.Negatives))
}

func ids(results []Result) string {
	names := make([]string, 0, len(results))
	for _, result := range results {
		names = append(names, fmt.Sprintf("%s:%.2f", result.ID, result.Score))
	}
	return "[" + strings.Join(names, " ") + "]"
}

// DiffReports describes how got departs from the baseline.
func DiffReports(want, got Report) []string {
	if reflect.DeepEqual(want, got) {
		return nil
	}
	differences := []string{}
	configurations := map[string]ConfigurationReport{}
	for _, configuration := range want.Configurations {
		configurations[configuration.Name] = configuration
	}
	for _, current := range got.Configurations {
		if before, ok := configurations[current.Name]; !ok || before != current {
			differences = append(differences, fmt.Sprintf("configuration %s changed: %+v -> %+v", current.Name, before.Overall, current.Overall))
		}
	}
	cases := map[string]CaseReport{}
	for _, testCase := range want.Cases {
		cases[testCase.ID] = testCase
	}
	for _, current := range got.Cases {
		if before := cases[current.ID]; !reflect.DeepEqual(before, current) {
			differences = append(differences, fmt.Sprintf("case %s changed: pages %s -> %s; sources %s -> %s",
				current.ID, ids(before.Pages), ids(current.Pages), ids(before.Sources), ids(current.Sources)))
		}
	}
	const shown = 25
	if len(differences) > shown {
		differences = append(differences[:shown], fmt.Sprintf("%d more differences", len(differences)-shown))
	}
	if len(differences) == 0 {
		differences = append(differences, "report changed outside configurations and cases")
	}
	return differences
}
