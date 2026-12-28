package recall

import "strings"

// minimumStem keeps short words whole, so that unrelated words such as "king"
// and "red" are never reduced to a shared fragment.
const minimumStem = 4

// stem reduces common English inflections to a shared key. It is deliberately
// small: keys are only compared with each other and never shown, and callers
// always prefer an exact spelling. Tokens with digits or non-ASCII letters are
// returned unchanged.
func stem(token string) string {
	for index := 0; index < len(token); index++ {
		if token[index] < 'a' || token[index] > 'z' {
			return token
		}
	}
	word := singular(token)
	if base, ok := cut(word, "ly"); ok {
		word = base
	}
	switch {
	case strings.HasSuffix(word, "eed"):
	case strings.HasSuffix(word, "ed"), strings.HasSuffix(word, "ing"):
		base, ok := cut(word, "ed")
		if !ok {
			base, ok = cut(word, "ing")
		}
		if ok {
			word = undouble(base)
			word, _ = cut(word, "at")
		}
	case strings.HasSuffix(word, "tion"), strings.HasSuffix(word, "sion"):
		// "consolidation" loses "ion"; short words such as "station" stay whole.
		if len(word)-len("ion") > minimumStem {
			word = strings.TrimSuffix(word, "ion")
			word, _ = cut(word, "at")
		}
	case strings.HasSuffix(word, "ate"):
		word, _ = cut(word, "ate")
	}
	word, _ = cut(word, "ment")
	word, _ = cut(word, "e")
	if strings.HasSuffix(word, "ll") {
		word, _ = cut(word, "l")
	}
	return word
}

func singular(word string) string {
	switch {
	case strings.HasSuffix(word, "ies") && len(word) > minimumStem:
		return strings.TrimSuffix(word, "ies") + "y"
	case strings.HasSuffix(word, "ss"), strings.HasSuffix(word, "us"), strings.HasSuffix(word, "is"):
		return word
	}
	for _, ending := range []string{"sses", "xes", "zes", "ches", "shes"} {
		if strings.HasSuffix(word, ending) {
			if base, ok := cut(word, "es"); ok {
				return base
			}
		}
	}
	word, _ = cut(word, "s")
	return word
}

// undouble turns "plann" into "plan" but keeps "ss" and "ll" for later rules.
func undouble(word string) string {
	last := len(word) - 1
	if last < minimumStem || word[last] != word[last-1] || strings.IndexByte("aeiousl", word[last]) >= 0 {
		return word
	}
	return word[:last]
}

// cut removes suffix when a sufficiently long stem remains.
func cut(word, suffix string) (string, bool) {
	if !strings.HasSuffix(word, suffix) || len(word)-len(suffix) < minimumStem {
		return word, false
	}
	return word[:len(word)-len(suffix)], true
}
