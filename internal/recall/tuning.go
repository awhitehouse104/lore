package recall

// Tuning selects ranking mechanisms and their strengths. The recall evaluation
// switches them one at a time; production always uses DefaultTuning. A zero
// strength disables its mechanism, except that MetadataBoost is neutral at 1.
type Tuning struct {
	// PooledLanes ranks pages and sources against shared corpus statistics.
	PooledLanes bool
	// PageRequired and SourceRequired are the distinct cue terms a match
	// without a title or alias mention needs.
	PageRequired   int
	SourceRequired int
	// LongCueTerms is the cue length, in distinctive terms, from which every
	// lane needs three matches again: in a passage two shared words are often
	// incidental.
	LongCueTerms int
	// CountAbsentTerms relaxes those counts only for cues that are themselves
	// shorter, not for cues whose other terms are missing from the lane.
	CountAbsentTerms bool
	// RareMetadataIDF admits a page on one term in its title, aliases, or
	// summary whose IDF reaches this value.
	RareMetadataIDF float64
	// MetadataBoost multiplies terms found in title, aliases, or summary.
	MetadataBoost float64
	StemDiscount  float64
	FuzzyDiscount float64
	Acronyms      bool
	// WindowTokens is the passage size in which a source must hold sufficient
	// evidence.
	WindowTokens int
}

// LegacyTuning reproduces the v0.5 ranking, the evaluation's reference point.
func LegacyTuning() Tuning {
	return Tuning{PooledLanes: true, PageRequired: 3, SourceRequired: 3, MetadataBoost: 1}
}

// DefaultTuning is the shipped configuration, selected on the development
// split of eval/recall and checked on its held-out split. RareMetadataIDF and
// MetadataBoost stay off: the first cost abstention and neither improved
// ranking there.
func DefaultTuning() Tuning {
	return Tuning{
		PageRequired: 2, SourceRequired: 3, LongCueTerms: 6, CountAbsentTerms: true,
		MetadataBoost: 1, StemDiscount: 0.8, FuzzyDiscount: 0.65, Acronyms: true, WindowTokens: 80,
	}
}
