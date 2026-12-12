package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/cli"
	"github.com/Kaikei-e/kisage/mcp"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/ownership"
	"github.com/Kaikei-e/kisage/protocol"
	"github.com/Kaikei-e/kisage/provider"
	"github.com/Kaikei-e/kisage/scope"
)

const testMCPVariantSchema = `@lkal "0.1"
lkal-schema = "0.3"
id = "kisage/mcp/service"
version = "2.0.0"

root {
  field "service" {
    type = .record
    discriminator = "mode"
    field "mode" {
      type = .enum
      required = true
      values = [.http, .grpc]
    }
    field "timeout" {
      type = .int
      min = 1
      default = 30
    }
    variant "http" {
      field "http_port" {
        type = .int
        required = true
        min = 1
        max = 65535
      }
    }
    variant "grpc" {
      field "grpc_addr" {
        type = .string
        required = true
      }
    }
  }
}
`

func setupMCPServerWithSchema(t *testing.T, initialTarget, initialDecl string, sc *schema.Schema) (string, *protocol.MemoryStoreRepository, *mcp.Server) {
	t.Helper()
	rootDir := t.TempDir()
	if err := os.Chmod(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockDir := t.TempDir()
	if err := os.Chmod(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(rootDir, "target.lkal")
	declPath := filepath.Join(rootDir, "decl.lkal")
	if err := os.WriteFile(targetPath, []byte(initialTarget), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declPath, []byte(initialDecl), 0o600); err != nil {
		t.Fatal(err)
	}
	phys, err := provider.InspectPhysicalIdentity(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := ownership.NewResourceRegistry(ownership.ResourceBinding{
		ID:             testResID,
		Provider:       ownership.ProviderLKALFile,
		ManagementRoot: rootDir,
		TargetPath:     targetPath,
		StoreID:        testStoreID,
		Physical:       phys,
	})
	if err != nil {
		t.Fatal(err)
	}
	prov, err := provider.NewLKALFileProvider(reg)
	if err != nil {
		t.Fatal(err)
	}
	locks, err := provider.NewFileLockManager(lockDir)
	if err != nil {
		t.Fatal(err)
	}
	repo := protocol.NewMemoryStoreRepository(ownership.NewStore(), nil)
	rootRule, err := scope.NewRootRule(scope.PermAll)
	if err != nil {
		t.Fatal(err)
	}
	hostEnv, err := cli.NewHostEnvironment(cli.HostEnvironmentConfig{
		HostActor: actorA,
		Registry:  reg,
		DeclarationBindings: []cli.DeclarationBinding{{
			DeclarationFile: declPath,
			Resource:        testResID,
			Scope:           scope.MustNew(rootRule),
			Schema:          sc,
		}},
		Provider:  prov,
		StoreRepo: repo,
		Locks:     locks,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := mcp.NewServer(hostEnv)
	if err != nil {
		t.Fatal(err)
	}
	return declPath, repo, srv
}

func TestMCPToolCatalogHasNoSchemaArguments(t *testing.T) {
	defs := mcp.Tools()
	if err := mcp.ValidateToolDefinitions(defs); err != nil {
		t.Fatalf("ValidateToolDefinitions failed: %v", err)
	}
	for _, d := range defs {
		if d.InputSchema.AdditionalProperties {
			t.Errorf("tool %q must disallow additionalProperties", d.Name)
		}
		for _, forbidden := range []string{"schema", "schemaFile", "schema_file"} {
			if _, ok := d.InputSchema.Properties[forbidden]; ok {
				t.Errorf("tool %q must not expose %q argument", d.Name, forbidden)
			}
		}
	}
}

func TestMCPRejectsUnknownSchemaFileArgument(t *testing.T) {
	declPath, _, srv := setupMCPServer(
		t,
		"@lkal \"0.1\"\napp {\n  k = \"v1\"\n}\n",
		"@lkal \"0.1\"\napp {\n  k = \"v1\"\n}\n",
	)
	fileJSON := mustJSONQuote(declPath)
	modernMeta := `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

	cases := []struct {
		name   string
		params string
	}{
		{
			name:   "legacy_plan_schemaFile",
			params: `{"name":"kisage_plan","arguments":{"file":` + fileJSON + `,"schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
		{
			name:   "modern_plan_schemaFile",
			params: `{"_meta":` + modernMeta + `,"name":"kisage_plan","arguments":{"file":` + fileJSON + `,"schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
		{
			name:   "apply_schemaFile",
			params: `{"name":"kisage_apply","arguments":{"file":` + fileJSON + `,"schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
		{
			name:   "prune_schemaFile",
			params: `{"name":"kisage_prune","arguments":{"file":` + fileJSON + `,"schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
		{
			name:   "explain_schemaFile",
			params: `{"name":"kisage_explain","arguments":{"file":` + fileJSON + `,"path":"/app/k","schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
		{
			name:   "adopt_schemaFile",
			params: `{"name":"kisage_adopt","arguments":{"file":` + fileJSON + `,"path":"/app/k","expect":"tok","ownerRevision":0,"schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
		{
			name:   "release_schemaFile",
			params: `{"name":"kisage_release","arguments":{"file":` + fileJSON + `,"path":"/app/k","expect":"tok","ownerRevision":0,"schemaFile":"/etc/kisage/custom.schema.lkal"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, _ := sendRPC(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+tc.params+`}`)
			if resp.Error == nil || resp.Error.Code != -32602 {
				t.Fatalf("expected -32602 Invalid Params for %s, got %+v", tc.name, resp)
			}
		})
	}
}

func TestMCPSchemaFieldsPassThroughAndNoSchemaOmitted(t *testing.T) {
	sc, err := schema.Compile("service.schema.lkal", []byte(testMCPVariantSchema))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}
	// 1. Seed initial http variant with apply; verify schema object passes through.
	declPath, _, srv := setupMCPServerWithSchema(
		t,
		"@lkal \"0.1\"\n",
		"@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n",
		sc,
	)
	seedRes := srv.CallTool(mcp.CallToolRequest{
		Name:      mcp.ToolApply,
		Arguments: mcp.ToolArguments{File: declPath},
	})
	if seedRes.IsError || seedRes.ExitCode != cli.ExitCodeOK {
		t.Fatalf("seed apply failed: %+v", seedRes)
	}
	seedDoc := seedRes.StructuredContent.(*cli.CommandDocument)
	if seedDoc.Schema == nil || seedDoc.Schema.ID != "kisage/mcp/service" || seedDoc.Schema.Version != "2.0.0" {
		t.Fatalf("expected bound schema on apply response, got %+v", seedDoc.Schema)
	}

	// 2. Violating declaration -> kisage_plan blocked with K104 and schema metadata.
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 0\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	badPlan := srv.CallTool(mcp.CallToolRequest{
		Name:      mcp.ToolPlan,
		Arguments: mcp.ToolArguments{File: declPath},
	})
	if !badPlan.IsError || badPlan.ExitCode != cli.ExitCodeError {
		t.Fatalf("expected blocked plan on K104, got %+v", badPlan)
	}
	badPlanDoc := badPlan.StructuredContent.(*cli.PlanDocument)
	if badPlanDoc.Schema == nil || badPlanDoc.Schema.ID != "kisage/mcp/service" || badPlanDoc.Schema.Version != "2.0.0" {
		t.Fatalf("missing schema on blocked plan: %+v", badPlanDoc.Schema)
	}
	if len(badPlanDoc.Plans.Apply.Summary.Diagnostics) == 0 || badPlanDoc.Plans.Apply.Summary.Diagnostics[0].Code != string(model.CodeSchemaViolation) {
		t.Fatalf("expected K104 in blocked plan, got %+v", badPlanDoc.Plans.Apply.Summary.Diagnostics)
	}

	// 3. Discriminator switch -> apply passes through schema, inactiveVariantFields, and K605 over JSON-RPC too.
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\nservice {\n  mode = .grpc\n  grpc_addr = \"127.0.0.1:9000\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	planResp, planRaw := sendRPC(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kisage_plan","arguments":{"file":`+mustJSONQuote(declPath)+`}}}`)
	if planResp.Error != nil {
		t.Fatalf("kisage_plan RPC failed: %+v", planResp.Error)
	}
	planSC := planRaw["result"].(map[string]any)["structuredContent"].(map[string]any)
	planSchema := planSC["schema"].(map[string]any)
	if planSchema["id"] != "kisage/mcp/service" || planSchema["version"] != "2.0.0" {
		t.Fatalf("unexpected plan schema JSON: %v", planSchema)
	}
	applyPlanNorm := planSC["plans"].(map[string]any)["apply"].(map[string]any)["normalExecution"].(map[string]any)
	if got := toStringSlice(t, applyPlanNorm["inactiveVariantFields"]); !slices.Equal(got, []string{"/service/http_port"}) {
		t.Fatalf("plan inactiveVariantFields = %v, want [/service/http_port]", got)
	}

	applyResp, applyRaw := sendRPC(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"schemaFile":"/ignored.schema.lkal"},"name":"kisage_apply","arguments":{"file":`+mustJSONQuote(declPath)+`}}}`)
	if applyResp.Error != nil {
		t.Fatalf("kisage_apply RPC failed: %+v", applyResp.Error)
	}
	applySC := applyRaw["result"].(map[string]any)["structuredContent"].(map[string]any)
	applyNorm := applySC["normalExecution"].(map[string]any)
	if got := toStringSlice(t, applyNorm["inactiveVariantFields"]); !slices.Equal(got, []string{"/service/http_port"}) {
		t.Fatalf("apply inactiveVariantFields = %v, want [/service/http_port]", got)
	}
	// Verify Content[0].Text JSON matches structuredContent fields.
	var textDoc cli.CommandDocument
	contentText := applyRaw["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if err := json.Unmarshal([]byte(contentText), &textDoc); err != nil {
		t.Fatalf("unmarshal apply text content: %v", err)
	}
	if textDoc.Schema == nil || textDoc.Schema.ID != "kisage/mcp/service" || !slices.Equal(textDoc.NormalExecution.InactiveVariantFields, []string{"/service/http_port"}) {
		t.Fatalf("apply text JSON missing schema fields: %+v", textDoc)
	}

	// 4. kisage_explain passes through inactiveVariant and schemaDefault.
	expInactive := srv.CallTool(mcp.CallToolRequest{
		Name:      mcp.ToolExplain,
		Arguments: mcp.ToolArguments{File: declPath, Path: "/service/http_port"},
	})
	expInactiveDoc := expInactive.StructuredContent.(*cli.CommandDocument)
	if !expInactiveDoc.Explanation.InactiveVariant {
		t.Fatalf("expected inactiveVariant=true on /service/http_port, got %+v", expInactiveDoc.Explanation)
	}
	expDefault := srv.CallTool(mcp.CallToolRequest{
		Name:      mcp.ToolExplain,
		Arguments: mcp.ToolArguments{File: declPath, Path: "/service/timeout"},
	})
	expDefaultDoc := expDefault.StructuredContent.(*cli.CommandDocument)
	if expDefaultDoc.Explanation.SchemaDefault != "30" || expDefaultDoc.Explanation.InactiveVariant {
		t.Fatalf("expected schemaDefault=\"30\" on /service/timeout, got %+v", expDefaultDoc.Explanation)
	}

	// 5. kisage_prune clears inactiveVariantFields and converges.
	pruneRes := srv.CallTool(mcp.CallToolRequest{
		Name:      mcp.ToolPrune,
		Arguments: mcp.ToolArguments{File: declPath},
	})
	if pruneRes.IsError || pruneRes.ExitCode != cli.ExitCodeOK {
		t.Fatalf("kisage_prune failed: %+v", pruneRes)
	}
	pruneDoc := pruneRes.StructuredContent.(*cli.CommandDocument)
	if len(pruneDoc.NormalExecution.InactiveVariantFields) != 0 || pruneDoc.Summary.Convergence != "Converged" {
		t.Fatalf("expected prune to clear inactiveVariantFields and converge, got %+v", pruneDoc)
	}

	// 6. Multi-error LKAL parse failure expands to N diagnostics in MCP.
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\n\"$bad\" = 1\ndup = 1\ndup = 2\nmixed = [1, \"two\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parseErrRes := srv.CallTool(mcp.CallToolRequest{
		Name:      mcp.ToolApply,
		Arguments: mcp.ToolArguments{File: declPath},
	})
	if !parseErrRes.IsError || parseErrRes.ExitCode != cli.ExitCodeUsage {
		t.Fatalf("expected usage error (64) on multi-error parse, got %+v", parseErrRes)
	}
	parseErrDoc := parseErrRes.StructuredContent.(*cli.CommandDocument)
	if len(parseErrDoc.Summary.Diagnostics) != 3 {
		t.Fatalf("expected 3 K101 diagnostics, got %d: %+v", len(parseErrDoc.Summary.Diagnostics), parseErrDoc.Summary.Diagnostics)
	}

	// 7. With no schema bound, none of the new additive JSON keys are emitted.
	noSchemaDecl, _, noSchemaSrv := setupMCPServer(t, "@lkal \"0.1\"\napp {\n  k = \"v1\"\n}\n", "@lkal \"0.1\"\napp {\n  k = \"v1\"\n}\n")
	for _, req := range []mcp.CallToolRequest{
		{Name: mcp.ToolPlan, Arguments: mcp.ToolArguments{File: noSchemaDecl}},
		{Name: mcp.ToolExplain, Arguments: mcp.ToolArguments{File: noSchemaDecl, Path: "/app/k"}},
	} {
		res := noSchemaSrv.CallTool(req)
		rawText := res.Content[0].Text
		for _, absent := range []string{`"schema"`, `"inactiveVariantFields"`, `"inactiveVariant"`, `"schemaDefault"`} {
			if strings.Contains(rawText, absent) {
				t.Fatalf("tool %s without schema unexpectedly emitted %s:\n%s", req.Name, absent, rawText)
			}
		}
	}
}

func toStringSlice(t *testing.T, v any) []string {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("expected JSON array, got %T (%#v)", v, v)
	}
	out := make([]string, len(arr))
	for i, elem := range arr {
		s, ok := elem.(string)
		if !ok {
			t.Fatalf("expected string element at %d, got %T", i, elem)
		}
		out[i] = s
	}
	return out
}
