// Package recalleval measures cue-driven recall against a labelled synthetic
// corpus, one ranking mechanism at a time.
package recalleval

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"

	"lore/internal/catalog"
	"lore/internal/docs"
	"lore/internal/repository"
)

const (
	SuiteSchemaVersion = 1

	SplitDev     = "dev"
	SplitHeldOut = "held_out"
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type Suite struct {
	Version     int    `yaml:"version"`
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Corpus      string `yaml:"corpus"`
	Cases       []Case `yaml:"cases"`
}

// Case is one cue. A case without relevant pages and sources is negative:
// recall should return nothing for it.
type Case struct {
	ID       string `yaml:"id"`
	Category string `yaml:"category"`
	// Split is dev for cases that may guide tuning and held_out for cases that
	// may only judge it.
	Split   string   `yaml:"split"`
	Cue     string   `yaml:"cue"`
	Pages   []string `yaml:"pages"`
	Sources []string `yaml:"sources"`
}

func (c Case) negative() bool { return len(c.Pages) == 0 && len(c.Sources) == 0 }

type loadedSuite struct {
	Suite
	documents []*docs.Document
	pages     int
	sources   int
}

func load(ctx context.Context, path string) (loadedSuite, error) {
	file, err := os.Open(path)
	if err != nil {
		return loadedSuite{}, fmt.Errorf("open recall suite: %w", err)
	}
	defer file.Close()
	loaded := loadedSuite{}
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&loaded.Suite); err != nil {
		return loadedSuite{}, fmt.Errorf("parse recall suite: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return loadedSuite{}, fmt.Errorf("parse recall suite: exactly one YAML document is required")
	}
	if loaded.Version != SuiteSchemaVersion {
		return loadedSuite{}, fmt.Errorf("recall suite version must equal %d", SuiteSchemaVersion)
	}
	if !filepath.IsLocal(loaded.Corpus) || filepath.Clean(loaded.Corpus) == "." {
		return loadedSuite{}, fmt.Errorf("recall suite corpus must be a relative child path")
	}
	repo, err := repository.Open(filepath.Join(filepath.Dir(path), loaded.Corpus))
	if err != nil {
		return loadedSuite{}, fmt.Errorf("open recall corpus: %w", err)
	}
	scanned, warnings, err := catalog.Scan(ctx, repo, false)
	if err != nil {
		return loadedSuite{}, fmt.Errorf("scan recall corpus: %w", err)
	}
	if len(warnings) > 0 {
		return loadedSuite{}, fmt.Errorf("recall corpus document %s: %s", warnings[0].Path, warnings[0].Message)
	}
	known := map[string]docs.Type{}
	for _, document := range scanned.Documents {
		if problems := docs.Validate(document); len(problems) > 0 {
			return loadedSuite{}, fmt.Errorf("recall corpus document %s: %w", document.Path, problems[0])
		}
		if document.Source != nil {
			if docs.SHA256(document.Body) != document.Source.RawSHA256 {
				return loadedSuite{}, fmt.Errorf("recall corpus source %s does not match its raw_sha256", document.Path)
			}
			loaded.sources++
		} else {
			// Recall leaves out archived and superseded pages by default.
			if document.Page.Status != "active" && document.Page.Status != "inactive" {
				continue
			}
			loaded.pages++
		}
		if _, duplicate := known[document.ID()]; duplicate {
			return loadedSuite{}, fmt.Errorf("recall corpus ID %s is duplicated", document.ID())
		}
		known[document.ID()] = document.Type
		loaded.documents = append(loaded.documents, document)
	}
	if err := loaded.validate(known); err != nil {
		return loadedSuite{}, err
	}
	return loaded, nil
}

func (s Suite) validate(known map[string]docs.Type) error {
	seen := map[string]bool{}
	for _, testCase := range s.Cases {
		fail := func(problem string) error { return fmt.Errorf("recall case %q: %s", testCase.ID, problem) }
		switch {
		case !namePattern.MatchString(testCase.ID) || seen[testCase.ID]:
			return fail("id must be unique and match " + namePattern.String())
		case !namePattern.MatchString(testCase.Category):
			return fail("category must match " + namePattern.String())
		case testCase.Split != SplitDev && testCase.Split != SplitHeldOut:
			return fail("split must be dev or held_out")
		case strings.TrimSpace(testCase.Cue) == "":
			return fail("cue is required")
		case len(testCase.Pages) == 0 && len(testCase.Sources) > 0:
			return fail("a positive case must name a relevant page")
		}
		seen[testCase.ID] = true
		for kind, labels := range map[docs.Type][]string{docs.TypePage: testCase.Pages, docs.TypeSource: testCase.Sources} {
			used := map[string]bool{}
			for _, id := range labels {
				if known[id] != kind || used[id] {
					return fail(fmt.Sprintf("%q is not a distinct current %s in the corpus", id, kind))
				}
				used[id] = true
			}
		}
	}
	if len(seen) == 0 {
		return fmt.Errorf("recall suite must contain at least one case")
	}
	return nil
}
