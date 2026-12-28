// Package recall ranks managed documents against a free-text cue.
//
// Search answers a query the caller composed. Recall answers "what do we
// already know that bears on this text?": the cue is a finding, lead, or
// passage, and the caller does not have to guess keywords. Ranking is
// deterministic lexical evidence only: whole-phrase mentions of page titles
// and aliases, plus BM25 over the cue's distinctive terms, their inflections,
// and close misspellings. Pages and sources are ranked in separate lanes whose
// scores are not comparable. Weak evidence yields an empty lane rather than
// noise.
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
	snippetLead     = 40
	// longCueRequired is the distinct terms a match on a passage needs.
	longCueRequired = 3
	// minimumLaneSize is the least document count assumed for IDF. In a lane of
	// one or two documents every term would otherwise weigh almost nothing, and
	// a young repository could never clear the evidence threshold.
	minimumLaneSize = 10
)

type Options struct {
	PageLimit   int
	SourceLimit int
	// MinScore is the evidence threshold for both lanes. PageMinScore and
	// SourceMinScore override it for one lane.
	MinScore       float64
	PageMinScore   float64
	SourceMinScore float64
	// Tuning replaces the shipped ranking configuration. Only the evaluation
	// harness sets it; nil selects DefaultTuning.
	Tuning *Tuning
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
	// CueTerms are the distinctive cue terms used for ranking, strongest
	// first. They come from the page lane, or from the source lane when no cue
	// term occurs in any page.
	CueTerms []string
}

// Rank scores documents against cue. Callers filter documents by access and
// status before calling.
func Rank(documents []*docs.Document, cue string, options Options) Result {
	return Prepare(documents).Rank(cue, options)
}

// Rank scores the prepared documents against cue.
func (c *Corpus) Rank(cue string, options Options) Result {
	if options.PageLimit <= 0 {
		options.PageLimit = DefaultPageLimit
	}
	if options.SourceLimit <= 0 {
		options.SourceLimit = DefaultSourceLimit
	}
	if options.MinScore <= 0 {
		options.MinScore = DefaultMinScore
	}
	if options.PageMinScore <= 0 {
		options.PageMinScore = options.MinScore
	}
	if options.SourceMinScore <= 0 {
		options.SourceMinScore = options.MinScore
	}
	tuning := DefaultTuning()
	if options.Tuning != nil {
		tuning = *options.Tuning
	}
	result := Result{Pages: []Hit{}, Sources: []Hit{}, CueTerms: []string{}}
	surfaces := splitTokens(cue)
	if len(surfaces) == 0 || len(c.pages.documents)+len(c.sources.documents) == 0 {
		return result
	}
	lowered := make([]string, len(surfaces))
	for index, surface := range surfaces {
		lowered[index] = strings.ToLower(surface)
	}
	cuePhrase := " " + strings.Join(lowered, " ") + " "

	terms := c.cueTerms(surfaces, tuning)
	pages := c.match(&c.pages, terms, tuning)
	sources := c.match(&c.sources, terms, tuning)
	if tuning.PooledLanes {
		poolStatistics(pages, sources)
	} else {
		pages.total = max(pages.total, minimumLaneSize)
		sources.total = max(sources.total, minimumLaneSize)
	}
	pages.weigh()
	sources.weigh()

	pageHits := pages.rankPages(cuePhrase, options.PageMinScore, tuning)
	sourceHits := sources.rankSources(options.SourceMinScore, tuning)
	result.Pages = finish(pages, pageHits, options.PageLimit)
	result.Sources = finish(sources, sourceHits, options.SourceLimit)
	result.CueTerms = pages.labels(pages.weights)
	if len(result.CueTerms) == 0 {
		result.CueTerms = sources.labels(sources.weights)
	}
	return result
}

// cueTerm is one distinctive idea in the cue. Inflections of one word form a
// single term, so they cannot satisfy a match count twice.
type cueTerm struct {
	label string
	// exact holds every cue spelling of the term.
	exact []string
	stem  string
	// short marks a two-character term, which is never sufficient evidence.
	short bool
}

// cueTerms returns the distinctive terms of the cue in first-use order.
func (c *Corpus) cueTerms(surfaces []string, tuning Tuning) []cueTerm {
	terms := []cueTerm{}
	byKey := map[string]int{}
	for _, surface := range surfaces {
		if len([]rune(surface)) == acronymLen {
			if !tuning.Acronyms || !(isAcronym(surface) || c.shortNames[surface]) || byKeyHas(byKey, surface) {
				continue
			}
			byKey[surface] = len(terms)
			terms = append(terms, cueTerm{label: surface, exact: []string{surface}, short: true})
			continue
		}
		token := strings.ToLower(surface)
		if len([]rune(token)) < minimumTermLen || stopwords[token] {
			continue
		}
		key, stemmed := token, ""
		if tuning.StemDiscount > 0 {
			stemmed = stem(token)
			key = stemmed
		}
		if index, seen := byKey[key]; seen {
			if !contains(terms[index].exact, token) {
				terms[index].exact = append(terms[index].exact, token)
			}
			continue
		}
		byKey[key] = len(terms)
		terms = append(terms, cueTerm{label: token, exact: []string{token}, stem: stemmed})
	}
	return terms
}

func byKeyHas(byKey map[string]int, key string) bool {
	_, ok := byKey[key]
	return ok
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// occurrence is one document token that matches a cue term.
type occurrence struct {
	position int
	term     int
	quality  float64
}

type matchedDocument struct {
	*preparedDocument
	occurrences []occurrence
}

// laneMatch holds everything known about one lane for one cue.
type laneMatch struct {
	terms         []cueTerm
	documents     []matchedDocument
	frequency     []int
	total         int
	averageLength float64
	// weights maps the kept term indexes to their IDF.
	weights map[int]float64
}

// match finds every occurrence of the cue terms in one lane. Exact spellings
// have quality 1, inflections and misspellings their configured discounts.
func (c *Corpus) match(lane *lane, terms []cueTerm, tuning Tuning) *laneMatch {
	type assignment struct {
		term    int
		quality float64
	}
	assigned := map[int32]assignment{}
	assign := func(word int32, term int, quality float64) {
		if existing, ok := assigned[word]; !ok || quality > existing.quality {
			assigned[word] = assignment{term: term, quality: quality}
		}
	}
	unknown := []int{}
	for index, term := range terms {
		known := false
		for _, spelling := range term.exact {
			if word, ok := c.words[spelling]; ok {
				assign(word, index, 1)
				known = true
			}
		}
		if term.stem != "" {
			for _, word := range c.stems[term.stem] {
				assign(word, index, tuning.StemDiscount)
				known = true
			}
		}
		if !known && !term.short {
			unknown = append(unknown, index)
		}
	}
	if tuning.FuzzyDiscount > 0 {
		for _, index := range unknown {
			for _, word := range c.misspellings(lane, terms[index].label, tuning.StemDiscount > 0) {
				assign(word, index, tuning.FuzzyDiscount)
			}
		}
	}

	match := &laneMatch{
		terms: terms, frequency: make([]int, len(terms)),
		total: len(lane.documents), averageLength: lane.averageLength,
	}
	for index := range lane.documents {
		document := matchedDocument{preparedDocument: &lane.documents[index]}
		seen := map[int]bool{}
		if len(assigned) > 0 {
			for position, word := range document.tokens {
				if found, ok := assigned[word]; ok {
					document.occurrences = append(document.occurrences, occurrence{position, found.term, found.quality})
					seen[found.term] = true
				}
			}
		}
		for term := range terms {
			// A two-character name declared by the page matches the cue's exact
			// spelling, or any spelling of an uppercase acronym.
			if terms[term].short && !seen[term] && document.declares(terms[term].label) {
				document.occurrences = append([]occurrence{{0, term, 1}}, document.occurrences...)
				seen[term] = true
			}
		}
		for term := range seen {
			match.frequency[term]++
		}
		match.documents = append(match.documents, document)
	}
	return match
}

// poolStatistics gives both lanes one shared set of corpus statistics.
func poolStatistics(left, right *laneMatch) {
	total := left.total + right.total
	average := (left.averageLength*float64(left.total) + right.averageLength*float64(right.total)) / float64(total)
	for term := range left.frequency {
		sum := left.frequency[term] + right.frequency[term]
		left.frequency[term], right.frequency[term] = sum, sum
	}
	left.total, right.total = total, total
	left.averageLength, right.averageLength = average, average
}

// weigh computes the IDF weight of each term that occurs in the lane, keeping
// at most MaximumCueTerms of the rarest.
func (m *laneMatch) weigh() {
	if m.averageLength == 0 {
		m.averageLength = 1
	}
	m.weights = map[int]float64{}
	for term, frequency := range m.frequency {
		if frequency > 0 {
			df := float64(frequency)
			m.weights[term] = math.Log(1 + (float64(m.total)-df+0.5)/(df+0.5))
		}
	}
	if len(m.weights) > MaximumCueTerms {
		for _, term := range m.ordered(m.weights)[MaximumCueTerms:] {
			delete(m.weights, term)
		}
	}
}

func (m *laneMatch) ordered(weights map[int]float64) []int {
	terms := make([]int, 0, len(weights))
	for term := range weights {
		terms = append(terms, term)
	}
	sort.Slice(terms, func(i, j int) bool {
		if weights[terms[i]] != weights[terms[j]] {
			return weights[terms[i]] > weights[terms[j]]
		}
		return m.terms[terms[i]].label < m.terms[terms[j]].label
	})
	return terms
}

func (m *laneMatch) labels(weights map[int]float64) []string {
	labels := make([]string, 0, len(weights))
	for _, term := range m.ordered(weights) {
		labels = append(labels, m.terms[term].label)
	}
	return labels
}

// required is the number of distinct terms a match without a mention needs.
func (m *laneMatch) required(base int, tuning Tuning) int {
	if tuning.LongCueTerms > 0 && len(m.terms) >= tuning.LongCueTerms {
		base = max(base, longCueRequired)
	}
	available := len(m.weights)
	if tuning.CountAbsentTerms {
		// Terms the lane has never seen still show that the cue is about more
		// than the few words it happens to share.
		available = len(m.terms)
	}
	return max(1, min(base, available))
}

// evidence is the matched part of a document or of one source window.
type evidence struct {
	contributions map[int]float64
	score         float64
	from, to      int
}

// admits reports whether evidence has enough distinct terms, at least one of
// them longer than an acronym.
func (m *laneMatch) admits(found evidence, required int) bool {
	if len(found.contributions) < required {
		return false
	}
	for term := range found.contributions {
		if !m.terms[term].short {
			return true
		}
	}
	return false
}

// score computes BM25 over occurrences. lengthRatio is the text length over
// the average length; boosted reports positions that carry extra weight.
func (m *laneMatch) score(occurrences []occurrence, lengthRatio, boost float64, boostedBefore int) evidence {
	type tally struct {
		count   float64
		quality float64
		boosted bool
	}
	tallies := map[int]tally{}
	for _, found := range occurrences {
		if _, kept := m.weights[found.term]; !kept {
			continue
		}
		current := tallies[found.term]
		current.count++
		current.quality = max(current.quality, found.quality)
		current.boosted = current.boosted || found.position < boostedBefore
		tallies[found.term] = current
	}
	result := evidence{contributions: make(map[int]float64, len(tallies))}
	for term := range m.terms {
		current, ok := tallies[term]
		if !ok {
			continue
		}
		contribution := m.weights[term] * current.quality * current.count * (bm25K1 + 1) /
			(current.count + bm25K1*(1-bm25B+bm25B*lengthRatio))
		if current.boosted {
			contribution *= boost
		}
		result.contributions[term] = contribution
		// Summing in term order keeps floating-point results repeatable.
		result.score += contribution
	}
	return result
}

type rankedDocument struct {
	Hit
	matched  matchedDocument
	from, to int
}

func (m *laneMatch) hit(document matchedDocument, found evidence, mentions []string) rankedDocument {
	labels := m.labels(found.contributions)
	if len(labels) > reasonTermLimit {
		labels = labels[:reasonTermLimit]
	}
	return rankedDocument{
		Hit: Hit{
			Document: document.document, Mentions: mentions, Terms: labels,
			Score: math.Round(found.score*100) / 100,
		},
		matched: document, from: found.from, to: found.to,
	}
}

func (m *laneMatch) rankPages(cuePhrase string, minScore float64, tuning Tuning) []rankedDocument {
	hits := []rankedDocument{}
	required := m.required(tuning.PageRequired, tuning)
	for _, document := range m.documents {
		found := m.score(document.occurrences, float64(len(document.tokens))/m.averageLength, tuning.MetadataBoost, document.metadataEnd)
		found.from, found.to = document.bodyStart, len(document.tokens)
		mentioned := mentions(document.document, cuePhrase)
		if len(mentioned) > 0 {
			found.score += mentionBonus
		} else if found.score < minScore || !(m.admits(found, required) || m.rareMetadata(document, tuning)) {
			continue
		}
		hits = append(hits, m.hit(document, found, mentioned))
	}
	return hits
}

// rareMetadata reports whether a page's title, aliases, or summary contain a
// cue term that few pages use.
func (m *laneMatch) rareMetadata(document matchedDocument, tuning Tuning) bool {
	if tuning.RareMetadataIDF <= 0 {
		return false
	}
	for _, found := range document.occurrences {
		if found.position < document.metadataEnd && !m.terms[found.term].short && m.weights[found.term] >= tuning.RareMetadataIDF {
			return true
		}
	}
	return false
}

func (m *laneMatch) rankSources(minScore float64, tuning Tuning) []rankedDocument {
	hits := []rankedDocument{}
	required := m.required(tuning.SourceRequired, tuning)
	for _, document := range m.documents {
		whole := m.score(document.occurrences, float64(len(document.tokens))/m.averageLength, 1, 0)
		whole.from, whole.to = document.bodyStart, len(document.tokens)
		if whole.score < minScore || !m.admits(whole, required) {
			if tuning.WindowTokens <= 0 {
				continue
			}
		}
		if tuning.WindowTokens > 0 {
			window, ok := m.bestWindow(document, required, minScore, tuning.WindowTokens)
			if !ok {
				continue
			}
			whole = window
		}
		hits = append(hits, m.hit(document, whole, nil))
	}
	return hits
}

// bestWindow returns the strongest passage of a source that is sufficient
// evidence by itself. Windows overlap by half. Without this, a long capture
// matches a cue whose words merely occur somewhere in it.
func (m *laneMatch) bestWindow(document matchedDocument, required int, minScore float64, size int) (evidence, bool) {
	best, found := evidence{}, false
	all := document.occurrences
	// Tags describe the whole source, so they support every window.
	tags := 0
	for tags < len(all) && all[tags].position < document.bodyStart {
		tags++
	}
	first := tags
	for start := document.bodyStart; start < len(document.tokens); start += max(1, size/2) {
		for first < len(all) && all[first].position < start {
			first++
		}
		last := first
		for last < len(all) && all[last].position < start+size {
			last++
		}
		if last == first {
			continue
		}
		window := m.score(append(append([]occurrence{}, all[:tags]...), all[first:last]...), 1, 1, 0)
		window.from, window.to = start, min(start+size, len(document.tokens))
		if window.score >= minScore && m.admits(window, required) && (!found || window.score > best.score) {
			best, found = window, true
		}
	}
	return best, found
}

// finish orders and bounds one lane, then locates each hit's best line.
func finish(m *laneMatch, ranked []rankedDocument, limit int) []Hit {
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Score != ranked[j].Score {
			return ranked[i].Score > ranked[j].Score
		}
		return ranked[i].Document.Path < ranked[j].Document.Path
	})
	hits := make([]Hit, 0, min(len(ranked), limit))
	for _, entry := range ranked[:min(len(ranked), limit)] {
		entry.Line, entry.Snippet = m.bestLine(entry)
		hits = append(hits, entry.Hit)
	}
	return hits
}

// bestLine returns the body line holding the most matched term weight between
// the hit's token bounds.
func (m *laneMatch) bestLine(hit rankedDocument) (int, string) {
	document := hit.matched
	bestIndex, bestScore, bestToken := -1, 0.0, 0
	line, score, token := -1, 0.0, 0
	var seen map[int]bool
	flush := func() {
		if line >= 0 && score > bestScore {
			bestIndex, bestScore, bestToken = line, score, token
		}
	}
	for _, found := range document.occurrences {
		weight, kept := m.weights[found.term]
		if !kept || found.position < hit.from || found.position >= hit.to {
			continue
		}
		current := document.lineOf(found.position)
		if current != line {
			flush()
			line, score, token, seen = current, 0, found.position-document.lineStarts[current], map[int]bool{}
		}
		if !seen[found.term] {
			seen[found.term] = true
			score += weight * found.quality
		}
	}
	flush()
	if bestIndex < 0 {
		return 0, ""
	}
	text := strings.Split(string(document.document.Body), "\n")[bestIndex]
	firstBodyLine := strings.Count(string(document.document.Data[:document.document.BodyOffset]), "\n") + 1
	return firstBodyLine + bestIndex, excerpt(text, bestToken)
}

// excerpt bounds a line to snippetLimit runes, starting shortly before the
// given token when the beginning of the line would not show it.
func excerpt(line string, token int) string {
	trimmed := strings.TrimSpace(line)
	runes := []rune(trimmed)
	if len(runes) <= snippetLimit {
		return trimmed
	}
	offset, inToken := 0, false
	for index, r := range runes {
		letter := unicode.IsLetter(r) || unicode.IsNumber(r)
		if letter && !inToken {
			if token == 0 {
				offset = index
				break
			}
			token--
		}
		inToken = letter
	}
	if offset < snippetLimit-snippetLead {
		return string(runes[:snippetLimit]) + "…"
	}
	start := offset - snippetLead
	for start < offset && !unicode.IsSpace(runes[start-1]) {
		start++
	}
	end := min(start+snippetLimit, len(runes))
	result := "…" + string(runes[start:end])
	if end < len(runes) {
		result += "…"
	}
	return result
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
