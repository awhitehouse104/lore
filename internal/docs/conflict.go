package docs

import (
	"regexp"
	"strings"
)

var conflictPattern = regexp.MustCompile(`(?i)^>\s*\[!conflict\]\s*(.*)$`)

// Conflict is one claim-level disagreement a page keeps visible:
//
//	> [!conflict] Short claim summary
//	> A: claim A — source, date, trust tier
//	> B: claim B — source, date, trust tier
//	> Current use: A
//	> Review after: 2026-09-01
//
// Every block present is open; resolving a conflict means removing its block.
type Conflict struct {
	Claim string
	// Line is the 1-based body line of the block's heading.
	Line       int
	CurrentUse string
	// ReviewAfter is set only when the declared date is valid. ReviewLine is
	// the body line of any non-empty declaration, valid or not.
	ReviewAfter string
	ReviewLine  int
}

// InvalidReviewDate reports a declared review date that is not an ISO date.
func (c Conflict) InvalidReviewDate() bool { return c.ReviewLine > 0 && c.ReviewAfter == "" }

// ParseConflicts returns the conflict blocks of a page body in order. A block
// runs to the first line that is not quoted. Unrecognized lines are ignored,
// as is everything inside fenced code.
func ParseConflicts(body []byte) []Conflict {
	conflicts := []Conflict{}
	fence := ""
	open := false
	for index, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if marker := fenceMarker(line); marker != "" {
			fence, open = marker, false
			continue
		}
		if match := conflictPattern.FindStringSubmatch(line); match != nil {
			conflicts = append(conflicts, Conflict{Claim: strings.TrimSpace(match[1]), Line: index + 1})
			open = true
			continue
		}
		if !strings.HasPrefix(line, ">") {
			open = false
		}
		if !open {
			continue
		}
		name, value, found := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, ">")), ":")
		// In "**Current use:** A" the emphasis closes after the colon, so both
		// sides can carry markers.
		name, value = strings.Trim(name, "*_ \t"), strings.Trim(value, "*_ \t")
		if !found || value == "" {
			continue
		}
		current := &conflicts[len(conflicts)-1]
		switch strings.ToLower(name) {
		case "current use":
			current.CurrentUse = value
		case "review after":
			current.ReviewLine, current.ReviewAfter = index+1, ""
			if _, err := parseDate(value); err == nil {
				current.ReviewAfter = value
			}
		}
	}
	return conflicts
}

// fenceMarker returns the run of backticks or tildes that opens a code fence.
func fenceMarker(line string) string {
	for _, mark := range []string{"`", "~"} {
		if length := len(line) - len(strings.TrimLeft(line, mark)); length >= 3 {
			return line[:length]
		}
	}
	return ""
}
