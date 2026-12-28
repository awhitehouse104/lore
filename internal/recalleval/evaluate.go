package recalleval

import (
	"context"
	"math"
	"sort"

	"lore/internal/recall"
)

const ReportSchemaVersion = 1

type Report struct {
	SchemaVersion int    `json:"schema_version"`
	Suite         string `json:"suite"`
	Description   string `json:"description"`
	Pages         int    `json:"pages"`
	Sources       int    `json:"sources"`
	// Configurations starts with v0.5 and the shipped tuning, followed by each
	// mechanism added alone to v0.5, then removed alone from the shipped tuning,
	// or added to it when it is not shipped.
	Configurations []ConfigurationReport `json:"configurations"`
	// Categories and Cases describe the shipped configuration.
	Categories []CategoryReport `json:"categories"`
	Cases      []CaseReport     `json:"cases"`
}

type ConfigurationReport struct {
	Name    string  `json:"name"`
	Dev     Metrics `json:"dev"`
	HeldOut Metrics `json:"held_out"`
	Overall Metrics `json:"overall"`
}

type CategoryReport struct {
	Category string  `json:"category"`
	Metrics  Metrics `json:"metrics"`
}

type Metrics struct {
	Positives      int     `json:"positives"`
	PageHitAt1     int     `json:"page_hit_at_1"`
	PageHitAt3     int     `json:"page_hit_at_3"`
	PageMRR        float64 `json:"page_mrr"`
	PageRecallAt3  float64 `json:"page_recall_at_3"`
	PageRecallAt6  float64 `json:"page_recall_at_6"`
	ZeroPageMisses int     `json:"zero_page_misses"`
	// SourcePrecision is the relevant share of all sources returned for
	// positive cases; SourceRecall averages over cases with source labels.
	SourcePrecision float64 `json:"source_precision"`
	SourceRecall    float64 `json:"source_recall"`
	// Rank1Lost and Rank1Gained compare each positive case with v0.5.
	Rank1Lost   int `json:"rank_1_lost"`
	Rank1Gained int `json:"rank_1_gained"`
	Negatives   int `json:"negatives"`
	// The abstention counts are negative cases for which a lane stayed empty.
	PageAbstentions   int `json:"page_abstentions"`
	SourceAbstentions int `json:"source_abstentions"`
}

type CaseReport struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	Split    string   `json:"split"`
	Cue      string   `json:"cue"`
	Relevant []string `json:"relevant"`
	// PageRank is the rank of the first relevant page, or 0.
	PageRank int      `json:"page_rank"`
	Pages    []Result `json:"pages"`
	Sources  []Result `json:"sources"`
}

type Result struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

// mechanism is one independently switchable ranking change since v0.5.
type mechanism struct {
	name string
	// copy moves the mechanism's settings from one tuning to another.
	copy func(to *recall.Tuning, from recall.Tuning)
}

var mechanisms = []mechanism{
	{"separate_lanes", func(to *recall.Tuning, from recall.Tuning) { to.PooledLanes = from.PooledLanes }},
	{"adaptive_gate", func(to *recall.Tuning, from recall.Tuning) {
		to.PageRequired, to.SourceRequired = from.PageRequired, from.SourceRequired
		to.LongCueTerms, to.CountAbsentTerms = from.LongCueTerms, from.CountAbsentTerms
	}},
	{"rare_metadata", func(to *recall.Tuning, from recall.Tuning) { to.RareMetadataIDF = from.RareMetadataIDF }},
	{"metadata_boost", func(to *recall.Tuning, from recall.Tuning) { to.MetadataBoost = from.MetadataBoost }},
	{"stemming", func(to *recall.Tuning, from recall.Tuning) { to.StemDiscount = from.StemDiscount }},
	{"fuzzy", func(to *recall.Tuning, from recall.Tuning) { to.FuzzyDiscount = from.FuzzyDiscount }},
	{"acronyms", func(to *recall.Tuning, from recall.Tuning) { to.Acronyms = from.Acronyms }},
	{"source_windows", func(to *recall.Tuning, from recall.Tuning) { to.WindowTokens = from.WindowTokens }},
}

type Configuration struct {
	Name   string
	Tuning recall.Tuning
}

// Configurations returns v0.5, the shipped tuning, and single-mechanism
// ablations of both. Mechanisms that are implemented but not shipped are
// measured at the strengths proposed for them.
func Configurations(shipped recall.Tuning) []Configuration {
	legacy, proposed := recall.LegacyTuning(), shipped
	if proposed.RareMetadataIDF == 0 {
		proposed.RareMetadataIDF = 2.5
	}
	if proposed.MetadataBoost == 1 {
		proposed.MetadataBoost = 1.5
	}
	configurations := []Configuration{{"v0.5", legacy}, {"shipped", shipped}}
	for _, mechanism := range mechanisms {
		tuning := legacy
		mechanism.copy(&tuning, proposed)
		configurations = append(configurations, Configuration{"v0.5+" + mechanism.name, tuning})
	}
	for _, mechanism := range mechanisms {
		tuning, name := shipped, "shipped-"+mechanism.name
		mechanism.copy(&tuning, legacy)
		if tuning == shipped {
			name = "shipped+" + mechanism.name
			mechanism.copy(&tuning, proposed)
		}
		configurations = append(configurations, Configuration{name, tuning})
	}
	return configurations
}

// Run evaluates the suite under the shipped tuning and its ablations.
func Run(ctx context.Context, suitePath string) (Report, error) {
	return RunConfigurations(ctx, suitePath, Configurations(recall.DefaultTuning()))
}

// RunConfigurations evaluates explicit configurations. The first is the
// reference for rank-1 changes; the second supplies the per-case results.
func RunConfigurations(ctx context.Context, suitePath string, configurations []Configuration) (Report, error) {
	suite, err := load(ctx, suitePath)
	if err != nil {
		return Report{}, err
	}
	report := Report{
		SchemaVersion: ReportSchemaVersion, Suite: suite.Name, Description: suite.Description,
		Pages: suite.pages, Sources: suite.sources,
	}
	corpus := recall.Prepare(suite.documents)
	var reference []CaseReport
	for index, configuration := range configurations {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		cases := make([]CaseReport, 0, len(suite.Cases))
		for _, testCase := range suite.Cases {
			ranked := corpus.Rank(testCase.Cue, recall.Options{Tuning: &configuration.Tuning})
			cases = append(cases, caseReport(testCase, ranked))
		}
		if index == 0 {
			reference = cases
		}
		measure := func(include func(Case) bool) Metrics { return measure(suite.Cases, cases, reference, include) }
		report.Configurations = append(report.Configurations, ConfigurationReport{
			Name:    configuration.Name,
			Dev:     measure(func(c Case) bool { return c.Split == SplitDev }),
			HeldOut: measure(func(c Case) bool { return c.Split == SplitHeldOut }),
			Overall: measure(func(Case) bool { return true }),
		})
		if index == 1 {
			report.Cases = cases
			for _, category := range categories(suite.Cases) {
				report.Categories = append(report.Categories, CategoryReport{
					Category: category, Metrics: measure(func(c Case) bool { return c.Category == category }),
				})
			}
		}
	}
	return report, nil
}

func categories(cases []Case) []string {
	seen := map[string]bool{}
	names := []string{}
	for _, testCase := range cases {
		if !seen[testCase.Category] {
			seen[testCase.Category] = true
			names = append(names, testCase.Category)
		}
	}
	sort.Strings(names)
	return names
}

func caseReport(testCase Case, ranked recall.Result) CaseReport {
	report := CaseReport{
		ID: testCase.ID, Category: testCase.Category, Split: testCase.Split, Cue: testCase.Cue,
		Relevant: append(append([]string{}, testCase.Pages...), testCase.Sources...),
		Pages:    results(ranked.Pages), Sources: results(ranked.Sources),
	}
	for index, page := range report.Pages {
		if contains(testCase.Pages, page.ID) {
			report.PageRank = index + 1
			break
		}
	}
	return report
}

func results(hits []recall.Hit) []Result {
	converted := make([]Result, 0, len(hits))
	for _, hit := range hits {
		converted = append(converted, Result{ID: hit.Document.ID(), Score: hit.Score})
	}
	return converted
}

func measure(cases []Case, reports, reference []CaseReport, include func(Case) bool) Metrics {
	metrics := Metrics{}
	returnedSources, relevantSources, sourceCases := 0, 0, 0
	for index, testCase := range cases {
		if !include(testCase) {
			continue
		}
		result := reports[index]
		if testCase.negative() {
			metrics.Negatives++
			if len(result.Pages) == 0 {
				metrics.PageAbstentions++
			}
			if len(result.Sources) == 0 {
				metrics.SourceAbstentions++
			}
			continue
		}
		metrics.Positives++
		if len(result.Pages) == 0 {
			metrics.ZeroPageMisses++
		}
		if result.PageRank > 0 {
			metrics.PageMRR += 1 / float64(result.PageRank)
			if result.PageRank <= 3 {
				metrics.PageHitAt3++
			}
		}
		first, before := result.PageRank == 1, reference[index].PageRank == 1
		if first {
			metrics.PageHitAt1++
		}
		if before && !first {
			metrics.Rank1Lost++
		}
		if first && !before {
			metrics.Rank1Gained++
		}
		metrics.PageRecallAt3 += share(testCase.Pages, result.Pages, 3)
		metrics.PageRecallAt6 += share(testCase.Pages, result.Pages, 6)
		returnedSources += len(result.Sources)
		for _, source := range result.Sources {
			if contains(testCase.Sources, source.ID) {
				relevantSources++
			}
		}
		if len(testCase.Sources) > 0 {
			sourceCases++
			metrics.SourceRecall += share(testCase.Sources, result.Sources, len(result.Sources))
		}
	}
	metrics.PageMRR = ratio(metrics.PageMRR, metrics.Positives)
	metrics.PageRecallAt3 = ratio(metrics.PageRecallAt3, metrics.Positives)
	metrics.PageRecallAt6 = ratio(metrics.PageRecallAt6, metrics.Positives)
	metrics.SourceRecall = ratio(metrics.SourceRecall, sourceCases)
	metrics.SourcePrecision = ratio(float64(relevantSources), returnedSources)
	return metrics
}

func share(relevant []string, returned []Result, limit int) float64 {
	found := 0
	for _, result := range returned[:min(limit, len(returned))] {
		if contains(relevant, result.ID) {
			found++
		}
	}
	return float64(found) / float64(len(relevant))
}

// ratio rounds to four places so that the baseline stays readable.
func ratio(sum float64, count int) float64 {
	if count == 0 {
		return 0
	}
	return math.Round(sum/float64(count)*10000) / 10000
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
