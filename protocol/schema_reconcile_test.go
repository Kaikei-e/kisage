package protocol_test

import (
	"bytes"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/observation"
	"github.com/Kaikei-e/kisage/ownership"
	"github.com/Kaikei-e/kisage/plan"
	"github.com/Kaikei-e/kisage/protocol"
	"github.com/Kaikei-e/kisage/provider"
)

const testReconcileVariantSchema = `@lkal "0.1"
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

func mustCompileReconcileSchema(t *testing.T, src string) *schema.Schema {
	t.Helper()
	sc, err := schema.Compile("reconcile.schema.lkal", []byte(src))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}
	return sc
}

func countCodeAtPath(diags []model.Diagnostic, code model.DiagnosticCode, rawPath string) int {
	want := model.MustParsePath(rawPath)
	n := 0
	for _, d := range diags {
		if d.Code == code && d.Path.Equal(want) {
			n++
		}
	}
	return n
}

func assertNoQuarantineOrContractCodes(t *testing.T, diags []model.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Code == model.CodeProviderContractViolation || d.Code == model.CodeResourceQuarantined {
			t.Fatalf("unexpected K501/K503 diagnostic: %+v", d)
		}
	}
}

func TestSchemaReconcile_K104ProviderRollbackWithoutK501OrK503(t *testing.T) {
	sc := mustCompileReconcileSchema(t, testReconcileVariantSchema)
	initial := "@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n  timeout = 30\n}\n"
	targetPath, prov, locks := setupFileProvider(t, initial)
	if err := prov.SetSchema(testResID, sc); err != nil {
		t.Fatal(err)
	}

	pMode := model.MustParsePath("/service/mode")
	pPort := model.MustParsePath("/service/http_port")
	pTimeout := model.MustParsePath("/service/timeout")

	store := ownership.NewStore()
	eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
	ePort, _ := ownership.NewSettledCreated(actorA, lkal.Int(8080), 1)
	store, _ = store.Put(testResID, pMode, eMode)
	store, _ = store.Put(testResID, pPort, ePort)
	repo := protocol.NewMemoryStoreRepository(store, nil)

	// Declaration violates min=1 on http_port while also matching timeout (a MetadataCandidate).
	// Passing Schema: nil in ReconcileRequest lets Stage 1 plan succeed so Stage 3 saves
	// DurableIntent and Stage 4 hits provider pre-rename schema validation.
	decl := mustDecl(t, `
service {
  mode = .http
  http_port = 0
  timeout = 30
}
`)
	res, err := protocol.ExecuteReconcile(protocol.ReconcileRequest{
		StoreID:     testStoreID,
		Resource:    testResID,
		Actor:       actorA,
		Mode:        plan.ModeApply,
		BatchID:     "b-schema-rollback",
		Declaration: decl,
		Scope:       fullScope(t),
		Schema:      nil,
		Provider:    prov,
		StoreRepo:   repo,
		Locks:       locks,
	})
	if err != nil {
		t.Fatal(err)
	}

	if res.Summary.Execution != protocol.SummaryBlocked {
		t.Fatalf("expected SummaryBlocked, got %v", res.Summary.Execution)
	}
	if res.NormalExecution.Status != protocol.NormalBlocked {
		t.Fatalf("expected NormalBlocked, got %v", res.NormalExecution.Status)
	}
	if !res.NormalExecution.IntentSaved {
		t.Fatal("expected DurableIntent to have been saved before provider NotApplied")
	}
	if res.NormalExecution.Receipt == nil || res.NormalExecution.Receipt.Outcome != provider.ReceiptNotApplied {
		t.Fatalf("expected ReceiptNotApplied, got %+v", res.NormalExecution.Receipt)
	}
	if res.NormalExecution.ContractViolation || res.NormalExecution.QuarantinedNow || res.NormalExecution.EnvironmentPossiblyModified {
		t.Fatalf("schema NotApplied must never quarantine or claim environment modification: %+v", res.NormalExecution)
	}
	wantStages := []protocol.StoreCommitStage{protocol.StageIntentSave, protocol.StageRollbackNotApplied}
	if !slices.Equal(repo.SavedStagesHistory, wantStages) {
		t.Fatalf("SavedStagesHistory = %v, want %v", repo.SavedStagesHistory, wantStages)
	}

	// DurableIntent must be rolled back cleanly and MetadataCandidate must not be saved.
	persistedStore, err := repo.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	gotPort, ok := persistedStore.Get(testResID, pPort)
	if !ok || !gotPort.IsSettled() || !model.EqualLeafValues(gotPort.LastApplied, lkal.Int(8080)) {
		t.Fatalf("/service/http_port was not rolled back to PreviousEntry: %+v", gotPort)
	}
	if persistedStore.Has(testResID, pTimeout) {
		t.Fatal("MetadataCandidate /service/timeout must not be committed when provider returns NotApplied")
	}
	qt, err := repo.LoadQuarantine()
	if err != nil {
		t.Fatal(err)
	}
	if qt.IsQuarantined(testResID) {
		t.Fatal("resource must not be quarantined on schema violation")
	}

	assertNoQuarantineOrContractCodes(t, res.NormalExecution.Diagnostics)
	assertNoQuarantineOrContractCodes(t, res.Summary.Diagnostics)
	if countCodeAtPath(res.NormalExecution.Diagnostics, model.CodeSchemaViolation, "/service/http_port") != 1 {
		t.Fatalf("expected K104 at /service/http_port in NormalExecution.Diagnostics, got %+v", res.NormalExecution.Diagnostics)
	}
	if countCodeAtPath(res.Summary.Diagnostics, model.CodeSchemaViolation, "/service/http_port") != 1 {
		t.Fatalf("expected K104 at /service/http_port in Summary.Diagnostics, got %+v", res.Summary.Diagnostics)
	}
	if !regexp.MustCompile(`at .+:\d+:\d+]`).MatchString(res.NormalExecution.Diagnostics[0].Reason) {
		t.Fatalf("expected file:line:col position in provider K104 diagnostic, got %+v", res.NormalExecution.Diagnostics[0])
	}

	afterBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterBytes, []byte(initial)) {
		t.Fatalf("target file bytes changed on K104 rollback:\ngot:\n%s\nwant:\n%s", afterBytes, initial)
	}

	// When Schema is also carried on ReconcileRequest, Stage 1 plan blocks before StageIntentSave.
	repoPlanBlocked := protocol.NewMemoryStoreRepository(store, nil)
	resPlanBlocked, err := protocol.ExecuteReconcile(protocol.ReconcileRequest{
		StoreID:     testStoreID,
		Resource:    testResID,
		Actor:       actorA,
		Mode:        plan.ModeApply,
		BatchID:     "b-plan-blocked",
		Declaration: decl,
		Scope:       fullScope(t),
		Schema:      sc,
		Provider:    prov,
		StoreRepo:   repoPlanBlocked,
		Locks:       locks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resPlanBlocked.Summary.Execution != protocol.SummaryBlocked || resPlanBlocked.NormalExecution.Status != protocol.NormalBlocked {
		t.Fatalf("expected plan-level K104 block, got sum=%v norm=%v", resPlanBlocked.Summary.Execution, resPlanBlocked.NormalExecution.Status)
	}
	if len(repoPlanBlocked.SavedStagesHistory) != 0 {
		t.Fatalf("expected zero store commits on plan-level block, got %v", repoPlanBlocked.SavedStagesHistory)
	}
	assertNoQuarantineOrContractCodes(t, resPlanBlocked.Summary.Diagnostics)
	if countCodeAtPath(resPlanBlocked.Summary.Diagnostics, model.CodeSchemaViolation, "/service/http_port") != 1 {
		t.Fatalf("expected K104 at /service/http_port, got %+v", resPlanBlocked.Summary.Diagnostics)
	}
}

func TestSchemaReconcile_K605SurfacedOnCompletionAndClearedByPrune(t *testing.T) {
	sc := mustCompileReconcileSchema(t, testReconcileVariantSchema)
	initial := "@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n"
	targetPath, prov, locks := setupFileProvider(t, initial)
	if err := prov.SetSchema(testResID, sc); err != nil {
		t.Fatal(err)
	}

	pMode := model.MustParsePath("/service/mode")
	pPort := model.MustParsePath("/service/http_port")
	pAddr := model.MustParsePath("/service/grpc_addr")

	store := ownership.NewStore()
	eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
	ePort, _ := ownership.NewSettledCreated(actorA, lkal.Int(8080), 1)
	store, _ = store.Put(testResID, pMode, eMode)
	store, _ = store.Put(testResID, pPort, ePort)
	repo := protocol.NewMemoryStoreRepository(store, nil)

	decl := mustDecl(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9000"
}
`)

	applyRes, err := protocol.ExecuteReconcile(protocol.ReconcileRequest{
		StoreID:     testStoreID,
		Resource:    testResID,
		Actor:       actorA,
		Mode:        plan.ModeApply,
		BatchID:     "b-variant-apply",
		Declaration: decl,
		Scope:       fullScope(t),
		Schema:      sc,
		Provider:    prov,
		StoreRepo:   repo,
		Locks:       locks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if applyRes.Summary.Execution != protocol.SummaryCompleted || applyRes.NormalExecution.Status != protocol.NormalCompleted {
		t.Fatalf("expected variant switch apply to complete, got sum=%v norm=%v diags=%+v",
			applyRes.Summary.Execution, applyRes.NormalExecution.Status, applyRes.Summary.Diagnostics)
	}
	if applyRes.NormalExecution.Receipt == nil || applyRes.NormalExecution.Receipt.Outcome != provider.ReceiptApplied {
		t.Fatalf("expected ReceiptApplied, got %+v", applyRes.NormalExecution.Receipt)
	}
	if countCodeAtPath(applyRes.NormalExecution.Receipt.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune, "/service/http_port") != 1 {
		t.Fatalf("expected K605 on receipt diagnostics, got %+v", applyRes.NormalExecution.Receipt.Diagnostics)
	}
	if countCodeAtPath(applyRes.NormalExecution.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune, "/service/http_port") != 1 {
		t.Fatalf("expected K605 forwarded into NormalExecution.Diagnostics, got %+v", applyRes.NormalExecution.Diagnostics)
	}
	if countCodeAtPath(applyRes.Summary.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune, "/service/http_port") != 1 {
		t.Fatalf("expected deduplicated K605 in Summary.Diagnostics, got %+v", applyRes.Summary.Diagnostics)
	}
	if countCodeAtPath(applyRes.Summary.Diagnostics, model.CodePruneRequired, "/service/http_port") != 1 {
		t.Fatalf("expected K604 in Summary.Diagnostics, got %+v", applyRes.Summary.Diagnostics)
	}

	// Verify file has new variant fields and still preserves http_port until prune.
	snapAfterApply, err := prov.Observe(testResID, pMode, pAddr, pPort)
	if err != nil {
		t.Fatal(err)
	}
	if !snapAfterApply.Get(pMode).Equal(observation.MustPresentLeaf(lkal.Enum("grpc"))) ||
		!snapAfterApply.Get(pAddr).Equal(observation.MustPresentLeaf(lkal.String("127.0.0.1:9000"))) ||
		!snapAfterApply.Get(pPort).Equal(observation.MustPresentLeaf(lkal.Int(8080))) {
		t.Fatalf("unexpected post-apply snapshot: mode=%v addr=%v port=%v",
			snapAfterApply.Get(pMode), snapAfterApply.Get(pAddr), snapAfterApply.Get(pPort))
	}

	// Follow up with ModePrune: deletes /service/http_port and leaves a schema-valid file.
	pruneRes, err := protocol.ExecuteReconcile(protocol.ReconcileRequest{
		StoreID:     testStoreID,
		Resource:    testResID,
		Actor:       actorA,
		Mode:        plan.ModePrune,
		BatchID:     "b-variant-prune",
		Declaration: decl,
		Scope:       fullScope(t),
		Schema:      sc,
		Provider:    prov,
		StoreRepo:   repo,
		Locks:       locks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pruneRes.Summary.Execution != protocol.SummaryCompleted || pruneRes.Summary.Convergence != plan.ConvergenceConverged {
		t.Fatalf("expected prune to complete and converge, got %+v", pruneRes.Summary)
	}
	if len(pruneRes.NormalExecution.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics after prune completion, got %+v", pruneRes.NormalExecution.Diagnostics)
	}
	finalBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	finalFile, err := lkal.Parse(targetPath, finalBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := sc.Validate(finalFile); err != nil {
		t.Fatalf("final file after apply+prune failed schema validation: %v", err)
	}
}

func TestSchemaReconcile_NilSchemaUnchanged(t *testing.T) {
	initial := "@lkal \"0.1\"\nservice {\n  http_port = 8080\n}\n"
	targetPath, prov, locks := setupFileProvider(t, initial)
	repo := protocol.NewMemoryStoreRepository(ownership.NewStore(), nil)

	// Declaration omits required mode and sets http_port = 0, which would violate
	// testReconcileVariantSchema if a schema were bound.
	decl := mustDecl(t, `
service {
  extra = "allowed-without-schema"
}
`)
	res, err := protocol.ExecuteReconcile(protocol.ReconcileRequest{
		StoreID:     testStoreID,
		Resource:    testResID,
		Actor:       actorA,
		Mode:        plan.ModeApply,
		BatchID:     "b-nil-schema",
		Declaration: decl,
		Scope:       fullScope(t),
		Schema:      nil,
		Provider:    prov,
		StoreRepo:   repo,
		Locks:       locks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Execution != protocol.SummaryCompleted || res.Summary.Convergence != plan.ConvergenceConverged {
		t.Fatalf("expected SummaryCompleted + Converged with nil schema, got %+v", res.Summary)
	}
	if len(res.NormalExecution.Diagnostics) != 0 || len(res.Summary.Diagnostics) != 0 {
		t.Fatalf("expected zero diagnostics with nil schema, got norm=%+v sum=%+v",
			res.NormalExecution.Diagnostics, res.Summary.Diagnostics)
	}
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := lkal.Parse(targetPath, raw)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := f.Get("service/extra"); err != nil || !model.EqualLeafValues(v, lkal.String("allowed-without-schema")) {
		t.Fatalf("expected /service/extra to be written, got %v (err=%v)", v, err)
	}
}

type corruptOnObserveProvider struct {
	provider.Provider
	targetPath string
	corruptAt  int
	corruptSrc []byte
	calls      int
}

func (p *corruptOnObserveProvider) Observe(res ownership.ResourceID, paths ...model.Path) (*observation.Snapshot, error) {
	p.calls++
	if p.calls == p.corruptAt {
		if err := os.WriteFile(p.targetPath, p.corruptSrc, 0o600); err != nil {
			return nil, err
		}
	}
	return p.Provider.Observe(res, paths...)
}

func TestFinalObservationFailure_ExpandsMultiErrorDiagnosticList(t *testing.T) {
	targetPath, prov, locks := setupFileProvider(t, "@lkal \"0.1\"\nx = 1\n")
	e, _ := ownership.NewSettledModified(actorA, lkal.Int(1), 1)
	store, _ := ownership.NewStore().Put(testResID, model.MustParsePath("/x"), e)
	wrapper := &corruptOnObserveProvider{
		Provider:   prov,
		targetPath: targetPath,
		corruptAt:  2,
		corruptSrc: []byte("@lkal \"0.1\"\n\"$bad\" = 1\ndup = 1\ndup = 2\n"),
	}

	res, err := protocol.ExecuteReconcile(protocol.ReconcileRequest{
		StoreID:     testStoreID,
		Resource:    testResID,
		Actor:       actorA,
		Mode:        plan.ModeApply,
		BatchID:     "b-final-obs-multi",
		Declaration: mustDecl(t, "x = 1\n"),
		Scope:       fullScope(t),
		Provider:    wrapper,
		StoreRepo:   protocol.NewMemoryStoreRepository(store, nil),
		Locks:       locks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Convergence != plan.ConvergenceUnknown {
		t.Fatalf("expected ConvergenceUnknown, got %v", res.Summary.Convergence)
	}
	if res.Summary.Counts.ObservationUnavailable != 2 {
		t.Fatalf("expected ObservationUnavailable=2, got %d (diags=%+v)", res.Summary.Counts.ObservationUnavailable, res.Summary.Diagnostics)
	}
	if len(res.Summary.Diagnostics) != 2 {
		t.Fatalf("expected 2 K301 diagnostics, got %d: %+v", len(res.Summary.Diagnostics), res.Summary.Diagnostics)
	}
	wantPrefixes := []string{"[L201", "[L205"}
	for i, prefix := range wantPrefixes {
		d := res.Summary.Diagnostics[i]
		if d.Code != model.CodeObservationUnavailable || !strings.HasPrefix(d.Reason, prefix) {
			t.Fatalf("diag[%d] = %+v, want K301 starting with %q", i, d, prefix)
		}
	}
}

func TestEvaluateEnvironmentBatchStage_PostApplyDirectDiagnosticBeforeList(t *testing.T) {
	p := model.MustParsePath("/app/port")
	batch := protocol.ExecutionBatch{
		BatchID: "b-post-obs",
		EnvironmentOps: []plan.EnvironmentOp{{
			Path:     p,
			Op:       ownership.PendingOpSet,
			Expected: observation.AbsentObserved(),
			Target:   lkal.Int(8080),
		}},
	}
	innerList := model.DiagnosticList{
		{Code: model.CodeObservationUnavailable, Reason: "inner 1"},
		{Code: model.CodeObservationUnavailable, Reason: "inner 2"},
	}
	outerDiag := model.Diagnostic{
		Code:   model.CodeObservationUnavailable,
		Path:   p,
		Reason: "outer direct diagnostic",
		Cause:  innerList,
	}

	baseInput := protocol.EnvironmentStageInput{
		Resource:       testResID,
		Actor:          actorA,
		Batch:          batch,
		Intent:         &protocol.DurableIntent{BatchID: "b-post-obs"},
		PreIntentStore: ownership.NewStore(),
		IntentStore:    ownership.NewStore(),
		IntentCommit:   protocol.CommitResult{Status: protocol.CommitSucceeded},
		Receipt:        provider.Receipt{BatchID: "b-post-obs", Outcome: provider.ReceiptApplied},
	}

	t.Run("direct Diagnostic wrapping DiagnosticList preserves outer Diagnostic", func(t *testing.T) {
		in := baseInput
		in.PostApplyObsErr = outerDiag
		res, err := protocol.EvaluateEnvironmentBatchStage(in)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != protocol.NormalIndeterminate {
			t.Fatalf("expected NormalIndeterminate, got %v", res.Status)
		}
		var k301 []model.Diagnostic
		for _, d := range res.Diagnostics {
			if d.Code == model.CodeObservationUnavailable {
				k301 = append(k301, d)
			}
		}
		if len(k301) != 1 || k301[0].Reason != "outer direct diagnostic" || !k301[0].Path.Equal(p) {
			t.Fatalf("expected single outer K301 Diagnostic, got %+v (all=%+v)", k301, res.Diagnostics)
		}
	})

	t.Run("DiagnosticList expands all entries", func(t *testing.T) {
		in := baseInput
		in.PostApplyObsErr = innerList
		res, err := protocol.EvaluateEnvironmentBatchStage(in)
		if err != nil {
			t.Fatal(err)
		}
		var k301 []model.Diagnostic
		for _, d := range res.Diagnostics {
			if d.Code == model.CodeObservationUnavailable {
				k301 = append(k301, d)
			}
		}
		if len(k301) != 2 || k301[0].Reason != "inner 1" || k301[1].Reason != "inner 2" {
			t.Fatalf("expected both inner K301 diagnostics, got %+v (all=%+v)", k301, res.Diagnostics)
		}
	})
}
