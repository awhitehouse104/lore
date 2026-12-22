package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"lore/internal/docs"

	"go.yaml.in/yaml/v4"
)

const (
	DefaultMaxBytes            = int64(4 * 1024 * 1024)
	MaxMaxBytes                = int64(64 * 1024 * 1024)
	DefaultIndexBackend        = "auto"
	DefaultCandidateMultiplier = 20
	DefaultMinimumCandidates   = 200
	DefaultMaximumCandidates   = 2000
	MaximumCandidateMultiplier = 100
	MaximumMinimumCandidates   = 10_000
	MaximumMaximumCandidates   = 100_000
	DefaultHealthMaxPageBytes  = 24 * 1024
	DefaultHealthStaleDays     = 60
	DefaultHealthRootKind      = "map"
)

type Config struct {
	Version int           `yaml:"version"`
	Git     GitConfig     `yaml:"git"`
	Capture CaptureConfig `yaml:"capture"`
	Index   IndexConfig   `yaml:"index"`
	Health  HealthConfig  `yaml:"health"`
}

type GitConfig struct {
	AutoCommitCaptures   bool   `yaml:"auto_commit_captures"`
	AutoPushCaptures     bool   `yaml:"auto_push_captures"`
	AutoPushTransactions bool   `yaml:"auto_push_transactions"`
	Remote               string `yaml:"remote"`
	RequirePush          bool   `yaml:"require_push"`
}

type CaptureConfig struct {
	MaxBytes int64 `yaml:"max_bytes"`
	// DefaultSensitivity, when set, classifies CLI captures that omit
	// --sensitivity. It is empty by default so classification stays explicit.
	DefaultSensitivity string `yaml:"default_sensitivity,omitempty"`
}

type IndexConfig struct {
	Backend             string `yaml:"backend"`
	AutoRefreshExisting bool   `yaml:"auto_refresh_existing"`
	CandidateMultiplier int    `yaml:"candidate_multiplier"`
	MinimumCandidates   int    `yaml:"minimum_candidates"`
	MaximumCandidates   int    `yaml:"maximum_candidates"`
}

// HealthConfig sets the thresholds and exemptions used by lore health.
type HealthConfig struct {
	MaxPageBytes int `yaml:"max_page_bytes"`
	// MaxTotalBytes and MaxActivePages are repository-wide budgets; zero
	// disables them.
	MaxTotalBytes  int `yaml:"max_total_bytes"`
	MaxActivePages int `yaml:"max_active_pages"`
	StaleDays      int `yaml:"stale_days"`
	// RootKinds are exempt from the orphan and citation checks.
	RootKinds []string `yaml:"root_kinds"`
	// UncitedExemptKinds are additionally exempt from the citation check.
	UncitedExemptKinds []string `yaml:"uncited_exempt_kinds"`
}

func Defaults() Config {
	return Config{
		Version: 1,
		Git: GitConfig{
			AutoCommitCaptures:   true,
			AutoPushCaptures:     false,
			AutoPushTransactions: false,
			Remote:               "origin",
			RequirePush:          false,
		},
		Capture: CaptureConfig{
			MaxBytes: DefaultMaxBytes,
		},
		Index: IndexConfig{
			Backend:             DefaultIndexBackend,
			AutoRefreshExisting: true,
			CandidateMultiplier: DefaultCandidateMultiplier,
			MinimumCandidates:   DefaultMinimumCandidates,
			MaximumCandidates:   DefaultMaximumCandidates,
		},
		Health: HealthConfig{
			MaxPageBytes: DefaultHealthMaxPageBytes,
			StaleDays:    DefaultHealthStaleDays,
			RootKinds:    []string{DefaultHealthRootKind},
		},
	}
}

// Parse applies schema-version-1 defaults and rejects unknown YAML fields.
func Parse(data []byte) (Config, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return Config{}, fmt.Errorf("parse lore.yaml: %w", err)
	}
	if !hasTopLevelKey(&root, "version") {
		return Config{}, fmt.Errorf("lore.yaml version is required")
	}
	cfg := Defaults()
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse lore.yaml: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Config{}, fmt.Errorf("parse lore.yaml: multiple YAML documents are not allowed")
		}
		return Config{}, fmt.Errorf("parse lore.yaml: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func hasTopLevelKey(root *yaml.Node, key string) bool {
	if root == nil || len(root.Content) == 0 {
		return false
	}
	mapping := root.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return false
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return true
		}
	}
	return false
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read lore.yaml: %w", err)
	}
	return Parse(data)
}

func (c Config) Validate() error {
	if c.Version != 1 {
		return fmt.Errorf("lore.yaml version must equal 1")
	}
	if c.Git.Remote == "" {
		return fmt.Errorf("git.remote must not be empty")
	}
	if strings.HasPrefix(c.Git.Remote, "-") || strings.ContainsRune(c.Git.Remote, '\x00') ||
		strings.IndexFunc(c.Git.Remote, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("git.remote must be a Git remote name without leading dashes, whitespace, NUL bytes, or control characters")
	}
	if c.Capture.MaxBytes <= 0 {
		return fmt.Errorf("capture.max_bytes must be positive")
	}
	if c.Capture.MaxBytes > MaxMaxBytes {
		return fmt.Errorf("capture.max_bytes must not exceed %d bytes", MaxMaxBytes)
	}
	switch c.Capture.DefaultSensitivity {
	case "", "normal", "sensitive", "local-only":
	default:
		return fmt.Errorf("capture.default_sensitivity must be normal, sensitive, or local-only")
	}
	switch c.Index.Backend {
	case "auto", "index", "filesystem":
	default:
		return fmt.Errorf("index.backend must be auto, index, or filesystem")
	}
	if c.Index.CandidateMultiplier < 1 || c.Index.CandidateMultiplier > MaximumCandidateMultiplier {
		return fmt.Errorf("index.candidate_multiplier must be between 1 and %d", MaximumCandidateMultiplier)
	}
	if c.Index.MinimumCandidates < 1 || c.Index.MinimumCandidates > MaximumMinimumCandidates {
		return fmt.Errorf("index.minimum_candidates must be between 1 and %d", MaximumMinimumCandidates)
	}
	if c.Index.MaximumCandidates < 1 || c.Index.MaximumCandidates > MaximumMaximumCandidates {
		return fmt.Errorf("index.maximum_candidates must be between 1 and %d", MaximumMaximumCandidates)
	}
	if c.Index.MaximumCandidates < c.Index.MinimumCandidates {
		return fmt.Errorf("index.maximum_candidates must not be less than index.minimum_candidates")
	}
	return c.Health.validate()
}

func (h HealthConfig) validate() error {
	if h.MaxPageBytes <= 0 {
		return fmt.Errorf("health.max_page_bytes must be positive")
	}
	if h.MaxTotalBytes < 0 {
		return fmt.Errorf("health.max_total_bytes must not be negative")
	}
	if h.MaxActivePages < 0 {
		return fmt.Errorf("health.max_active_pages must not be negative")
	}
	if h.StaleDays <= 0 {
		return fmt.Errorf("health.stale_days must be positive")
	}
	for _, kind := range h.RootKinds {
		if !docs.ValidToken(kind) {
			return fmt.Errorf("health.root_kinds must contain only valid page kinds")
		}
	}
	for _, kind := range h.UncitedExemptKinds {
		if !docs.ValidToken(kind) {
			return fmt.Errorf("health.uncited_exempt_kinds must contain only valid page kinds")
		}
	}
	return nil
}
