package provider_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/observation"
	"github.com/Kaikei-e/kisage/ownership"
	"github.com/Kaikei-e/kisage/plan"
	"github.com/Kaikei-e/kisage/provider"
)

const testVariantSchemaSrc = `@lkal "0.1"
lkal-schema = "0.3"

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
      field "http_host" {
        type = .string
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

const testInactiveRecordSchemaSrc = `@lkal "0.1"
lkal-schema = "0.3"

root {
  field "service" {
    type = .record
    discriminator = "mode"
    field "mode" {
      type = .enum
      required = true
      values = [.http, .grpc]
    }
    variant "http" {
      field "http_cfg" {
        type = .record
        field "port" { type = .int, required = true, min = 1 }
      }
    }
    variant "grpc" {
      field "grpc_addr" { type = .string, required = true }
    }
  }
}
`

func mustCompileTestSchema(t *testing.T, src string) *schema.Schema {
	t.Helper()
	sc, err := schema.Compile("test.schema.lkal", []byte(src))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}
	return sc
}

func setupSchemaProvider(t *testing.T, initialContent string) (string, string, *provider.LKALFileProvider) {
	t.Helper()
	rootDir := t.TempDir()
	if err := os.Chmod(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(rootDir, "config.lkal")
	if err := os.WriteFile(targetPath, []byte(initialContent), 0o600); err != nil {
		t.Fatal(err)
	}
	phys, err := provider.InspectPhysicalIdentity(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := ownership.NewResourceRegistry(ownership.ResourceBinding{
		ID:             "res-config",
		Provider:       ownership.ProviderLKALFile,
		ManagementRoot: rootDir,
		TargetPath:     targetPath,
		StoreID:        "store-main",
		Physical:       phys,
	})
	if err != nil {
		t.Fatal(err)
	}
	prov, err := provider.NewLKALFileProvider(reg)
	if err != nil {
		t.Fatal(err)
	}
	return rootDir, targetPath, prov
}

func findDiag(diags []model.Diagnostic, code model.DiagnosticCode, rawPath string) (model.Diagnostic, bool) {
	want := model.MustParsePath(rawPath)
	for _, d := range diags {
		if d.Code == code && d.Path.Equal(want) {
			return d, true
		}
	}
	return model.Diagnostic{}, false
}

func TestSchemaValidate_ViolationReturnsNotAppliedPreservesFileAndReportsLineCol(t *testing.T) {
	sc := mustCompileTestSchema(t, testVariantSchemaSrc)
	initial := "@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n"
	rootDir, targetPath, prov := setupSchemaProvider(t, initial)
	if err := prov.SetSchema("res-config", sc); err != nil {
		t.Fatalf("SetSchema failed: %v", err)
	}
	if prov.Schema("res-config") != sc {
		t.Fatalf("Schema getter did not return bound schema")
	}

	tempHookCalled := false
	prov.Hooks.BeforeTempWrite = func(ownership.ResourceID, string) error {
		tempHookCalled = true
		return nil
	}

	ops := []plan.EnvironmentOp{
		{
			Path:     model.MustParsePath("/service/http_port"),
			Op:       ownership.PendingOpSet,
			Expected: observation.MustPresentLeaf(lkal.Int(8080)),
			Target:   lkal.Int(0),
		},
		{
			Path:     model.MustParsePath("/service/http_host"),
			Op:       ownership.PendingOpSet,
			Expected: observation.AbsentObserved(),
			Target:   lkal.Int(123),
		},
	}

	// Compute the formatted bytes that would have been written so we can check
	// that line:col positions refer to the candidate output rather than the old file.
	candidateBytes, _, unvalidatedReceipt := provider.ApplyBatchToBytes(targetPath, []byte(initial), "b-preview", ops)
	if unvalidatedReceipt.Outcome != provider.ReceiptApplied {
		t.Fatalf("expected unvalidated preview to succeed, got %+v", unvalidatedReceipt)
	}
	candidateFile, err := lkal.Parse(targetPath, candidateBytes)
	if err != nil {
		t.Fatalf("parse candidate bytes failed: %v", err)
	}
	portLoc, ok := candidateFile.Locate([]string{"service", "http_port"})
	if !ok {
		t.Fatal("failed to locate /service/http_port in candidate bytes")
	}
	hostLoc, ok := candidateFile.Locate([]string{"service", "http_host"})
	if !ok {
		t.Fatal("failed to locate /service/http_host in candidate bytes")
	}

	receipt := prov.ApplyBatch("res-config", "b-invalid", ops)
	if receipt.Outcome != provider.ReceiptNotApplied {
		t.Fatalf("expected ReceiptNotApplied, got %+v", receipt)
	}
	if tempHookCalled {
		t.Fatal("schema violation must fail before temp file creation")
	}

	afterBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterBytes, []byte(initial)) {
		t.Fatalf("target file bytes changed on schema violation:\ngot:\n%s\nwant:\n%s", afterBytes, initial)
	}
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected no temporary files left in rootDir, got %d entries", len(entries))
	}

	if len(receipt.Diagnostics) != 2 {
		t.Fatalf("expected 2 K104 diagnostics, got %d: %+v", len(receipt.Diagnostics), receipt.Diagnostics)
	}
	for _, d := range receipt.Diagnostics {
		if d.Code != model.CodeSchemaViolation {
			t.Fatalf("expected CodeSchemaViolation (K104), got %+v", d)
		}
	}

	portDiag, ok := findDiag(receipt.Diagnostics, model.CodeSchemaViolation, "/service/http_port")
	if !ok {
		t.Fatalf("missing K104 diagnostic for /service/http_port in %+v", receipt.Diagnostics)
	}
	wantPortPos := fmt.Sprintf("at %s:%d:%d]", targetPath, portLoc.Value.Line, portLoc.Value.Col)
	if !strings.Contains(portDiag.Reason, wantPortPos) {
		t.Fatalf("expected port diagnostic reason %q to contain %q", portDiag.Reason, wantPortPos)
	}

	hostDiag, ok := findDiag(receipt.Diagnostics, model.CodeSchemaViolation, "/service/http_host")
	if !ok {
		t.Fatalf("missing K104 diagnostic for /service/http_host in %+v", receipt.Diagnostics)
	}
	wantHostPos := fmt.Sprintf("at %s:%d:%d]", targetPath, hostLoc.Value.Line, hostLoc.Value.Col)
	if !strings.Contains(hostDiag.Reason, wantHostPos) {
		t.Fatalf("expected newly added host diagnostic reason %q to contain %q", hostDiag.Reason, wantHostPos)
	}
}

func TestSchemaValidate_ToleratedInactiveLeafAppliedWithK605(t *testing.T) {
	sc := mustCompileTestSchema(t, testVariantSchemaSrc)
	initial := "@lkal \"0.1\"\n### keep header comment\nservice {\n  mode = .http\n  http_port = 8080\n}\n"
	_, targetPath, prov := setupSchemaProvider(t, initial)
	if err := prov.SetSchema("res-config", sc); err != nil {
		t.Fatal(err)
	}

	ops := []plan.EnvironmentOp{
		{
			Path:     model.MustParsePath("/service/mode"),
			Op:       ownership.PendingOpSet,
			Expected: observation.MustPresentLeaf(lkal.Enum("http")),
			Target:   lkal.Enum("grpc"),
		},
		{
			Path:     model.MustParsePath("/service/grpc_addr"),
			Op:       ownership.PendingOpSet,
			Expected: observation.AbsentObserved(),
			Target:   lkal.String("127.0.0.1:9000"),
		},
	}

	// Without tolerating /service/http_port, switching variants must block with K104.
	blocked := prov.ApplyBatch("res-config", "b-without-toleration", ops)
	if blocked.Outcome != provider.ReceiptNotApplied {
		t.Fatalf("expected ReceiptNotApplied without tolerated inactive path, got %+v", blocked)
	}
	dBlocked, ok := findDiag(blocked.Diagnostics, model.CodeSchemaViolation, "/service/http_port")
	if !ok || !regexp.MustCompile(`at .+:\d+:\d+]`).MatchString(dBlocked.Reason) {
		t.Fatalf("expected K104 at /service/http_port with file:line:col, got %+v", blocked.Diagnostics)
	}
	unchanged, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(unchanged) != initial {
		t.Fatalf("file changed on blocked variant switch:\n%s", unchanged)
	}

	// With /service/http_port tolerated, apply writes the formatted bytes containing
	// the untouched inactive leaf and returns K605 on the receipt.
	applied := prov.ApplyBatchWithOptions("res-config", "b-with-toleration", ops, provider.ApplyBatchOptions{
		ToleratedInactivePaths: []model.Path{
			model.MustParsePath("/service/http_port"),
			model.MustParsePath("/service/grpc_addr"), // active field must not produce K605
		},
	})
	if applied.Outcome != provider.ReceiptApplied {
		t.Fatalf("expected ReceiptApplied with tolerated inactive leaf, got %+v", applied)
	}
	if len(applied.Diagnostics) != 1 {
		t.Fatalf("expected exactly 1 K605 diagnostic, got %+v", applied.Diagnostics)
	}
	k605 := applied.Diagnostics[0]
	if k605.Code != model.CodeSchemaInactiveVariantPendingPrune ||
		!k605.Path.Equal(model.MustParsePath("/service/http_port")) ||
		k605.NextAction != plan.NextActionPrune {
		t.Fatalf("unexpected K605 diagnostic: %+v", k605)
	}

	writtenBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	written := string(writtenBytes)
	if !strings.Contains(written, "### keep header comment") {
		t.Fatalf("expected header comment preserved, got:\n%s", written)
	}
	parsed, err := lkal.Parse(targetPath, writtenBytes)
	if err != nil {
		t.Fatalf("written bytes failed to parse: %v", err)
	}
	if v, err := parsed.Get("service/mode"); err != nil || !model.EqualLeafValues(v, lkal.Enum("grpc")) {
		t.Fatalf("expected service/mode = .grpc, got %v (err=%v)", v, err)
	}
	if v, err := parsed.Get("service/grpc_addr"); err != nil || !model.EqualLeafValues(v, lkal.String("127.0.0.1:9000")) {
		t.Fatalf("expected service/grpc_addr = \"127.0.0.1:9000\", got %v (err=%v)", v, err)
	}
	if v, err := parsed.Get("service/http_port"); err != nil || !model.EqualLeafValues(v, lkal.Int(8080)) {
		t.Fatalf("expected tolerated inactive leaf service/http_port = 8080 to remain on disk, got %v (err=%v)", v, err)
	}
}

func TestSchemaValidate_NonInactiveToleratedPathIgnoredAndBlocks(t *testing.T) {
	t.Run("active_or_unknown_field_ignored", func(t *testing.T) {
		sc := mustCompileTestSchema(t, testVariantSchemaSrc)
		initial := "@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n"
		_, targetPath, prov := setupSchemaProvider(t, initial)
		if err := prov.SetSchema("res-config", sc); err != nil {
			t.Fatal(err)
		}

		// Request tolerating an unknown field and an invalid active field; neither
		// is an inactive-variant field, so both must be ignored and block with K104.
		ops := []plan.EnvironmentOp{
			{
				Path:     model.MustParsePath("/service/http_port"),
				Op:       ownership.PendingOpSet,
				Expected: observation.MustPresentLeaf(lkal.Int(8080)),
				Target:   lkal.Int(0),
			},
			{
				Path:     model.MustParsePath("/service/not_a_variant_field"),
				Op:       ownership.PendingOpSet,
				Expected: observation.AbsentObserved(),
				Target:   lkal.String("unexpected"),
			},
		}
		receipt := prov.ApplyBatchWithOptions("res-config", "b-non-inactive", ops, provider.ApplyBatchOptions{
			ToleratedInactivePaths: []model.Path{
				model.MustParsePath("/service/http_port"),
				model.MustParsePath("/service/not_a_variant_field"),
			},
		})
		if receipt.Outcome != provider.ReceiptNotApplied {
			t.Fatalf("expected ReceiptNotApplied, got %+v", receipt)
		}
		if _, ok := findDiag(receipt.Diagnostics, model.CodeSchemaViolation, "/service/http_port"); !ok {
			t.Fatalf("expected K104 at /service/http_port, got %+v", receipt.Diagnostics)
		}
		if _, ok := findDiag(receipt.Diagnostics, model.CodeSchemaViolation, "/service/not_a_variant_field"); !ok {
			t.Fatalf("expected K104 at /service/not_a_variant_field, got %+v", receipt.Diagnostics)
		}
		for _, d := range receipt.Diagnostics {
			if d.Code == model.CodeSchemaInactiveVariantPendingPrune {
				t.Fatalf("unexpected K605 on blocked apply: %+v", d)
			}
		}
		after, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != initial {
			t.Fatalf("target file changed despite non-inactive rejection")
		}
	})

	t.Run("inactive_record_not_leaf_ignored", func(t *testing.T) {
		sc := mustCompileTestSchema(t, testInactiveRecordSchemaSrc)
		initial := "@lkal \"0.1\"\nservice {\n  mode = .http\n  http_cfg {\n    port = 8080\n  }\n}\n"
		_, targetPath, prov := setupSchemaProvider(t, initial)
		if err := prov.SetSchema("res-config", sc); err != nil {
			t.Fatal(err)
		}

		ops := []plan.EnvironmentOp{
			{
				Path:     model.MustParsePath("/service/mode"),
				Op:       ownership.PendingOpSet,
				Expected: observation.MustPresentLeaf(lkal.Enum("http")),
				Target:   lkal.Enum("grpc"),
			},
			{
				Path:     model.MustParsePath("/service/grpc_addr"),
				Op:       ownership.PendingOpSet,
				Expected: observation.AbsentObserved(),
				Target:   lkal.String("127.0.0.1:9000"),
			},
		}
		receipt := prov.ApplyBatchWithOptions("res-config", "b-inactive-record", ops, provider.ApplyBatchOptions{
			ToleratedInactivePaths: []model.Path{
				model.MustParsePath("/service/http_cfg"),
				model.MustParsePath("/service/http_cfg/port"),
			},
		})
		if receipt.Outcome != provider.ReceiptNotApplied {
			t.Fatalf("expected ReceiptNotApplied for inactive Record, got %+v", receipt)
		}
		if _, ok := findDiag(receipt.Diagnostics, model.CodeSchemaViolation, "/service/http_cfg"); !ok {
			t.Fatalf("expected K104 at /service/http_cfg, got %+v", receipt.Diagnostics)
		}
		after, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != initial {
			t.Fatalf("target file changed on inactive Record rejection")
		}
	})
}

func TestSchemaValidate_SetSchemaValidationAndPerResourceBinding(t *testing.T) {
	sc := mustCompileTestSchema(t, testVariantSchemaSrc)
	rootDir := t.TempDir()
	if err := os.Chmod(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(rootDir, "a.lkal")
	fileB := filepath.Join(rootDir, "b.lkal")
	initial := "@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n"
	for _, p := range []string{fileA, fileB} {
		if err := os.WriteFile(p, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	physA, err := provider.InspectPhysicalIdentity(fileA)
	if err != nil {
		t.Fatal(err)
	}
	physB, err := provider.InspectPhysicalIdentity(fileB)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := ownership.NewResourceRegistry(
		ownership.ResourceBinding{ID: "res-a", Provider: ownership.ProviderLKALFile, ManagementRoot: rootDir, TargetPath: fileA, StoreID: "store-1", Physical: physA},
		ownership.ResourceBinding{ID: "res-b", Provider: ownership.ProviderLKALFile, ManagementRoot: rootDir, TargetPath: fileB, StoreID: "store-1", Physical: physB},
	)
	if err != nil {
		t.Fatal(err)
	}
	prov, err := provider.NewLKALFileProvider(reg)
	if err != nil {
		t.Fatal(err)
	}

	if err := prov.SetSchema("unregistered", sc); err == nil {
		t.Fatal("expected SetSchema on unregistered resource to fail")
	}
	if err := prov.SetSchema("res-a", sc); err != nil {
		t.Fatal(err)
	}

	badOps := []plan.EnvironmentOp{{
		Path:     model.MustParsePath("/service/http_port"),
		Op:       ownership.PendingOpSet,
		Expected: observation.MustPresentLeaf(lkal.Int(8080)),
		Target:   lkal.Int(0),
	}}
	if r := prov.ApplyBatch("res-a", "b-a-blocked", badOps); r.Outcome != provider.ReceiptNotApplied {
		t.Fatalf("expected res-a with bound schema to block, got %+v", r)
	}
	if r := prov.ApplyBatch("res-b", "b-b-applied", badOps); r.Outcome != provider.ReceiptApplied || len(r.Diagnostics) != 0 {
		t.Fatalf("expected res-b with nil schema to apply cleanly, got %+v", r)
	}

	// Clearing schema on res-a disables validation.
	if err := prov.SetSchema("res-a", nil); err != nil {
		t.Fatal(err)
	}
	if prov.Schema("res-a") != nil {
		t.Fatal("expected Schema(res-a) to be nil after clearing")
	}
	if r := prov.ApplyBatch("res-a", "b-a-unvalidated", badOps); r.Outcome != provider.ReceiptApplied || len(r.Diagnostics) != 0 {
		t.Fatalf("expected res-a after clearing schema to apply cleanly, got %+v", r)
	}
}

func TestParseErrorExpansion_ObserveAndApplyBatch(t *testing.T) {
	multiErrSrc := "@lkal \"0.1\"\n# invalid comment one\n# invalid comment two\nkey = bareword\n"
	_, rawErr := lkal.Parse("broken.lkal", []byte(multiErrSrc))
	var errList *lkal.ErrorList
	if !errors.As(rawErr, &errList) || len(errList.Errors) < 2 {
		t.Fatalf("test fixture must produce multi-error *lkal.ErrorList, got %v", rawErr)
	}
	wantCount := len(errList.Errors)

	_, _, prov := setupSchemaProvider(t, multiErrSrc)
	lineColRe := regexp.MustCompile(`at .+:\d+:\d+]`)

	// Observe must return a model.DiagnosticList with one K301 diagnostic per LKAL parse error.
	_, obsErr := prov.Observe("res-config", model.MustParsePath("/key"))
	if obsErr == nil {
		t.Fatal("expected Observe to fail on invalid LKAL file")
	}
	var obsDiags model.DiagnosticList
	if !errors.As(obsErr, &obsDiags) {
		t.Fatalf("expected Observe error to unwrap to model.DiagnosticList, got %T: %v", obsErr, obsErr)
	}
	if len(obsDiags) != wantCount {
		t.Fatalf("expected %d K301 diagnostics from Observe, got %d: %+v", wantCount, len(obsDiags), obsDiags)
	}
	for i, d := range obsDiags {
		if d.Code != model.CodeObservationUnavailable {
			t.Fatalf("obsDiags[%d].Code = %s, want K301", i, d.Code)
		}
		if !lineColRe.MatchString(d.Reason) {
			t.Fatalf("obsDiags[%d].Reason = %q, expected line:col position", i, d.Reason)
		}
	}

	// ApplyBatch and ApplyBatchToBytes must return ReceiptNotApplied with one K301 per LKAL error.
	ops := []plan.EnvironmentOp{{
		Path:     model.MustParsePath("/key"),
		Op:       ownership.PendingOpSet,
		Expected: observation.AbsentObserved(),
		Target:   lkal.String("ok"),
	}}
	for name, r := range map[string]provider.Receipt{
		"ApplyBatch": prov.ApplyBatch("res-config", "b-parse", ops),
		"ApplyBatchToBytes": func() provider.Receipt {
			_, _, rec := provider.ApplyBatchToBytes("broken.lkal", []byte(multiErrSrc), "b-parse", ops)
			return rec
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			if r.Outcome != provider.ReceiptNotApplied {
				t.Fatalf("expected ReceiptNotApplied, got %+v", r)
			}
			if len(r.Diagnostics) != wantCount {
				t.Fatalf("expected %d K301 diagnostics, got %d: %+v", wantCount, len(r.Diagnostics), r.Diagnostics)
			}
			for i, d := range r.Diagnostics {
				if d.Code != model.CodeObservationUnavailable {
					t.Fatalf("diags[%d].Code = %s, want K301", i, d.Code)
				}
				if !lineColRe.MatchString(d.Reason) {
					t.Fatalf("diags[%d].Reason = %q, expected line:col position", i, d.Reason)
				}
			}
		})
	}
}
