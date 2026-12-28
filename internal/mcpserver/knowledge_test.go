package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lore/internal/auth"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var knowledgeToolNames = []string{"lore_catalog", "lore_recall", "lore_impact", "lore_due", "lore_health", "lore_save"}

func connectServer(t *testing.T, server *Server) *mcp.ClientSession {
	t.Helper()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.ProtocolServer().Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "knowledge-test", Version: "1"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func offeredKnowledgeTools(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	offered := []string{}
	for _, name := range toolNames(list.Tools) {
		if slices.Contains(knowledgeToolNames, name) {
			offered = append(offered, name)
		}
	}
	return offered
}

func TestKnowledgeToolsOnLocalStdio(t *testing.T) {
	session := connectServer(t, New(newTestService(t), fullPrincipal(t), nil))
	if got := strings.Join(offeredKnowledgeTools(t, session), ","); got != "lore_catalog,lore_due,lore_health,lore_impact,lore_recall" {
		t.Fatalf("local-full tools = %s", got)
	}

	catalog := decodeOutput[CatalogOutput](t, callTool(t, session, "lore_catalog", map[string]any{"kind": "topic"}))
	if catalog.SchemaVersion != 1 || catalog.Status != "ok" || catalog.Operation != "lore_catalog" || !strings.HasPrefix(catalog.RequestID, "req_") ||
		len(catalog.Result.Pages) != 2 || catalog.Result.Pages[0].ID != "page_local_notes" || catalog.Result.SourceCount != 1 {
		t.Fatalf("catalog = %+v", catalog)
	}
	recalled := decodeOutput[RecallOutput](t, callTool(t, session, "lore_recall", map[string]any{"cue": "Is Project Foo still deployable?"}))
	if recalled.Operation != "lore_recall" || len(recalled.Result.Pages) != 1 || recalled.Result.Pages[0].ID != "page_project_foo" {
		t.Fatalf("recall = %+v", recalled)
	}
	cue := "normal evidence for transaction authorization"
	if found := decodeOutput[RecallOutput](t, callTool(t, session, "lore_recall", map[string]any{"cue": cue, "min_score": 0.1})); len(found.Result.Sources) != 1 || found.Result.Sources[0].CapturedAt == "" {
		t.Fatalf("recall sources = %+v", found)
	}
	if found := decodeOutput[RecallOutput](t, callTool(t, session, "lore_recall", map[string]any{"cue": cue, "min_score": 0.1, "sources": 0, "neighbors": 0})); len(found.Result.Sources) != 0 {
		t.Fatalf("suppressed recall sources = %+v", found)
	}
	impact := decodeOutput[ImpactOutput](t, callTool(t, session, "lore_impact", map[string]any{"reference": "page_project_foo"}))
	if impact.Operation != "lore_impact" || impact.Result.Target.ID != "page_project_foo" || impact.Result.MaxDepth != 2 {
		t.Fatalf("impact = %+v", impact)
	}
	missing, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "lore_impact", Arguments: map[string]any{"reference": "page_absent"}})
	if err != nil || !missing.IsError || !strings.Contains(toolResultText(t, missing), `"code":"not_found"`) {
		t.Fatalf("missing impact target = %+v, %v", missing, err)
	}
	due := decodeOutput[DueOutput](t, callTool(t, session, "lore_due", map[string]any{"as_of": "2026-08-01"}))
	if due.Operation != "lore_due" || due.Result.AsOf != "2026-08-01" || len(due.Result.Pages) != 0 {
		t.Fatalf("due = %+v", due)
	}
	health := decodeOutput[HealthOutput](t, callTool(t, session, "lore_health", map[string]any{"max_bytes": 1, "root_kinds": []string{"topic"}}))
	if health.Operation != "lore_health" || health.Result.PageCount != 3 || health.Result.TotalPageBytes == 0 {
		t.Fatalf("health = %+v", health)
	}
	orphans := []string{}
	for _, finding := range health.Result.Findings {
		if finding.Code == "orphan_page" {
			orphans = append(orphans, finding.ID)
		}
	}
	if strings.Join(orphans, ",") != "page_project_foo" {
		t.Fatalf("health orphans = %v", orphans)
	}

	query, err := auth.LocalProfile("local-query")
	if err != nil {
		t.Fatal(err)
	}
	querySession := connectServer(t, NewWithOptions(newTestService(t), query, nil, Options{AllowSingleWriterSave: true}))
	if got := strings.Join(offeredKnowledgeTools(t, querySession), ","); got != "lore_catalog,lore_due,lore_impact,lore_recall" {
		t.Fatalf("local-query tools = %s", got)
	}
	limited := testPrincipal(t, "limited", []auth.Permission{auth.PermissionQuery, auth.PermissionInspect, auth.PermissionCurate}, []string{"normal", "sensitive"})
	limited.Transport, limited.IsLocalStdio = auth.TransportStdio, true
	if got := offeredKnowledgeTools(t, connectServer(t, NewWithOptions(newTestService(t), limited, nil, Options{AllowSingleWriterSave: true}))); len(got) != 0 {
		t.Fatalf("principal without every sensitivity was offered %v", got)
	}
}

func TestSaveToolRequiresOptIn(t *testing.T) {
	service := newTestService(t)
	session := connectServer(t, NewWithOptions(service, fullPrincipal(t), nil, Options{AllowSingleWriterSave: true}))
	if !slices.Contains(offeredKnowledgeTools(t, session), "lore_save") {
		t.Fatal("lore_save is missing after opt-in")
	}
	if instructions := session.InitializeResult().Instructions; !strings.Contains(instructions, "single-writer save enabled") {
		t.Fatal("instructions do not explain the save exception")
	}
	if instructions := connectServer(t, New(service, fullPrincipal(t), nil)).InitializeResult().Instructions; strings.Contains(instructions, "lore_save") {
		t.Fatal("instructions mention lore_save without opt-in")
	}

	write := func(link string) {
		t.Helper()
		data := "---\nid: page_added\ntitle: Added\nkind: topic\ncreated: \"2026-07-29\"\nupdated: \"2026-07-29\"\nstatus: active\nsensitivity: normal\n---\n[link](" + link + ")\n"
		if err := os.WriteFile(filepath.Join(service.Repo.Root, "pages", "added.md"), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("missing.md")
	failed := decodeOutput[SaveOutput](t, callTool(t, session, "lore_save", map[string]any{}))
	if failed.Status != "lint_failed" || failed.Result.Committed || failed.Result.Lint.Errors == 0 {
		t.Fatalf("failed save = %+v", failed)
	}
	write("project-foo.md")
	saved := decodeOutput[SaveOutput](t, callTool(t, session, "lore_save", map[string]any{"message": "add a page"}))
	if saved.SchemaVersion != 1 || saved.Status != "ok" || saved.Operation != "lore_save" || !saved.Result.Committed ||
		strings.Join(saved.Result.Paths, ",") != "pages/added.md" {
		t.Fatalf("save = %+v", saved)
	}
	resources, err := session.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(resources.Resources, func(resource *mcp.Resource) bool { return resource.URI == "lore://pages/page_added" }) {
		t.Fatal("page resources were not refreshed after save")
	}
}

func TestKnowledgeToolsNeverReachHTTP(t *testing.T) {
	service := newTestService(t)
	principal := httpPrincipal(t, "remote_admin", []auth.Permission{
		auth.PermissionQuery, auth.PermissionCapture, auth.PermissionCurate, auth.PermissionInspect, auth.PermissionHistory,
	})
	// A forged local flag or sensitivity must not be enough either.
	forged := principal.Clone()
	forged.IsLocalStdio = true
	forged.AllowedSensitivities["local-only"] = struct{}{}
	token := encodedHTTPToken("admin")
	gateway := NewHTTPService(service, testHTTPConfig([]auth.BearerPrincipal{bearerEntry(t, principal, token)}), nil)
	overHTTP, _ := connectHTTPClient(t, gateway.Handler(), token, "")
	for name, session := range map[string]*mcp.ClientSession{
		"http":           overHTTP,
		"options":        connectServer(t, NewWithOptions(service, principal, nil, Options{AllowSingleWriterSave: true})),
		"forged options": connectServer(t, NewWithOptions(service, forged, nil, Options{AllowSingleWriterSave: true})),
	} {
		if offered := offeredKnowledgeTools(t, session); len(offered) != 0 {
			t.Errorf("%s was offered %v", name, offered)
		}
		for _, tool := range knowledgeToolNames {
			arguments := map[string]any{}
			if tool == "lore_recall" {
				arguments["cue"] = "Project Foo"
			}
			if tool == "lore_impact" {
				arguments["reference"] = "page_project_foo"
			}
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
			if err == nil && !result.IsError {
				t.Errorf("%s could call %s", name, tool)
			}
		}
	}
}
