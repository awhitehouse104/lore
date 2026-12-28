package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"lore/internal/auth"
	"lore/internal/core"
	"lore/internal/recall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tools in this file wrap core operations that apply no sensitivity
// filtering. They are registered only for local stdio principals that may read
// every sensitivity, and must never be offered over HTTP.

type CatalogInput struct {
	Kind string `json:"kind,omitempty"`
	All  bool   `json:"all,omitempty"`
}

type CatalogOutput struct {
	SchemaVersion int                `json:"schema_version"`
	Status        string             `json:"status"`
	RequestID     string             `json:"request_id"`
	Operation     string             `json:"operation"`
	Result        core.CatalogResult `json:"result"`
}

type RecallInput struct {
	Cue       string  `json:"cue"`
	Pages     int     `json:"pages,omitempty"`
	Sources   *int    `json:"sources,omitempty"`
	Neighbors *int    `json:"neighbors,omitempty"`
	MinScore  float64 `json:"min_score,omitempty"`
	All       bool    `json:"all,omitempty"`
}

type RecallOutput struct {
	SchemaVersion int               `json:"schema_version"`
	Status        string            `json:"status"`
	RequestID     string            `json:"request_id"`
	Operation     string            `json:"operation"`
	Result        core.RecallResult `json:"result"`
}

type ImpactInput struct {
	Reference string `json:"reference"`
	Depth     int    `json:"depth,omitempty"`
	All       bool   `json:"all,omitempty"`
}

type ImpactOutput struct {
	SchemaVersion int               `json:"schema_version"`
	Status        string            `json:"status"`
	RequestID     string            `json:"request_id"`
	Operation     string            `json:"operation"`
	Result        core.ImpactResult `json:"result"`
}

type DueInput struct {
	AsOf string `json:"as_of,omitempty"`
}

type DueOutput struct {
	SchemaVersion int            `json:"schema_version"`
	Status        string         `json:"status"`
	RequestID     string         `json:"request_id"`
	Operation     string         `json:"operation"`
	Result        core.DueResult `json:"result"`
}

type HealthInput struct {
	MaxBytes  int      `json:"max_bytes,omitempty"`
	StaleDays int      `json:"stale_days,omitempty"`
	RootKinds []string `json:"root_kinds,omitempty"`
}

type HealthOutput struct {
	SchemaVersion int               `json:"schema_version"`
	Status        string            `json:"status"`
	RequestID     string            `json:"request_id"`
	Operation     string            `json:"operation"`
	Result        core.HealthResult `json:"result"`
}

type SaveInput struct {
	Message string `json:"message,omitempty"`
}

// SaveOutput has status "ok", or "lint_failed" when lint errors stopped the
// save with nothing committed.
type SaveOutput struct {
	SchemaVersion int             `json:"schema_version"`
	Status        string          `json:"status"`
	RequestID     string          `json:"request_id"`
	Operation     string          `json:"operation"`
	Result        core.SaveResult `json:"result"`
}

func (s *Server) allowsKnowledgeTools() bool {
	return s.principal.IsLocalStdio && s.principal.Transport == auth.TransportStdio && s.discloseAggregateCounts()
}

func (s *Server) allowsSave() bool {
	return s.options.AllowSingleWriterSave && s.allowsKnowledgeTools() && s.principal.Has(auth.PermissionCurate)
}

func (s *Server) addKnowledgeTools() {
	if !s.allowsKnowledgeTools() {
		return
	}
	if s.principal.Has(auth.PermissionQuery) {
		mcp.AddTool(s.mcp, catalogTool(), s.catalog)
		mcp.AddTool(s.mcp, recallTool(), s.recall)
		mcp.AddTool(s.mcp, impactTool(), s.impact)
		mcp.AddTool(s.mcp, dueTool(), s.due)
	}
	if s.principal.Has(auth.PermissionInspect) {
		mcp.AddTool(s.mcp, healthTool(), s.health)
	}
	if s.allowsSave() {
		mcp.AddTool(s.mcp, saveTool(), s.save)
	}
}

// requireKnowledgeAccess repeats the registration checks on every call.
func (s *Server) requireKnowledgeAccess(permission auth.Permission, requestID string) (*mcp.CallToolResult, error) {
	if !s.allowsKnowledgeTools() {
		return mappedToolError(core.NewError(core.ExitValidation, "permission_denied", "local full-sensitivity access is required"), requestID)
	}
	return s.requirePermission(permission, requestID)
}

func (s *Server) catalog(ctx context.Context, _ *mcp.CallToolRequest, input CatalogInput) (*mcp.CallToolResult, CatalogOutput, error) {
	requestID := requestID(ctx)
	if callResult, toolErr := s.requireKnowledgeAccess(auth.PermissionQuery, requestID); toolErr != nil {
		return callResult, CatalogOutput{}, toolErr
	}
	result, err := s.service.Catalog(ctx, core.CatalogOptions{Kind: input.Kind, All: input.All})
	if err != nil {
		callResult, toolErr := mappedToolError(err, requestID)
		return callResult, CatalogOutput{}, toolErr
	}
	output := CatalogOutput{SchemaVersion: schemaVersion, Status: "ok", RequestID: requestID, Operation: "lore_catalog", Result: result}
	return textResult(fmt.Sprintf("Lore catalog lists %d page(s).", len(result.Pages))), output, nil
}

func (s *Server) recall(ctx context.Context, _ *mcp.CallToolRequest, input RecallInput) (*mcp.CallToolResult, RecallOutput, error) {
	requestID := requestID(ctx)
	if callResult, toolErr := s.requireKnowledgeAccess(auth.PermissionQuery, requestID); toolErr != nil {
		return callResult, RecallOutput{}, toolErr
	}
	options := core.RecallOptions{PageLimit: input.Pages, MinScore: input.MinScore, All: input.All}
	if input.Sources != nil {
		options.SourceLimit, options.NoSources = *input.Sources, *input.Sources == 0
	}
	if input.Neighbors != nil {
		options.Neighbors, options.NoNeighbors = *input.Neighbors, *input.Neighbors == 0
	}
	result, err := s.service.Recall(ctx, input.Cue, options)
	if err != nil {
		callResult, toolErr := mappedToolError(err, requestID)
		return callResult, RecallOutput{}, toolErr
	}
	output := RecallOutput{SchemaVersion: schemaVersion, Status: "ok", RequestID: requestID, Operation: "lore_recall", Result: result}
	summary := fmt.Sprintf("Recalled %d page(s), %d linked page(s), and %d source(s).", len(result.Pages), len(result.Neighbors), len(result.Sources))
	if result.Abstained {
		summary = "Nothing relevant recalled."
	}
	return textResult(summary), output, nil
}

func (s *Server) impact(ctx context.Context, _ *mcp.CallToolRequest, input ImpactInput) (*mcp.CallToolResult, ImpactOutput, error) {
	requestID := requestID(ctx)
	if callResult, toolErr := s.requireKnowledgeAccess(auth.PermissionQuery, requestID); toolErr != nil {
		return callResult, ImpactOutput{}, toolErr
	}
	result, err := s.service.Impact(ctx, input.Reference, core.ImpactOptions{MaxDepth: input.Depth, All: input.All})
	if err != nil {
		callResult, toolErr := mappedToolError(err, requestID)
		return callResult, ImpactOutput{}, toolErr
	}
	output := ImpactOutput{SchemaVersion: schemaVersion, Status: "ok", RequestID: requestID, Operation: "lore_impact", Result: result}
	summary := fmt.Sprintf("%d page(s) link here directly and %d more may be affected.", len(result.DirectInbound), len(result.DownstreamPages))
	if result.Target.CapturedAt != "" {
		summary = fmt.Sprintf("Integrated into %d page(s) and cited by %d; %d more may be affected; %d ledger mismatch(es).",
			len(result.IntegratedPages), len(result.CitingPages), len(result.DownstreamPages), len(result.LedgerMismatches))
	}
	return textResult(summary), output, nil
}

func (s *Server) due(ctx context.Context, _ *mcp.CallToolRequest, input DueInput) (*mcp.CallToolResult, DueOutput, error) {
	requestID := requestID(ctx)
	if callResult, toolErr := s.requireKnowledgeAccess(auth.PermissionQuery, requestID); toolErr != nil {
		return callResult, DueOutput{}, toolErr
	}
	result, err := s.service.Due(ctx, input.AsOf)
	if err != nil {
		callResult, toolErr := mappedToolError(err, requestID)
		return callResult, DueOutput{}, toolErr
	}
	output := DueOutput{SchemaVersion: schemaVersion, Status: "ok", RequestID: requestID, Operation: "lore_due", Result: result}
	return textResult(fmt.Sprintf("%d page(s) are due for review as of %s.", len(result.Pages), result.AsOf)), output, nil
}

func (s *Server) health(ctx context.Context, _ *mcp.CallToolRequest, input HealthInput) (*mcp.CallToolResult, HealthOutput, error) {
	requestID := requestID(ctx)
	if callResult, toolErr := s.requireKnowledgeAccess(auth.PermissionInspect, requestID); toolErr != nil {
		return callResult, HealthOutput{}, toolErr
	}
	result, err := s.service.Health(ctx, core.HealthOptions{MaxBytes: input.MaxBytes, StaleDays: input.StaleDays, RootKinds: input.RootKinds})
	if err != nil {
		callResult, toolErr := mappedToolError(err, requestID)
		return callResult, HealthOutput{}, toolErr
	}
	output := HealthOutput{SchemaVersion: schemaVersion, Status: "ok", RequestID: requestID, Operation: "lore_health", Result: result}
	return textResult(fmt.Sprintf("Lore health reports %d finding(s) across %d current page(s).", len(result.Findings), result.PageCount)), output, nil
}

func (s *Server) save(ctx context.Context, _ *mcp.CallToolRequest, input SaveInput) (*mcp.CallToolResult, SaveOutput, error) {
	requestID := requestID(ctx)
	if !s.allowsSave() {
		callResult, toolErr := mappedToolError(core.NewError(core.ExitValidation, "permission_denied", "single-writer save is not enabled"), requestID)
		return callResult, SaveOutput{}, toolErr
	}
	result, err := s.service.Save(ctx, core.SaveOptions{Message: input.Message})
	output := SaveOutput{SchemaVersion: schemaVersion, Status: "ok", RequestID: requestID, Operation: "lore_save"}
	if err != nil {
		var apiErr *core.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "lint_failed" {
			callResult, toolErr := mappedToolError(err, requestID)
			return callResult, SaveOutput{}, toolErr
		}
		output.Status = "lint_failed"
	}
	result.Warnings = safeWarningCodes(result.Warnings)
	output.Result = result
	if output.Status == "lint_failed" {
		return textResult(fmt.Sprintf("Nothing was committed: lint found %d error(s). Fix the listed findings and save again.", result.Lint.Errors)), output, nil
	}
	if !result.Committed {
		return textResult("Nothing to save."), output, nil
	}
	s.refreshPageResources(ctx)
	return textResult(fmt.Sprintf("Saved %d path(s) as %s.", len(result.Paths), result.Commit)), output, nil
}

func catalogTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "lore_catalog",
		Title:       "List Lore pages",
		Description: "List every current page with its summary, dates, links, and size, ordered by kind and title. Local stdio only.",
		Annotations: readOnlyAnnotations("List Lore pages"),
		InputSchema: objectSchema(nil, map[string]any{
			"kind": tokenSchema(),
			"all":  map[string]any{"type": "boolean", "default": false, "description": "Include archived and superseded pages."},
		}),
	}
}

func recallTool() *mcp.Tool {
	limit := func(minimum, fallback int, description string) map[string]any {
		return map[string]any{"type": "integer", "minimum": minimum, "maximum": recall.MaximumLimit, "default": fallback, "description": description}
	}
	return &mcp.Tool{
		Name:        "lore_recall",
		Title:       "Recall Lore knowledge",
		Description: "Surface what the repository already holds about a passage of text. Pass the passage itself as the cue; no query needs to be composed. Weak evidence returns nothing. Local stdio only.",
		Annotations: readOnlyAnnotations("Recall Lore knowledge"),
		InputSchema: objectSchema([]string{"cue"}, map[string]any{
			"cue":       map[string]any{"type": "string", "minLength": 1, "maxLength": core.MaximumRecallCueBytes},
			"pages":     limit(1, recall.DefaultPageLimit, "Maximum page matches."),
			"sources":   limit(0, recall.DefaultSourceLimit, "Maximum source matches; 0 omits them."),
			"neighbors": limit(0, core.DefaultRecallNeighbors, "Maximum linked pages added around matches; 0 omits them."),
			"min_score": map[string]any{"type": "number", "exclusiveMinimum": 0, "default": recall.DefaultMinScore, "description": "Evidence threshold for matches on terms alone."},
			"all":       map[string]any{"type": "boolean", "default": false, "description": "Include archived and superseded pages."},
		}),
	}
}

func impactTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "lore_impact",
		Title:       "List Lore pages to review",
		Description: "List pages that may depend on a source or page that was corrected, retracted, or replaced. Downstream pages are candidates found through links, not proven dependencies. Nothing is changed. Local stdio only.",
		Annotations: readOnlyAnnotations("List Lore pages to review"),
		InputSchema: objectSchema([]string{"reference"}, map[string]any{
			"reference": map[string]any{"type": "string", "minLength": 1, "maxLength": 4096, "description": "Source or page ID, or repository path."},
			"depth":     map[string]any{"type": "integer", "minimum": 1, "maximum": core.MaximumImpactDepth, "default": core.DefaultImpactDepth, "description": "Maximum links followed to downstream pages."},
			"all":       map[string]any{"type": "boolean", "default": false, "description": "Include archived and superseded pages."},
		}),
	}
}

func dueTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "lore_due",
		Title:       "List Lore pages due for review",
		Description: "List current pages whose review_after date is on or before a date, earliest first. Local stdio only.",
		Annotations: readOnlyAnnotations("List Lore pages due for review"),
		InputSchema: objectSchema(nil, map[string]any{
			"as_of": map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`, "description": "ISO date; defaults to today in the server's local timezone."},
		}),
	}
}

func healthTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "lore_health",
		Title:       "Inspect Lore health",
		Description: "Report orphaned, due, expired, unsummarized, uncited, oversized, and stale pages plus repository size budgets. Omitted inputs use the repository configuration. Local stdio only.",
		Annotations: readOnlyAnnotations("Inspect Lore health"),
		InputSchema: objectSchema(nil, map[string]any{
			"max_bytes":  map[string]any{"type": "integer", "minimum": 1, "maximum": 64 << 20},
			"stale_days": map[string]any{"type": "integer", "minimum": 1, "maximum": 36500},
			"root_kinds": map[string]any{"type": "array", "maxItems": 50, "items": tokenSchema(), "description": "Page kinds exempt from the orphan and citation checks."},
		}),
	}
}

func saveTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "lore_save",
		Title:       "Save direct Lore edits",
		Description: "Lint and Git-commit direct edits under pages/ and sources/ in a single-writer repository. Any lint error returns status lint_failed with nothing committed. It has no revision guards; never use it while another agent or machine writes to the repository. Local stdio only.",
		Annotations: mutationAnnotations("Save direct Lore edits", true, true),
		InputSchema: objectSchema(nil, map[string]any{
			"message": map[string]any{"type": "string", "maxLength": 1024, "description": "Single-line Git commit subject."},
		}),
	}
}
