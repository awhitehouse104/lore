package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"lore/internal/core"
	captureinput "lore/internal/input"
	"lore/internal/lint"
	"lore/internal/output"
	"lore/internal/recall"
)

// flagSet is a small declarative parser for the single-writer commands. It
// keeps Lore's flag conventions: --name VALUE or --name=VALUE, repeatable
// list flags, and --repo/--json accepted after the command name.
type flagSet struct {
	command string
	usage   string
	values  map[string]*string
	bools   map[string]*bool
	lists   map[string]*[]string
	// maxArgs bounds positional arguments; -1 means unbounded.
	maxArgs int
}

func (f flagSet) parse(args []string, help io.Writer) (positional []string, helped bool, apiErr *core.APIError) {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--help" || arg == "-h" {
			fmt.Fprintln(help, f.usage)
			return nil, true, nil
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		name := arg
		if cut := strings.Index(arg, "="); cut >= 0 {
			name = arg[:cut]
		}
		if target, ok := f.bools[name]; ok && name == arg {
			*target = true
			continue
		}
		if target, ok := f.values[name]; ok {
			value, next, err := flagValue(args, index, name)
			if err != nil {
				return nil, false, err
			}
			*target, index = value, next
			continue
		}
		if target, ok := f.lists[name]; ok {
			value, next, err := flagValue(args, index, name)
			if err != nil {
				return nil, false, err
			}
			*target = append(*target, value)
			index = next
			continue
		}
		return nil, false, core.NewError(core.ExitUsage, "unknown_flag", fmt.Sprintf("lore %s: unknown flag %q", f.command, arg))
	}
	if f.maxArgs >= 0 && len(positional) > f.maxArgs {
		if f.maxArgs == 0 {
			return nil, false, core.NewError(core.ExitUsage, "unexpected_argument", fmt.Sprintf("lore %s does not accept positional arguments", f.command))
		}
		return nil, false, core.NewError(core.ExitUsage, "unexpected_argument", fmt.Sprintf("lore %s accepts at most %d positional argument(s)", f.command, f.maxArgs))
	}
	return positional, false, nil
}

func parseIntFlag(name, value string, fallback, minimum, maximum int) (int, *core.APIError) {
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0, core.NewError(core.ExitUsage, "invalid_limit", fmt.Sprintf("%s must be between %d and %d", name, minimum, maximum))
	}
	return parsed, nil
}

func emitJSON(s streams, name string, value any) int {
	if err := output.JSON(s.out, value); err != nil {
		return emitOperationError(s, false, fmt.Errorf("write %s output: %w", name, err))
	}
	return core.ExitOK
}

func runSave(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput, message := global.repo, global.json || hasFlag(args, "--json"), ""
	flags := flagSet{
		command: "save",
		usage: `Usage: lore [--repo PATH] save [-m|--message TEXT] [--json]

Commit direct edits to pages/ and sources/ as one Git commit. Before
committing, save sets today's UTC updated date on every changed page whose
date is older, stamps each cited source as integrated into the pages citing
it, and runs full lint. A lint error stops the save with nothing committed.

This is the single-writer alternative to preview and commit. Do not use it in
a repository that other agents write to concurrently.`,
		values: map[string]*string{"--repo": &repoPath, "--message": &message, "-m": &message},
		bools:  map[string]*bool{"--json": &jsonOutput},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Save(ctx, core.SaveOptions{Message: message})
	var lintFailure *core.APIError
	if err != nil && !(errors.As(err, &lintFailure) && lintFailure.Code == "lint_failed") {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		if code := emitJSON(s, "save", result); code != core.ExitOK {
			return code
		}
	} else {
		for _, finding := range result.Lint.Findings {
			printLintFinding(s.out, finding)
		}
		for _, path := range result.UpdatedBumped {
			fmt.Fprintf(s.out, "updated date set: %s\n", path)
		}
		for _, path := range result.SourcesStamped {
			fmt.Fprintf(s.out, "integrated: %s\n", path)
		}
		switch {
		case err != nil:
			fmt.Fprintf(s.err, "lore: %s\n", lintFailure.Message)
		case result.Committed:
			fmt.Fprintf(s.out, "Saved %d path(s) in %s\n", len(result.Paths), shortHash(result.Commit))
		default:
			fmt.Fprintln(s.out, "Nothing to save")
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(s.err, "warning: %s\n", warning)
		}
	}
	if err != nil {
		return lintFailure.ExitCode
	}
	return core.ExitOK
}

func printLintFinding(w io.Writer, finding lint.Finding) {
	location := finding.Path
	if finding.Line > 0 {
		location = fmt.Sprintf("%s:%d", finding.Path, finding.Line)
	}
	fmt.Fprintf(w, "%s: %s: %s [%s]\n", finding.Severity, location, finding.Message, finding.Code)
}

func runCatalog(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput, kind, all := global.repo, global.json || hasFlag(args, "--json"), "", false
	flags := flagSet{
		command: "catalog",
		usage: `Usage: lore [--repo PATH] catalog [--kind TOKEN] [--all] [--json]

List every current page grouped by kind, with its summary frontmatter, updated
and review dates, and link counts. --all includes archived and superseded
pages.`,
		values: map[string]*string{"--repo": &repoPath, "--kind": &kind},
		bools:  map[string]*bool{"--json": &jsonOutput, "--all": &all},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Catalog(ctx, core.CatalogOptions{Kind: kind, All: all})
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "catalog", result)
	}
	fmt.Fprintf(s.out, "%d page(s), %d source(s), %d pending\n", len(result.Pages), result.SourceCount, result.PendingSources)
	currentKind := ""
	for _, page := range result.Pages {
		if page.Kind != currentKind {
			currentKind = page.Kind
			fmt.Fprintf(s.out, "\n## %s\n", currentKind)
		}
		printCatalogEntry(s.out, page)
	}
	return core.ExitOK
}

func printCatalogEntry(w io.Writer, page core.CatalogEntry) {
	detail := []string{"updated " + page.Updated}
	if page.Status != "active" {
		detail = append([]string{page.Status}, detail...)
	}
	if page.ReviewAfter != "" {
		detail = append(detail, "review "+page.ReviewAfter)
	}
	if page.ExpiresAfter != "" {
		detail = append(detail, "expires "+page.ExpiresAfter)
	}
	detail = append(detail, fmt.Sprintf("%d in, %d out, %d src", page.InboundLinks, len(page.Links), page.CitedSources))
	fmt.Fprintf(w, "- %s (%s) [%s]\n", page.Title, page.Path, strings.Join(detail, "; "))
	if page.Summary != "" {
		fmt.Fprintf(w, "  %s\n", page.Summary)
	}
}

func runDue(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput, asOf := global.repo, global.json || hasFlag(args, "--json"), ""
	flags := flagSet{
		command: "due",
		usage: `Usage: lore [--repo PATH] due [--as-of YYYY-MM-DD] [--json]

List current pages whose review_after frontmatter date is on or before the
given date (default: today, local time), earliest first.`,
		values: map[string]*string{"--repo": &repoPath, "--as-of": &asOf},
		bools:  map[string]*bool{"--json": &jsonOutput},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Due(ctx, asOf)
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "due", result)
	}
	fmt.Fprintf(s.out, "%d page(s) due as of %s\n", len(result.Pages), result.AsOf)
	for _, page := range result.Pages {
		printCatalogEntry(s.out, page)
	}
	return core.ExitOK
}

func runPending(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput, kind, limitText := global.repo, global.json || hasFlag(args, "--json"), "", ""
	flags := flagSet{
		command: "pending",
		usage: `Usage: lore [--repo PATH] pending [--kind TOKEN] [--limit N] [--json]

List captured sources that no page cites and that have no integration record,
oldest first. Cite a source from a page (lore save records it) or run
"lore integrate" to clear it.`,
		values: map[string]*string{"--repo": &repoPath, "--kind": &kind, "--limit": &limitText},
		bools:  map[string]*bool{"--json": &jsonOutput},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	limit, apiErr := parseIntFlag("--limit", limitText, core.DefaultPendingLimit, 1, core.MaximumPendingLimit)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Pending(ctx, core.PendingOptions{Kind: kind, Limit: limit})
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "pending", result)
	}
	fmt.Fprintf(s.out, "%d pending source(s)\n", result.Total)
	for _, source := range result.Sources {
		label := source.Kind
		if len(source.Tags) > 0 {
			label += " #" + strings.Join(source.Tags, " #")
		}
		fmt.Fprintf(s.out, "- %s  [%s] %d bytes\n  %s\n", source.Path, label, source.Bytes, source.Snippet)
	}
	return core.ExitOK
}

func runIntegrate(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput := global.repo, global.json || hasFlag(args, "--json")
	var before, kind string
	var into []string
	flags := flagSet{
		command: "integrate",
		usage: `Usage: lore [--repo PATH] integrate SOURCE... [--into PAGE ...] [--json]
       lore [--repo PATH] integrate --before YYYY-MM-DD [--kind TOKEN] [--into PAGE ...] [--json]

Mark sources as processed so they leave "lore pending". --into names a page
that absorbed them and is repeatable; omit it for a source that was read and
yielded nothing worth keeping. --before instead marks every pending source
captured before that UTC date, optionally only those of one --kind. Only source
frontmatter changes, in the working tree; run "lore save" to commit.`,
		values:  map[string]*string{"--repo": &repoPath, "--before": &before, "--kind": &kind},
		bools:   map[string]*bool{"--json": &jsonOutput},
		lists:   map[string]*[]string{"--into": &into},
		maxArgs: -1,
	}
	references, helped, apiErr := flags.parse(args, s.out)
	if helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	if before != "" && len(references) > 0 {
		return emitError(s, jsonOutput, core.NewError(core.ExitUsage, "conflicting_input", "--before and SOURCE arguments are mutually exclusive"))
	}
	if kind != "" && before == "" {
		return emitError(s, jsonOutput, core.NewError(core.ExitUsage, "conflicting_input", "--kind requires --before"))
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	service := core.NewService(repo)
	var result core.IntegrateResult
	var err error
	if before != "" {
		result, err = service.IntegrateBefore(ctx, core.IntegrateBeforeOptions{Before: before, Kind: kind, Into: into})
	} else {
		result, err = service.Integrate(ctx, references, into)
	}
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "integrate", result)
	}
	if len(result.Sources) == 0 {
		fmt.Fprintln(s.out, "No matching pending sources")
		return core.ExitOK
	}
	fmt.Fprintf(s.out, "Marked %d source(s) integrated; run \"lore save\" to commit\n", len(result.Sources))
	return core.ExitOK
}

func runRecall(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput := global.repo, global.json || hasFlag(args, "--json")
	var text, file, pagesText, sourcesText, neighborsText, minScoreText string
	var all bool
	flags := flagSet{
		command: "recall",
		usage: `Usage: lore [--repo PATH] recall [--text STRING | --file PATH] [options]

Surface what the repository already knows about a passage of text. The cue is
the passage itself (a finding, lead, or note), read from standard input unless
--text or --file is given; no query needs to be composed. Results are pages
that the cue names by title or alias, pages and sources sharing its distinctive
terms, and pages linked to the matches. Weak evidence returns nothing. Pages
and sources are ranked separately, so their scores are not comparable.
Archived and superseded pages are left out unless --all is given.

Options:
  --pages N       maximum page matches (default 6)
  --sources N     maximum source matches (default 4; 0 omits them)
  --neighbors N   maximum linked pages added around matches (default 4; 0 omits them)
  --min-score X   evidence threshold for term-only matches (default 3.0)
  --all           include archived and superseded pages
  --json`,
		values: map[string]*string{
			"--repo": &repoPath, "--text": &text, "--file": &file, "--pages": &pagesText,
			"--sources": &sourcesText, "--neighbors": &neighborsText, "--min-score": &minScoreText,
		},
		bools: map[string]*bool{"--json": &jsonOutput, "--all": &all},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	options := core.RecallOptions{All: all}
	var apiErr *core.APIError
	if options.PageLimit, apiErr = parseIntFlag("--pages", pagesText, 0, 1, recall.MaximumLimit); apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	if options.SourceLimit, apiErr = parseIntFlag("--sources", sourcesText, 0, 0, recall.MaximumLimit); apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	options.NoSources = sourcesText != "" && options.SourceLimit == 0
	if options.Neighbors, apiErr = parseIntFlag("--neighbors", neighborsText, 0, 0, recall.MaximumLimit); apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	options.NoNeighbors = neighborsText != "" && options.Neighbors == 0
	if minScoreText != "" {
		parsed, err := strconv.ParseFloat(minScoreText, 64)
		if err != nil || parsed <= 0 {
			return emitError(s, jsonOutput, core.NewError(core.ExitUsage, "invalid_min_score", "--min-score must be a positive number"))
		}
		options.MinScore = parsed
	}
	if text != "" && file != "" {
		return emitError(s, jsonOutput, core.NewError(core.ExitUsage, "conflicting_input", "--text and --file are mutually exclusive"))
	}
	cue := text
	if cue == "" {
		var reader io.Reader = s.in
		if file != "" && file != "-" {
			opened, err := os.Open(file)
			if err != nil {
				apiErr := core.NewError(core.ExitRuntime, "input_file_error", fmt.Sprintf("could not open recall cue file %q", file))
				apiErr.Cause = err
				return emitError(s, jsonOutput, apiErr)
			}
			defer opened.Close()
			reader = opened
		} else if stdinIsTerminal(s.in) {
			return emitError(s, jsonOutput, core.NewError(core.ExitUsage, "cue_required", "recall cue is required; pipe stdin or use --file/--text"))
		}
		body, err := captureinput.ReadBounded(reader, core.MaximumRecallCueBytes)
		if err != nil {
			apiErr := core.NewError(core.ExitValidation, "cue_unreadable", "could not read a UTF-8 recall cue within the size limit")
			apiErr.Cause = err
			return emitError(s, jsonOutput, apiErr)
		}
		cue = string(body)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Recall(ctx, cue, options)
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "recall", result)
	}
	if result.Abstained {
		fmt.Fprintln(s.out, "Nothing relevant recalled")
		return core.ExitOK
	}
	printMatches := func(heading string, matches []core.RecallMatch) {
		if len(matches) == 0 {
			return
		}
		fmt.Fprintf(s.out, "## %s\n", heading)
		for _, match := range matches {
			name := match.Title
			if name == "" {
				name = match.ID
			}
			why := []string{}
			if len(match.Mentions) > 0 {
				why = append(why, "names "+strings.Join(match.Mentions, ", "))
			}
			if len(match.Terms) > 0 {
				why = append(why, "shares "+strings.Join(match.Terms, " "))
			}
			status := ""
			if match.Status != "" && match.Status != "active" {
				status = " " + match.Status
			}
			detail := append([]string{match.Kind + status}, recallDates(match)...)
			fmt.Fprintf(s.out, "- %s (%s) [%s; score %.2f]\n", name, match.Path, strings.Join(detail, "; "), match.Score)
			if match.Summary != "" {
				fmt.Fprintf(s.out, "  %s\n", match.Summary)
			}
			fmt.Fprintf(s.out, "  why: %s\n", strings.Join(why, "; "))
			if match.Snippet != "" {
				fmt.Fprintf(s.out, "  L%d: %s\n", match.Line, match.Snippet)
			}
			for _, conflict := range match.Conflicts {
				use := ""
				if conflict.CurrentUse != "" {
					use = " (current use: " + conflict.CurrentUse + ")"
				}
				fmt.Fprintf(s.out, "  conflict L%d: %s%s\n", conflict.Line, conflict.Claim, use)
			}
		}
	}
	printMatches("Pages", result.Pages)
	if len(result.Neighbors) > 0 {
		fmt.Fprintln(s.out, "## Linked pages")
		for _, neighbor := range result.Neighbors {
			fmt.Fprintf(s.out, "- %s (%s) [%s; via %s]\n", neighbor.Title, neighbor.Path, neighbor.Kind, neighbor.Via)
			if neighbor.Summary != "" {
				fmt.Fprintf(s.out, "  %s\n", neighbor.Summary)
			}
		}
	}
	printMatches("Sources", result.Sources)
	return core.ExitOK
}

func runImpact(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput, depthText, all := global.repo, global.json || hasFlag(args, "--json"), "", false
	flags := flagSet{
		command: "impact",
		usage: `Usage: lore [--repo PATH] impact SOURCE|PAGE [--depth N] [--all] [--json]

List what to review when a source or page is corrected, retracted, or replaced.
SOURCE and PAGE are IDs or repository paths. For a source: the pages it was
integrated into, the pages citing it, and disagreements between those two
records. For a page: the pages linking to and from it and its cited sources.
Both add possible downstream pages, which link to an affected page within
--depth links (default 2) and may or may not depend on it. Nothing is changed.
Archived and superseded pages are left out unless --all is given.`,
		values:  map[string]*string{"--repo": &repoPath, "--depth": &depthText},
		bools:   map[string]*bool{"--json": &jsonOutput, "--all": &all},
		maxArgs: 1,
	}
	references, helped, apiErr := flags.parse(args, s.out)
	if helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	if len(references) != 1 {
		return emitError(s, jsonOutput, core.NewError(core.ExitUsage, "reference_required", "lore impact requires one source or page"))
	}
	depth, apiErr := parseIntFlag("--depth", depthText, core.DefaultImpactDepth, 1, core.MaximumImpactDepth)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Impact(ctx, references[0], core.ImpactOptions{MaxDepth: depth, All: all})
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "impact", result)
	}
	target := result.Target
	if target.CapturedAt != "" {
		fmt.Fprintf(s.out, "Impact of %s (%s) [%s; captured %s]\n", target.ID, target.Path, target.Kind, isoDay(target.CapturedAt))
	} else {
		fmt.Fprintf(s.out, "Impact of %s (%s) [%s; %s; updated %s]\n", target.Title, target.Path, target.Kind, target.Status, target.Updated)
	}
	heading := func(name string, count int) {
		fmt.Fprintf(s.out, "\n## %s: %d\n", name, count)
	}
	pages := func(name string, pages []core.ImpactPage) {
		heading(name, len(pages))
		for _, page := range pages {
			detail := []string{page.Kind}
			if page.Status != "active" {
				detail = append(detail, page.Status)
			}
			detail = append(detail, "updated "+page.Updated)
			if page.Depth > 0 {
				detail = append(detail, fmt.Sprintf("depth %d via %s", page.Depth, page.Via))
			}
			fmt.Fprintf(s.out, "- %s (%s) [%s]\n", page.Title, page.Path, strings.Join(detail, "; "))
		}
	}
	downstream := fmt.Sprintf("Possible downstream (depth <= %d)", result.MaxDepth)
	if target.CapturedAt != "" {
		pages("Integrated into", result.IntegratedPages)
		pages("Cited by", result.CitingPages)
		pages(downstream, result.DownstreamPages)
		heading("Ledger mismatches", len(result.LedgerMismatches))
		for _, mismatch := range result.LedgerMismatches {
			location := ""
			if mismatch.Path != "" {
				location = " (" + mismatch.Path + ")"
			}
			fmt.Fprintf(s.out, "- %s: %s%s\n", mismatch.Code, mismatch.PageID, location)
		}
		return core.ExitOK
	}
	pages("Linked from", result.DirectInbound)
	pages("Links to", result.DirectOutbound)
	pages(downstream, result.DownstreamPages)
	heading("Cited sources", len(result.CitedSources))
	for _, source := range result.CitedSources {
		fmt.Fprintf(s.out, "- %s [%s; captured %s; origin %s]\n", source.Path, source.Kind, isoDay(source.CapturedAt), source.Origin)
	}
	return core.ExitOK
}

func isoDay(timestamp string) string {
	return strings.SplitN(timestamp, "T", 2)[0]
}

// recallDates describes how current a match is and where it came from.
func recallDates(match core.RecallMatch) []string {
	detail := []string{}
	add := func(label, value string) {
		if value != "" {
			detail = append(detail, label+" "+value)
		}
	}
	add("updated", match.Updated)
	add("evidence", match.EvidenceThrough)
	if match.ReviewDue {
		detail = append(detail, "review due")
	}
	if match.Expired {
		detail = append(detail, "expired")
	}
	add("superseded by", match.SupersededBy)
	if match.CapturedAt != "" {
		add("captured", isoDay(match.CapturedAt))
		add("origin", match.Origin)
		switch {
		case len(match.IntegratedInto) > 0:
			detail = append(detail, fmt.Sprintf("integrated into %d page(s)", len(match.IntegratedInto)))
		case match.IntegratedAt != "":
			detail = append(detail, "integrated")
		default:
			detail = append(detail, "not integrated")
		}
	}
	return detail
}

func runHealth(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput := global.repo, global.json || hasFlag(args, "--json")
	var maxBytesText, staleDaysText string
	var rootKinds []string
	flags := flagSet{
		command: "health",
		usage: `Usage: lore [--repo PATH] health [options]

Report structural signs of decay among current pages: orphan_page,
review_due, expired_page, missing_summary, uncited_page, oversized_page,
stale_page, too_many_conflicts, and conflict_review_due. repo_oversized and too_many_pages report a repository over the
budgets set in lore.yaml. Findings never change the exit code; lint remains
the integrity gate.

Options override the health section of lore.yaml:
  --max-bytes N    oversized threshold (default 24576)
  --stale-days N   untouched-without-review threshold (default 60)
  --root-kind K    page kind exempt from orphan and citation checks;
                   repeatable (default: map)
  --json`,
		values: map[string]*string{"--repo": &repoPath, "--max-bytes": &maxBytesText, "--stale-days": &staleDaysText},
		bools:  map[string]*bool{"--json": &jsonOutput},
		lists:  map[string]*[]string{"--root-kind": &rootKinds},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	options := core.HealthOptions{RootKinds: rootKinds}
	var apiErr *core.APIError
	if options.MaxBytes, apiErr = parseIntFlag("--max-bytes", maxBytesText, 0, 1, 64<<20); apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	if options.StaleDays, apiErr = parseIntFlag("--stale-days", staleDaysText, 0, 1, 36500); apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).Health(ctx, options)
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "health", result)
	}
	fmt.Fprintf(s.out, "%d page(s) (%s; %d active, %d inactive, %d archived), %d source(s), %d pending, %d finding(s)\n",
		result.PageCount, formatSize(result.TotalPageBytes), result.ActivePageCount, result.InactivePageCount,
		result.ArchivedPageCount, result.SourceCount, result.PendingSources, len(result.Findings))
	currentCode := ""
	for _, finding := range result.Findings {
		if finding.Code != currentCode {
			currentCode = finding.Code
			fmt.Fprintf(s.out, "\n## %s\n", currentCode)
		}
		fmt.Fprintf(s.out, "- %s (%s): %s\n", finding.Title, finding.Path, finding.Message)
	}
	return core.ExitOK
}

func formatSize(bytes int) string {
	switch {
	case bytes < 1<<10:
		return fmt.Sprintf("%d B", bytes)
	case bytes < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(bytes)/(1<<10))
	default:
		return fmt.Sprintf("%.2f MB", float64(bytes)/(1<<20))
	}
}

func runPruneExpired(ctx context.Context, args []string, global globalOptions, s streams) int {
	repoPath, jsonOutput, asOf, apply := global.repo, global.json || hasFlag(args, "--json"), "", false
	flags := flagSet{
		command: "prune-expired",
		usage: `Usage: lore [--repo PATH] prune-expired [--as-of YYYY-MM-DD] [--apply] [--json]

List current pages whose expires_after frontmatter date is on or before the
given date (default: today, local time). Nothing changes unless --apply is
given, which deletes the safe ones from the working tree; run "lore save" to
commit. A page is blocked, and kept, while a page that is staying links to it
or names it in superseded_by, or while its content is not committed to Git.`,
		values: map[string]*string{"--repo": &repoPath, "--as-of": &asOf},
		bools:  map[string]*bool{"--json": &jsonOutput, "--apply": &apply},
	}
	if _, helped, apiErr := flags.parse(args, s.out); helped {
		return core.ExitOK
	} else if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	repo, apiErr := openRepository(repoPath)
	if apiErr != nil {
		return emitError(s, jsonOutput, apiErr)
	}
	result, err := core.NewService(repo).PruneExpired(ctx, core.PruneExpiredOptions{AsOf: asOf, Apply: apply})
	if err != nil {
		return emitOperationError(s, jsonOutput, err)
	}
	if jsonOutput {
		return emitJSON(s, "prune-expired", result)
	}
	printPages := func(verb string, pages []core.ExpiredPage) {
		for _, page := range pages {
			fmt.Fprintf(s.out, "%s: %s (%s) [expires %s]\n", verb, page.Title, page.Path, page.ExpiresAfter)
		}
	}
	printPages("removed", result.Removed)
	printPages("would remove", result.WouldRemove)
	for _, page := range result.Blocked {
		why := []string{}
		for _, reason := range page.Reasons {
			switch reason {
			case core.PruneBlockedByBacklink:
				why = append(why, "linked from "+strings.Join(page.LinkedFrom, ", "))
			case core.PruneBlockedBySupersession:
				why = append(why, "replaces "+strings.Join(page.SuccessorOf, ", "))
			case core.PruneBlockedByUncommitted:
				why = append(why, "has uncommitted changes")
			}
		}
		fmt.Fprintf(s.out, "blocked: %s (%s) [expires %s]: %s\n", page.Title, page.Path, page.ExpiresAfter, strings.Join(why, "; "))
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(s.err, "warning: %s: %s\n", warning.Path, warning.Message)
	}
	switch {
	case result.Applied && len(result.Removed) > 0:
		fmt.Fprintf(s.out, "Removed %d expired page(s); run \"lore save\" to commit\n", len(result.Removed))
	case result.Applied:
		fmt.Fprintln(s.out, "Removed 0 expired page(s)")
	default:
		fmt.Fprintf(s.out, "%d expired page(s) can be removed as of %s, %d blocked; pass --apply to remove\n", len(result.WouldRemove), result.AsOf, len(result.Blocked))
	}
	return core.ExitOK
}
