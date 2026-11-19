// Package recall ranks managed documents against a free-text cue.
//
// Search answers a query the caller composed. Recall answers "what do we
// already know that bears on this text?": the cue is a finding, lead, or
// passage, and the caller does not have to guess keywords. Ranking is
// deterministic lexical evidence only: whole-phrase mentions of page titles
// and aliases, plus BM25 over the cue's distinctive terms. Weak evidence
// yields an empty result rather than noise.
package recall

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"lore/internal/docs"
)

const (
	DefaultPageLimit   = 6
	DefaultSourceLimit = 4
	MaximumLimit       = 50
	DefaultMinScore    = 3.0
	MaximumCueTerms    = 40

	mentionBonus    = 10.0
	minimumTermLen  = 3
	minimumAliasLen = 3
	bm25K1          = 1.2
	bm25B           = 0.75
	reasonTermLimit = 6
	snippetLimit    = 240
)

type Options struct {
	PageLimit   int
	SourceLimit int
	MinScore    float64
}

type Hit struct {
	Document *docs.Document
	Score    float64
	// Mentions lists page titles or aliases found verbatim in the cue.
	Mentions []string
	// Terms lists the matched cue terms that contributed most, strongest first.
	Terms   []string
	Line    int
	Snippet string
}

type Result struct {
	Pages   []Hit
	Sources []Hit
	// CueTerms are the distinctive cue terms used for ranking, strongest first.
	CueTerms []string
}

type documentTerms struct {
	document *docs.Document
	counts   map[string]int
	length   int
}

// Rank scores documents against cue. Callers filter documents by access and
// status before calling.
func Rank(documents []*docs.Document, cue string, options Options) Result {
	if options.PageLimit <= 0 {
		options.PageLimit = DefaultPageLimit
	}
	if options.SourceLimit <= 0 {
		options.SourceLimit = DefaultSourceLimit
	}
	if options.MinScore <= 0 {
		options.MinScore = DefaultMinScore
	}
	result := Result{Pages: []Hit{}, Sources: []Hit{}, CueTerms: []string{}}
	cueTokens := Tokenize(cue)
	if len(cueTokens) == 0 || len(documents) == 0 {
		return result
	}

	corpus := make([]documentTerms, 0, len(documents))
	frequency := map[string]int{}
	totalLength := 0
	for _, document := range documents {
		tokens := Tokenize(documentText(document))
		counts := make(map[string]int, len(tokens))
		for _, token := range tokens {
			counts[token]++
		}
		for token := range counts {
			frequency[token]++
		}
		corpus = append(corpus, documentTerms{document: document, counts: counts, length: len(tokens)})
		totalLength += len(tokens)
	}
	averageLength := float64(totalLength) / float64(len(corpus))
	if averageLength == 0 {
		averageLength = 1
	}

	weights := cueWeights(cueTokens, frequency, len(corpus))
	result.CueTerms = orderedTerms(weights)
	required := 3
	if len(weights) < required {
		required = len(weights)
	}
	cuePhrase := " " + strings.Join(cueTokens, " ") + " "

	for _, entry := range corpus {
		hit := Hit{Document: entry.document}
		matched := map[string]float64{}
		for term, weight := range weights {
			count := entry.counts[term]
			if count == 0 {
				continue
			}
			tf := float64(count)
			normalized := tf * (bm25K1 + 1) / (tf + bm25K1*(1-bm25B+bm25B*float64(entry.length)/averageLength))
			contribution := weight * normalized
			matched[term] = contribution
			hit.Score += contribution
		}
		hit.Mentions = mentions(entry.document, cuePhrase)
		if len(hit.Mentions) > 0 {
			hit.Score += mentionBonus
		}
		if len(hit.Mentions) == 0 && (len(matched) < required || required == 0 || hit.Score < options.MinScore) {
			continue
		}
		hit.Terms = orderedTerms(matched)
		if len(hit.Terms) > reasonTermLimit {
			hit.Terms = hit.Terms[:reasonTermLimit]
		}
		hit.Line, hit.Snippet = bestLine(entry.document, weights)
		hit.Score = math.Round(hit.Score*100) / 100
		if entry.document.Page != nil {
			result.Pages = append(result.Pages, hit)
		} else {
			result.Sources = append(result.Sources, hit)
		}
	}
	sortHits(result.Pages)
	sortHits(result.Sources)
	if len(result.Pages) > options.PageLimit {
		result.Pages = result.Pages[:options.PageLimit]
	}
	if len(result.Sources) > options.SourceLimit {
		result.Sources = result.Sources[:options.SourceLimit]
	}
	return result
}

// Tokenize lowercases value and splits it on anything that is not a letter or
// number, matching Lore search tokenization.
func Tokenize(value string) []string {
	return strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func documentText(document *docs.Document) string {
	var builder strings.Builder
	if document.Page != nil {
		builder.WriteString(document.Page.Title)
		builder.WriteByte('\n')
		builder.WriteString(strings.Join(document.Page.Aliases, "\n"))
		builder.WriteByte('\n')
		builder.WriteString(document.Page.Summary)
		builder.WriteByte('\n')
	}
	builder.WriteString(strings.Join(document.Tags(), "\n"))
	builder.WriteByte('\n')
	builder.Write(document.Body)
	return builder.String()
}

// cueWeights returns the IDF weight of each distinctive cue term that occurs
// somewhere in the corpus, keeping at most MaximumCueTerms of the rarest.
func cueWeights(cueTokens []string, frequency map[string]int, total int) map[string]float64 {
	weights := map[string]float64{}
	for _, token := range cueTokens {
		if _, seen := weights[token]; seen {
			continue
		}
		if len([]rune(token)) < minimumTermLen || stopwords[token] {
			continue
		}
		df := frequency[token]
		if df == 0 {
			continue
		}
		weights[token] = math.Log(1 + (float64(total)-float64(df)+0.5)/(float64(df)+0.5))
	}
	if len(weights) <= MaximumCueTerms {
		return weights
	}
	kept := map[string]float64{}
	for _, term := range orderedTerms(weights)[:MaximumCueTerms] {
		kept[term] = weights[term]
	}
	return kept
}

func orderedTerms(weights map[string]float64) []string {
	terms := make([]string, 0, len(weights))
	for term := range weights {
		terms = append(terms, term)
	}
	sort.Slice(terms, func(i, j int) bool {
		if weights[terms[i]] != weights[terms[j]] {
			return weights[terms[i]] > weights[terms[j]]
		}
		return terms[i] < terms[j]
	})
	return terms
}

func mentions(document *docs.Document, cuePhrase string) []string {
	if document.Page == nil {
		return nil
	}
	var found []string
	seen := map[string]bool{}
	for _, name := range append([]string{document.Page.Title}, document.Page.Aliases...) {
		tokens := Tokenize(name)
		normalized := strings.Join(tokens, " ")
		if len([]rune(normalized)) < minimumAliasLen || seen[normalized] {
			continue
		}
		if len(tokens) == 1 && stopwords[normalized] {
			continue
		}
		if strings.Contains(cuePhrase, " "+normalized+" ") {
			seen[normalized] = true
			found = append(found, name)
		}
	}
	return found
}

func bestLine(document *docs.Document, weights map[string]float64) (int, string) {
	firstBodyLine := strings.Count(string(document.Data[:document.BodyOffset]), "\n") + 1
	bestIndex, bestScore, bestText := -1, 0.0, ""
	for index, line := range strings.Split(string(document.Body), "\n") {
		score := 0.0
		seen := map[string]bool{}
		for _, token := range Tokenize(line) {
			if weight, ok := weights[token]; ok && !seen[token] {
				seen[token] = true
				score += weight
			}
		}
		if score > bestScore {
			bestIndex, bestScore, bestText = index, score, line
		}
	}
	if bestIndex < 0 {
		return 0, ""
	}
	return firstBodyLine + bestIndex, truncate(strings.TrimSpace(bestText), snippetLimit)
}

func truncate(value string, maximum int) string {
	runes := []rune(value)
	if len(runes) <= maximum {
		return value
	}
	return string(runes[:maximum]) + "…"
}

func sortHits(hits []Hit) {
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Document.Path < hits[j].Document.Path
	})
}

var stopwords = func() map[string]bool {
	words := strings.Fields(`a about above after again against all also am an and any are as at be because been
before being below between both but by can could did do does doing down during each few for from further had
has have having he her here hers him his how however i if in into is it its just may me might more most must my
no nor not now of off on once one only or other our ours out over own same she should so some such than that the
their theirs them then there these they this those through to too under until up us very was we were what when
where which while who whom why will with within without would you your yours`)
	set := make(map[string]bool, len(words))
	for _, word := range words {
		set[word] = true
	}
	return set
}()
