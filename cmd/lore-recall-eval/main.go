package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"lore/internal/recalleval"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("lore-recall-eval", flag.ContinueOnError)
	flags.SetOutput(stderr)
	suitePath := flags.String("suite", "eval/recall/suite.yaml", "recall suite YAML path")
	jsonOutput := flags.Bool("json", false, "write the complete current report as JSON")
	writeBaseline := flags.Bool("write-baseline", false, "replace baseline.json beside the suite with the current report")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "lore-recall-eval does not accept positional arguments")
		return 2
	}
	report, err := recalleval.Run(ctx, *suitePath)
	if err != nil {
		fmt.Fprintf(stderr, "recall evaluation failed: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if err := recalleval.WriteJSON(stdout, report); err != nil {
			fmt.Fprintf(stderr, "write recall report: %v\n", err)
			return 1
		}
	} else {
		recalleval.RenderText(stdout, report)
	}
	baselinePath := filepath.Join(filepath.Dir(*suitePath), "baseline.json")
	if *writeBaseline {
		if err := recalleval.WriteBaseline(baselinePath, report); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stderr, "wrote recall baseline %s\n", baselinePath)
		return 0
	}
	baseline, err := recalleval.LoadReport(baselinePath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	differences := recalleval.DiffReports(baseline, report)
	if len(differences) == 0 {
		fmt.Fprintln(stderr, "recall baseline matches")
		return 0
	}
	fmt.Fprintln(stderr, "recall baseline differs:")
	for _, difference := range differences {
		fmt.Fprintf(stderr, "  - %s\n", difference)
	}
	fmt.Fprintln(stderr, "review the changes, then use --write-baseline only when the new behavior is intentional")
	return 1
}
