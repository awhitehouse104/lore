package core_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lore/internal/core"
	loreindex "lore/internal/index"
)

func TestIndexBuildRequiresCleanManagedGitPaths(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	repo := newServiceRepository(t)
	runGit(t, repo.Root, "init", "-b", "main")
	runGit(t, repo.Root, "config", "user.name", "Lore Test")
	runGit(t, repo.Root, "config", "user.email", "lore@example.invalid")
	runGit(t, repo.Root, "add", "--", ".")
	runGit(t, repo.Root, "commit", "-m", "test: initialize")

	service := core.NewService(repo)
	service.Clock = fixedClock{value: time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)}
	result, err := service.IndexBuild(context.Background(), core.IndexBuildOptions{})
	if err != nil {
		t.Fatalf("IndexBuild: %v", err)
	}
	if result.IndexState != loreindex.StateFresh {
		t.Fatalf("build state = %s", result.IndexState)
	}

	pagePath := filepath.Join(repo.Root, "pages", "untracked.md")
	if err := os.WriteFile(pagePath, []byte("untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = service.IndexBuild(context.Background(), core.IndexBuildOptions{Force: true})
	var apiErr *core.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "managed_worktree_dirty" || apiErr.ExitCode != core.ExitConflict {
		t.Fatalf("dirty build error = %T %v", err, err)
	}
}

func TestRefreshRebuildsUnusableIndexOnce(t *testing.T) {
	const rebuildWarning = "existing index is unusable and automatic rebuild failed; run lore index build --force"
	verification := &loreindex.Error{Class: loreindex.ErrorRuntime, Code: "index_verification_failed", Message: "failed"}
	tests := []struct {
		name        string
		maintenance fakeIndexMaintenance
		updates     int
		warnings    []string
	}{
		{"update fails verification", fakeIndexMaintenance{status: loreindex.Status{IndexState: loreindex.StateStale}, updateErr: verification}, 1, nil},
		{"already corrupt", fakeIndexMaintenance{status: loreindex.Status{IndexState: loreindex.StateCorrupt}}, 0, nil},
		{"already incompatible", fakeIndexMaintenance{status: loreindex.Status{IndexState: loreindex.StateIncompatible}}, 0, nil},
		{"rebuild fails", fakeIndexMaintenance{status: loreindex.Status{IndexState: loreindex.StateStale}, updateErr: verification, buildErr: errors.New("disk full")}, 1, []string{rebuildWarning}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := testService(newServiceRepository(t), &fakeGit{commit: strings.Repeat("a", 40)})
			service.IndexMaintenance = &test.maintenance
			result, err := service.Capture(context.Background(), core.CaptureOptions{
				Kind: "note", Origin: "test", Sensitivity: "normal", Body: []byte("body"),
			})
			if err != nil {
				t.Fatalf("Capture: %v", err)
			}
			if test.maintenance.updateCalls != test.updates || test.maintenance.buildCalls != 1 || !test.maintenance.buildForced {
				t.Fatalf("maintenance calls = %+v", test.maintenance)
			}
			if strings.Join(result.Warnings, "|") != strings.Join(test.warnings, "|") {
				t.Fatalf("warnings = %q, want %q", result.Warnings, test.warnings)
			}
		})
	}
}

func TestSaveReplacesCorruptIndex(t *testing.T) {
	service, root := newBrainService(t)
	ctx := context.Background()
	if _, err := service.IndexBuild(ctx, core.IndexBuildOptions{}); err != nil {
		t.Fatalf("IndexBuild: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".lore", "index.sqlite"), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	writePage(t, root, "map.md", pageFrontmatter("page_map", "Map", "map", "2026-07-22", ""), "Body.\n")
	result, err := service.Save(ctx, core.SaveOptions{})
	if err != nil || !result.Committed || len(result.Warnings) != 0 {
		t.Fatalf("Save = %+v, %v", result, err)
	}
	status, err := service.IndexStatus(ctx, true)
	if err != nil || status.IndexState != loreindex.StateFresh || status.PageCount != 1 {
		t.Fatalf("index after save = %+v, %v", status, err)
	}
}
