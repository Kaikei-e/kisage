package cli_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/cli"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/ownership"
	"github.com/Kaikei-e/kisage/plan"
	"github.com/Kaikei-e/kisage/protocol"
	"github.com/Kaikei-e/kisage/provider"
	"github.com/Kaikei-e/kisage/scope"
)

var updateGolden = flag.Bool("update-golden", false, "update cli/testdata golden JSON files")

const testCLIVariantSchema = `@lkal "0.1"
lkal-schema = "0.3"
id = "kisage/test/service"
version = "1.2.0"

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

func setupTestCLIEnvWithSchema(t *testing.T, initialTarget, initialDecl string, sc *schema.Schema) (string, string, *protocol.MemoryStoreRepository, *cli.HostEnvironment, *cli.Runner) {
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
		Provider:         prov,
		StoreRepo:        repo,
		Locks:            locks,
		BatchIDGenerator: func() string { return "batch-golden" },
	})
	if err != nil {
		t.Fatal(err)
	}
	return targetPath, declPath, repo, hostEnv, cli.NewRunner(hostEnv)
}

func assertGoldenJSON(t *testing.T, name string, got []byte) {
	t.Helper()
	goldenPath := filepath.Join("testdata", name+".golden.json")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden file %s: %v", goldenPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden JSON mismatch for %s:\n--- got ---\n%s\n--- want ---\n%s", name, string(got), string(want))
	}
}

func TestCLISchemaEndToEndAndJSONGoldens(t *testing.T) {
	sc, err := schema.Compile("service.schema.lkal", []byte(testCLIVariantSchema))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}

	targetPath, declPath, _, _, runner := setupTestCLIEnvWithSchema(
		t,
		"@lkal \"0.1\"\n",
		"@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n",
		sc,
	)

	// 1. Seed initial http variant with apply.
	var out, stderr bytes.Buffer
	if code := runner.Run([]string{"apply", declPath, "-json"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("initial apply failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	var seedDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &seedDoc); err != nil {
		t.Fatal(err)
	}
	if seedDoc.Schema == nil || seedDoc.Schema.ID != "kisage/test/service" || seedDoc.Schema.Version != "1.2.0" {
		t.Fatalf("unexpected schema on initial apply: %+v", seedDoc.Schema)
	}
	if seedDoc.Summary.Convergence != "Converged" || len(seedDoc.NormalExecution.InactiveVariantFields) != 0 {
		t.Fatalf("unexpected initial apply outcome: %+v", seedDoc)
	}

	// 2. Violating declaration -> plan blocked with K104 (JSON golden + text rendering).
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 0\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"plan", declPath, "-json"}, &out, &stderr); code != cli.ExitCodeError {
		t.Fatalf("expected plan exit 1 on K104, got %d (out=%s err=%s)", code, out.String(), stderr.String())
	}
	assertGoldenJSON(t, "plan_blocked_k104", out.Bytes())

	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"plan", declPath}, &out, &stderr); code != cli.ExitCodeError {
		t.Fatalf("expected text plan exit 1 on K104, got %d", code)
	}
	for _, want := range []string{"schema: id=kisage/test/service version=1.2.0", "K104 /service/http_port:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text plan missing %q:\n%s", want, out.String())
		}
	}

	// 3. Discriminator switch http -> grpc: plan shows inactiveVariantFields + K605,
	//    apply succeeds with K605 + inactiveVariantFields, explain shows inactiveVariant
	//    and schemaDefault, then prune clears them and converges.
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\nservice {\n  mode = .grpc\n  grpc_addr = \"127.0.0.1:9000\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"plan", declPath, "-json"}, &out, &stderr); code != cli.ExitCodeError {
		// plans.prune is blocked before apply because mode is still .http in target.
		t.Fatalf("expected exit 1 on pre-apply switch plan (prune blocked before mode changes), got %d (out=%s err=%s)", code, out.String(), stderr.String())
	}
	assertGoldenJSON(t, "plan_switch_inactive", out.Bytes())

	out.Reset()
	stderr.Reset()
	_ = runner.Run([]string{"plan", declPath}, &out, &stderr)
	for _, want := range []string{"schema: id=kisage/test/service version=1.2.0", "inactiveVariantFields: /service/http_port", "K605 /service/http_port:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("switch text plan missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"apply", declPath, "-json"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("discriminator switch apply failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	assertGoldenJSON(t, "apply_switch_inactive", out.Bytes())

	var applyDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &applyDoc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(applyDoc.NormalExecution.InactiveVariantFields, []string{"/service/http_port"}) {
		t.Fatalf("apply inactiveVariantFields = %v, want [/service/http_port]", applyDoc.NormalExecution.InactiveVariantFields)
	}
	if applyDoc.Summary.Convergence != "NotConverged" {
		t.Fatalf("expected NotConverged before prune, got %q", applyDoc.Summary.Convergence)
	}
	textApply := cli.FormatOutcomeText(&cli.ExecutionOutcome{CommandDoc: &applyDoc})
	for _, want := range []string{"schema: id=kisage/test/service version=1.2.0", "inactiveVariantFields: /service/http_port", "K605 /service/http_port:"} {
		if !strings.Contains(textApply, want) {
			t.Errorf("apply text output missing %q:\n%s", want, textApply)
		}
	}

	// Explain inactive variant field (/service/http_port) -> golden JSON + text.
	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"explain", declPath, "/service/http_port", "-json"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("explain /service/http_port failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	assertGoldenJSON(t, "explain_inactive_variant", out.Bytes())

	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"explain", declPath, "/service/http_port"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("explain text /service/http_port failed: code=%d", code)
	}
	for _, want := range []string{"schema: id=kisage/test/service version=1.2.0", "inactiveVariant=true"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("explain inactive text missing %q:\n%s", want, out.String())
		}
	}

	// Explain absent field with schema default (/service/timeout) -> golden JSON + text.
	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"explain", declPath, "/service/timeout", "-json"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("explain /service/timeout failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	assertGoldenJSON(t, "explain_schema_default", out.Bytes())

	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"explain", declPath, "/service/timeout"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("explain text /service/timeout failed: code=%d", code)
	}
	for _, want := range []string{"schema: id=kisage/test/service version=1.2.0", "schemaDefault=30"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("explain default text missing %q:\n%s", want, out.String())
		}
	}

	// 4. Prune deletes /service/http_port, clears K605 and inactiveVariantFields, and converges.
	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"prune", declPath, "-json"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("prune failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	var pruneDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &pruneDoc); err != nil {
		t.Fatal(err)
	}
	if pruneDoc.Summary.Execution != "Completed" || pruneDoc.Summary.Convergence != "Converged" {
		t.Fatalf("expected Completed + Converged after prune, got %+v", pruneDoc.Summary)
	}
	if len(pruneDoc.NormalExecution.InactiveVariantFields) != 0 || len(pruneDoc.Summary.Diagnostics) != 0 {
		t.Fatalf("expected prune to clear inactiveVariantFields and K605, got %+v", pruneDoc)
	}
	if bytes.Contains(out.Bytes(), []byte(`"inactiveVariantFields"`)) {
		t.Fatalf("prune JSON should omit empty inactiveVariantFields:\n%s", out.String())
	}

	finalRaw, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(finalRaw, []byte("http_port")) || !bytes.Contains(finalRaw, []byte("grpc_addr")) {
		t.Fatalf("unexpected final target after apply+prune:\n%s", finalRaw)
	}

	// 5. Detailed plan after prune returns exit 0 (NoOp).
	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"plan", declPath, "-detailed-exitcode", "-json"}, &out, &stderr); code != cli.ExitCodeOK {
		t.Fatalf("expected detailed exit 0 after convergence, got %d (out=%s)", code, out.String())
	}
}

func TestCLIDiagnosticListOrderingAndExitCodes(t *testing.T) {
	// 1. Multi-error LKAL declaration parse produces N K101 diagnostics and exit code 64 (1 for plan -detailed-exitcode).
	multiParseErr := "@lkal \"0.1\"\n\"$bad\" = 1\ndup = 1\ndup = 2\nmixed = [1, \"two\"]\n"
	_, declPath, _, _, runner := setupTestCLIEnv(t, "@lkal \"0.1\"\nx = 1\n", multiParseErr)

	var out, stderr bytes.Buffer
	if code := runner.Run([]string{"apply", declPath, "-json"}, &out, &stderr); code != cli.ExitCodeUsage {
		t.Fatalf("expected exit 64 for multi-error LKAL declaration, got %d (err=%s)", code, stderr.String())
	}
	var applyDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &applyDoc); err != nil {
		t.Fatal(err)
	}
	if applyDoc.Summary.Execution != "Blocked" || len(applyDoc.Summary.Diagnostics) != 3 || len(applyDoc.NormalExecution.Diagnostics) != 3 {
		t.Fatalf("expected 3 K101 diagnostics in Blocked outcome, got %+v", applyDoc)
	}
	// Verify ADR 0005 deterministic ordering (all have empty path, so sorted by code then reason: L201 < L204 < L205).
	wantOrder := []string{"[L201", "[L204", "[L205"}
	for i, prefix := range wantOrder {
		d := applyDoc.Summary.Diagnostics[i]
		if d.Code != string(model.CodeInvalidInput) || !strings.HasPrefix(d.Reason, prefix) {
			t.Errorf("diag[%d] = %+v, want K101 with prefix %q", i, d, prefix)
		}
	}

	out.Reset()
	stderr.Reset()
	if code := runner.Run([]string{"plan", declPath, "-detailed-exitcode", "-json"}, &out, &stderr); code != cli.ExitCodeError {
		t.Fatalf("expected exit 1 for plan -detailed-exitcode on multi-error LKAL declaration, got %d", code)
	}
	var planDoc cli.PlanDocument
	if err := json.Unmarshal(out.Bytes(), &planDoc); err != nil {
		t.Fatal(err)
	}
	if len(planDoc.Plans.Apply.Summary.Diagnostics) != 3 {
		t.Fatalf("expected 3 K101 diagnostics in plan output, got %+v", planDoc.Plans.Apply.Summary.Diagnostics)
	}

	// 2. Multi-error target file parse produces N K301 diagnostics and exit code 1 with matching counts.
	_, declPath2, _, _, runner2 := setupTestCLIEnv(t, multiParseErr, "@lkal \"0.1\"\nx = 1\n")
	out.Reset()
	stderr.Reset()
	if code := runner2.Run([]string{"apply", declPath2, "-json"}, &out, &stderr); code != cli.ExitCodeError {
		t.Fatalf("expected exit 1 for target parse error, got %d", code)
	}
	var obsDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &obsDoc); err != nil {
		t.Fatal(err)
	}
	if obsDoc.Summary.Execution != "Failed" || len(obsDoc.Summary.Diagnostics) != 3 || obsDoc.Summary.Counts.ObservationUnavailable != 3 {
		t.Fatalf("expected 3 K301 diagnostics and count=3, got %+v", obsDoc.Summary)
	}

	// 3. Direct BuildErrorOutcome with unsorted K103 DiagnosticList sorts by path then code, IsUsageError == false, exit 1.
	k103List := model.DiagnosticList{
		{Code: model.CodeSchemaCompileError, Path: model.MustParsePath("/z/b"), Reason: "[L604] bad pattern", NextAction: "fix pattern"},
		{Code: model.CodeSchemaCompileError, Path: model.MustParsePath("/a/c"), Reason: "[L602] unresolved", NextAction: "fix def"},
		{Code: model.CodeSchemaCompileError, Reason: "[L607] unsupported version", NextAction: "fix version"},
	}
	if cli.IsUsageError(k103List) {
		t.Fatal("K103 DiagnosticList must not be a usage error")
	}
	errOut := cli.BuildErrorOutcome(cli.ParsedCommand{Subcommand: cli.SubcommandApply}, cli.ResolvedContext{}, nil, k103List)
	if errOut.ExitCode != cli.ExitCodeError || errOut.ExecutionStatus != protocol.SummaryFailed {
		t.Fatalf("expected exit 1 and SummaryFailed for K103 list, got code=%d status=%v", errOut.ExitCode, errOut.ExecutionStatus)
	}
	gotPaths := []string{
		errOut.CommandDoc.Summary.Diagnostics[0].Path,
		errOut.CommandDoc.Summary.Diagnostics[1].Path,
		errOut.CommandDoc.Summary.Diagnostics[2].Path,
	}
	if !slices.Equal(gotPaths, []string{"", "/a/c", "/z/b"}) {
		t.Fatalf("K103 diagnostics not sorted in ADR 0005 path order: %v", gotPaths)
	}

	// 4. Unknown --schema-file flag is rejected as usage error (exit 64).
	if _, err := cli.ParseArgs([]string{"plan", declPath, "--schema-file", "/tmp/a.schema.lkal"}); err == nil || !cli.IsUsageError(err) {
		t.Fatalf("expected usage error for --schema-file flag, got %v", err)
	}
}

func TestCLINoSchemaOmitsAdditiveFields(t *testing.T) {
	_, declPath, _, _, runner := setupTestCLIEnv(
		t,
		"@lkal \"0.1\"\napp {\n  k = \"v1\"\n}\n",
		"@lkal \"0.1\"\napp {\n  k = \"v1\"\n}\n",
	)
	for _, args := range [][]string{
		{"plan", declPath, "-json"},
		{"apply", declPath, "-json"},
		{"explain", declPath, "/app/k", "-json"},
	} {
		var out, stderr bytes.Buffer
		if code := runner.Run(args, &out, &stderr); code != cli.ExitCodeOK {
			t.Fatalf("args=%v failed: code=%d err=%s", args, code, stderr.String())
		}
		for _, absent := range []string{`"schema"`, `"inactiveVariantFields"`, `"inactiveVariant"`, `"schemaDefault"`} {
			if bytes.Contains(out.Bytes(), []byte(absent)) {
				t.Fatalf("args=%v without schema unexpectedly emitted %s:\n%s", args, absent, out.String())
			}
		}
	}
	for _, args := range [][]string{
		{"plan", declPath},
		{"apply", declPath},
		{"explain", declPath, "/app/k"},
	} {
		var out, stderr bytes.Buffer
		if code := runner.Run(args, &out, &stderr); code != cli.ExitCodeOK {
			t.Fatalf("args=%v failed: code=%d err=%s", args, code, stderr.String())
		}
		for _, absent := range []string{"schema:", "inactiveVariantFields:", "inactiveVariant=", "schemaDefault="} {
			if strings.Contains(out.String(), absent) {
				t.Fatalf("args=%v text output without schema unexpectedly emitted %q:\n%s", args, absent, out.String())
			}
		}
	}
}

func TestNewHostEnvironment_FailingBindingLeavesProviderUntouched(t *testing.T) {
	sc, err := schema.Compile("service.schema.lkal", []byte(testCLIVariantSchema))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}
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
	if err := os.WriteFile(targetPath, []byte("@lkal \"0.1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\n"), 0o600); err != nil {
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
	rootRule, err := scope.NewRootRule(scope.PermAll)
	if err != nil {
		t.Fatal(err)
	}
	validScope := scope.MustNew(rootRule)

	_, err = cli.NewHostEnvironment(cli.HostEnvironmentConfig{
		HostActor: actorA,
		Registry:  reg,
		DeclarationBindings: []cli.DeclarationBinding{
			{
				DeclarationFile: declPath,
				Resource:        testResID,
				Scope:           validScope,
				Schema:          sc,
			},
			{
				DeclarationFile: filepath.Join(rootDir, "decl2.lkal"),
				Resource:        "unregistered-resource",
				Scope:           validScope,
			},
		},
		Provider:  prov,
		StoreRepo: protocol.NewMemoryStoreRepository(ownership.NewStore(), nil),
		Locks:     locks,
	})
	if err == nil {
		t.Fatal("expected NewHostEnvironment to fail on unregistered second binding")
	}
	if got := prov.Schema(testResID); got != nil {
		t.Fatalf("expected provider to remain without schemas after NewHostEnvironment error, got %v", got)
	}
}

func TestBuildReconcileDocument_InactiveVariantFieldsOnlyWhenApplied(t *testing.T) {
	tolerated := []model.Path{model.MustParsePath("/service/http_port")}
	planRes := &plan.Result{
		ToleratedInactivePaths: tolerated,
	}

	t.Run("applied receipt emits inactiveVariantFields", func(t *testing.T) {
		doc := cli.BuildReconcileDocument("sha256:test", &protocol.ReconcileResult{
			Mode:     plan.ModeApply,
			Resource: testResID,
			Plan:     planRes,
			NormalExecution: protocol.NormalPhaseResult{
				Status: protocol.NormalCompleted,
				Receipt: &provider.Receipt{
					BatchID: "b1",
					Outcome: provider.ReceiptApplied,
				},
			},
		})
		if !slices.Equal(doc.NormalExecution.InactiveVariantFields, []string{"/service/http_port"}) {
			t.Fatalf("expected inactiveVariantFields=[/service/http_port], got %v", doc.NormalExecution.InactiveVariantFields)
		}
	})

	nonEmitting := []struct {
		name   string
		normal protocol.NormalPhaseResult
	}{
		{
			name: "stopped before ApplyBatch (nil receipt, Blocked)",
			normal: protocol.NormalPhaseResult{
				Status: protocol.NormalBlocked,
			},
		},
		{
			name: "stopped before ApplyBatch (nil receipt, Failed)",
			normal: protocol.NormalPhaseResult{
				Status: protocol.NormalFailed,
			},
		},
		{
			name: "NotApplied receipt",
			normal: protocol.NormalPhaseResult{
				Status: protocol.NormalBlocked,
				Receipt: &provider.Receipt{
					BatchID: "b2",
					Outcome: provider.ReceiptNotApplied,
				},
			},
		},
		{
			name: "Indeterminate receipt",
			normal: protocol.NormalPhaseResult{
				Status: protocol.NormalIndeterminate,
				Receipt: &provider.Receipt{
					BatchID: "b3",
					Outcome: provider.ReceiptIndeterminate,
				},
			},
		},
		{
			name: "Failed after Applied (contract violation)",
			normal: protocol.NormalPhaseResult{
				Status:            protocol.NormalFailed,
				ContractViolation: true,
				Receipt: &provider.Receipt{
					BatchID: "b4",
					Outcome: provider.ReceiptApplied,
				},
			},
		},
	}

	for _, tc := range nonEmitting {
		t.Run(tc.name, func(t *testing.T) {
			doc := cli.BuildReconcileDocument("sha256:test", &protocol.ReconcileResult{
				Mode:            plan.ModeApply,
				Resource:        testResID,
				Plan:            planRes,
				NormalExecution: tc.normal,
			})
			if len(doc.NormalExecution.InactiveVariantFields) != 0 {
				t.Fatalf("expected no inactiveVariantFields for %s, got %v", tc.name, doc.NormalExecution.InactiveVariantFields)
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(raw, []byte(`"inactiveVariantFields"`)) {
				t.Fatalf("expected JSON to omit inactiveVariantFields for %s: %s", tc.name, raw)
			}
		})
	}
}
