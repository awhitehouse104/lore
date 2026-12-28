package recall

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"lore/internal/docs"
	"lore/internal/search"
)

const acronymLen = 2

// Corpus holds tokenized documents so that several cues can be ranked without
// reading them again.
type Corpus struct {
	pages   lane
	sources lane
	// words assigns an identifier to every token. A two-letter uppercase token
	// keeps its case, so an acronym never matches an ordinary short word.
	words map[string]int32
	// stems groups word identifiers by stem.
	stems map[string][]int32
	// shortNames holds the two-character titles and aliases pages declare.
	shortNames map[string]bool
}

type lane struct {
	documents     []preparedDocument
	averageLength float64
	// vocabulary counts the documents containing each word.
	vocabulary map[int32]int
}

type preparedDocument struct {
	document *docs.Document
	// tokens lists title, aliases, and summary up to metadataEnd, then tags up
	// to bodyStart, then the body.
	tokens      []int32
	metadataEnd int
	bodyStart   int
	// lineStarts holds the position of the first token at or after the start
	// of each body line.
	lineStarts []int
	shortNames []string
}

// Prepare tokenizes documents into a page lane and a source lane.
func Prepare(documents []*docs.Document) *Corpus {
	corpus := &Corpus{words: map[string]int32{}, stems: map[string][]int32{}, shortNames: map[string]bool{}}
	corpus.pages.vocabulary = map[int32]int{}
	corpus.sources.vocabulary = map[int32]int{}
	for _, document := range documents {
		target := &corpus.sources
		if document.Page != nil {
			target = &corpus.pages
		}
		prepared := corpus.prepare(document)
		seen := make(map[int32]struct{}, len(prepared.tokens)/2)
		for _, word := range prepared.tokens {
			if _, ok := seen[word]; !ok {
				seen[word] = struct{}{}
				target.vocabulary[word]++
			}
		}
		target.documents = append(target.documents, prepared)
		target.averageLength += float64(len(prepared.tokens))
	}
	for _, target := range []*lane{&corpus.pages, &corpus.sources} {
		if len(target.documents) > 0 {
			target.averageLength /= float64(len(target.documents))
		}
	}
	for word, identifier := range corpus.words {
		if utf8.RuneCountInString(word) >= minimumTermLen {
			key := stem(word)
			corpus.stems[key] = append(corpus.stems[key], identifier)
		}
	}
	return corpus
}

func (c *Corpus) prepare(document *docs.Document) preparedDocument {
	prepared := preparedDocument{document: document}
	add := func(text string) {
		for _, surface := range splitTokens(text) {
			prepared.tokens = append(prepared.tokens, c.word(surface))
		}
	}
	if page := document.Page; page != nil {
		for _, name := range append([]string{page.Title}, page.Aliases...) {
			add(name)
			if name = strings.TrimSpace(name); utf8.RuneCountInString(name) == acronymLen && !shortStopwords[strings.ToUpper(name)] {
				prepared.shortNames = append(prepared.shortNames, name)
				c.shortNames[name] = true
			}
		}
		add(page.Summary)
	}
	prepared.metadataEnd = len(prepared.tokens)
	for _, tag := range document.Tags() {
		add(tag)
	}
	prepared.bodyStart = len(prepared.tokens)
	for _, line := range strings.Split(string(document.Body), "\n") {
		prepared.lineStarts = append(prepared.lineStarts, len(prepared.tokens))
		add(line)
	}
	return prepared
}

func (c *Corpus) word(surface string) int32 {
	if !isAcronym(surface) {
		surface = strings.ToLower(surface)
	}
	identifier, ok := c.words[surface]
	if !ok {
		identifier = int32(len(c.words))
		c.words[strings.Clone(surface)] = identifier
	}
	return identifier
}

// lineOf returns the index of the body line containing a token position.
func (d *preparedDocument) lineOf(position int) int {
	return sort.Search(len(d.lineStarts), func(index int) bool { return d.lineStarts[index] > position }) - 1
}

func (d *preparedDocument) declares(short string) bool {
	for _, name := range d.shortNames {
		if name == short || (isAcronym(short) && strings.EqualFold(name, short)) {
			return true
		}
	}
	return false
}

// misspellings returns the lane's words within one edit of an unknown cue
// token, plus their inflections. Tokens containing a digit never match
// approximately in either direction: neighboring versions, years, and amounts
// are different facts, not typing errors.
func (c *Corpus) misspellings(lane *lane, token string, inflections bool) []int32 {
	length := utf8.RuneCountInString(token)
	if length < search.MinimumAutoFuzzyTokenRunes || length > search.MaximumFuzzyTokenRunes || hasDigit(token) {
		return nil
	}
	vocabulary := []search.VocabularyTerm{}
	for word, identifier := range c.words {
		frequency := lane.vocabulary[identifier]
		if difference := utf8.RuneCountInString(word) - length; frequency == 0 || difference < -1 || difference > 1 || hasDigit(word) {
			continue
		}
		vocabulary = append(vocabulary, search.VocabularyTerm{Term: word, DocumentFrequency: frequency})
	}
	sort.Slice(vocabulary, func(i, j int) bool { return vocabulary[i].Term < vocabulary[j].Term })
	plan := search.FuzzyPlan{Targets: []search.FuzzyTarget{{Term: token, RuneLength: length, MaxDistance: 1}}}
	found := []int32{}
	for _, expansion := range search.SelectFuzzyExpansions(plan, vocabulary) {
		found = append(found, c.words[expansion.DocumentTerm])
		if inflections {
			found = append(found, c.stems[stem(expansion.DocumentTerm)]...)
		}
	}
	return found
}

func hasDigit(value string) bool {
	return strings.IndexFunc(value, unicode.IsDigit) >= 0
}

// isAcronym reports whether a surface token is a two-letter uppercase acronym
// rather than a capitalized short word.
func isAcronym(surface string) bool {
	if utf8.RuneCountInString(surface) != acronymLen || shortStopwords[surface] {
		return false
	}
	for _, r := range surface {
		if !unicode.IsUpper(r) {
			return false
		}
	}
	return true
}

var shortStopwords = func() map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields("AM AN AS AT BE BY DO IF IN IS IT ME MY NO OF ON OR SO TO UP WE") {
		set[word] = true
	}
	return set
}()

// Tokenize lowercases value and splits it on anything that is not a letter or
// number, matching Lore search tokenization.
func Tokenize(value string) []string {
	return splitTokens(strings.ToLower(value))
}

func splitTokens(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}
