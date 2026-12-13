package plan_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/observation"
	"github.com/Kaikei-e/kisage/ownership"
	"github.com/Kaikei-e/kisage/plan"
)

func mustCompileSchema(t *testing.T, src string) *schema.Schema {
	t.Helper()
	s, err := schema.Compile("test.schema.lkal", []byte(src))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}
	return s
}

func mustObserveLKAL(t *testing.T, src string, queryPaths ...string) *observation.Snapshot {
	t.Helper()
	f, err := lkal.Parse("target.lkal", []byte("@lkal \"0.1\"\n"+src+"\n"))
	if err != nil {
		t.Fatalf("lkal.Parse failed: %v", err)
	}
	qps := make([]model.Path, len(queryPaths))
	for i, raw := range queryPaths {
		qps[i] = model.MustParsePath(raw)
	}
	snap, err := observation.ObserveFile(f, qps...)
	if err != nil {
		t.Fatalf("ObserveFile failed: %v", err)
	}
	return snap
}

func assertPathSliceEqual(t *testing.T, got []model.Path, wantRaw ...string) {
	t.Helper()
	want := make([]model.Path, len(wantRaw))
	for i, raw := range wantRaw {
		want[i] = model.MustParsePath(raw)
	}
	if len(got) != len(want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("paths[%d] = %s, want %s (all got=%v)", i, got[i], want[i], got)
		}
	}
}

func findDiagnosticAtPath(diags []model.Diagnostic, p string, code model.DiagnosticCode) (model.Diagnostic, bool) {
	target := model.MustParsePath(p)
	for _, d := range diags {
		if d.Code == code && d.Path.Equal(target) {
			return d, true
		}
	}
	return model.Diagnostic{}, false
}

const testServiceVariantSchema = `@lkal "0.1"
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
      }
      field "http_tags" {
        type = .list
        items { type = .string }
      }
      field "http_keepalive" {
        type = .bool
        default = true
      }
    }
    variant "grpc" {
      field "grpc_addr" {
        type = .string
        required = true
      }
      field "grpc_retries" {
        type = .int
        default = 3
      }
    }
  }
}
`

const testInactiveRecordVariantSchema = `@lkal "0.1"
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
        field "note" { type = .string, default = "default-note" }
      }
    }
    variant "grpc" {
      field "grpc_addr" { type = .string, required = true }
    }
  }
}
`

func TestSchemaGate_ViolationBlocksApplyWithK104AndPath(t *testing.T) {
	sc := mustCompileSchema(t, `@lkal "0.1"
lkal-schema = "0.3"

root {
  field "app" {
    type = .record
    field "name" { type = .string, required = true }
    field "port" { type = .int, required = true, min = 1, max = 65535 }
  }
}
`)

	t.Run("range_violation_suppresses_all_candidates", func(t *testing.T) {
		decl := mustDecl(t, `
app {
  name = "api"
  port = 0
}
`)
		snap := mustObserveLKAL(t, ``, "/app/name", "/app/port")
		in := plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       ownership.NewStore(),
			Scope:       fullScope(t),
			Schema:      sc,
		}

		res, err := plan.Plan(in, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || res.Execution != plan.ExecBlocked {
			t.Fatalf("expected blocked apply plan, got blocked=%v exec=%v", res.Gate.Blocked, res.Execution)
		}
		if len(res.Gate.Changes) != 0 || len(res.Gate.MetadataCandidates) != 0 || len(res.Gate.OwnershipUpdates) != 0 {
			t.Fatalf("blocked plan must emit no executable changes or updates: %+v", res.Gate)
		}
		if len(res.Gate.Suppressed) != 2 {
			t.Fatalf("expected 2 suppressed candidates, got %d (%+v)", len(res.Gate.Suppressed), res.Gate.Suppressed)
		}
		for _, pr := range res.Gate.PathResults {
			if pr.Decision == plan.DecisionAuthorized {
				t.Fatalf("path %s remained DecisionAuthorized in blocked plan", pr.Path)
			}
		}
		if !hasDiagnosticAtPath(res.Gate.Diagnostics, "/app/port", model.CodeSchemaViolation) {
			t.Fatalf("expected K104 at /app/port in Gate.Diagnostics, got %+v", res.Gate.Diagnostics)
		}
		if !hasDiagnosticAtPath(res.Diagnostics, "/app/port", model.CodeSchemaViolation) {
			t.Fatalf("expected K104 at /app/port in Result.Diagnostics, got %+v", res.Diagnostics)
		}
		if len(res.ToleratedInactivePaths) != 0 {
			t.Fatalf("blocked plan must not expose ToleratedInactivePaths, got %v", res.ToleratedInactivePaths)
		}
		if _, err := res.ApplyToStore(); err == nil {
			t.Fatal("ApplyToStore succeeded on schema-blocked plan")
		}

		preview, err := plan.PlanPreview(in)
		if err != nil {
			t.Fatal(err)
		}
		if preview.DetailedExitCode() != 1 {
			t.Fatalf("DetailedExitCode() = %d, want 1", preview.DetailedExitCode())
		}
	})

	t.Run("missing_required_field_blocks_with_path", func(t *testing.T) {
		decl := mustDecl(t, `
app {
  name = "api"
}
`)
		snap := mustObserveLKAL(t, ``, "/app/name")
		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       ownership.NewStore(),
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || res.Execution != plan.ExecBlocked {
			t.Fatalf("expected blocked plan for missing required field, got %+v", res.Gate)
		}
		if !hasDiagnosticAtPath(res.Diagnostics, "/app/port", model.CodeSchemaViolation) {
			t.Fatalf("expected K104 at /app/port, got %+v", res.Diagnostics)
		}
	})

	t.Run("valid_apply_passes", func(t *testing.T) {
		decl := mustDecl(t, `
app {
  name = "api"
  port = 8080
}
`)
		snap := mustObserveLKAL(t, ``, "/app/name", "/app/port")
		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       ownership.NewStore(),
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if res.Gate.Blocked || res.Execution != plan.ExecPlanned || len(res.Gate.Changes) != 2 {
			t.Fatalf("expected planned apply with 2 changes, got blocked=%v exec=%v changes=%d diags=%+v",
				res.Gate.Blocked, res.Execution, len(res.Gate.Changes), res.Diagnostics)
		}
		if hasDiagnosticCode(res.Diagnostics, model.CodeSchemaViolation) || hasDiagnosticCode(res.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune) {
			t.Fatalf("unexpected schema diagnostics on valid apply: %+v", res.Diagnostics)
		}
	})
}

func TestSchemaGate_DiscriminatorSwitchToleratesSelfOwnedPruneRequiredLeaves(t *testing.T) {
	sc := mustCompileSchema(t, testServiceVariantSchema)

	store := ownership.NewStore()
	eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
	ePort, _ := ownership.NewSettledCreated(actorA, lkal.Int(8080), 1)
	eTags, _ := ownership.NewSettledCreated(actorA, lkal.List{lkal.String("v1")}, 1)
	store = mustPut(t, store, "/service/mode", eMode)
	store = mustPut(t, store, "/service/http_port", ePort)
	store = mustPut(t, store, "/service/http_tags", eTags)

	snap := mustObserveLKAL(t, `
service {
  mode = .http
  http_port = 8080
  http_tags = ["v1"]
}
`, "/service/mode", "/service/http_port", "/service/http_tags", "/service/grpc_addr")

	decl := mustDecl(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
}
`)

	res, err := plan.Plan(plan.Input{
		Resource:    testResID,
		Actor:       actorA,
		Declaration: decl,
		Snapshot:    snap,
		Store:       store,
		Scope:       fullScope(t),
		Schema:      sc,
	}, plan.ModeApply)
	if err != nil {
		t.Fatal(err)
	}
	if res.Gate.Blocked || res.Execution != plan.ExecPlanned {
		t.Fatalf("expected apply to succeed with tolerated inactive leaves, got blocked=%v exec=%v diags=%+v",
			res.Gate.Blocked, res.Execution, res.Diagnostics)
	}
	if len(res.Gate.Changes) != 2 {
		t.Fatalf("expected 2 Set changes, got %d: %+v", len(res.Gate.Changes), res.Gate.Changes)
	}
	assertPathSliceEqual(t, res.ToleratedInactivePaths, "/service/http_port", "/service/http_tags")

	for _, p := range []string{"/service/http_port", "/service/http_tags"} {
		d, ok := findDiagnosticAtPath(res.Diagnostics, p, model.CodeSchemaInactiveVariantPendingPrune)
		if !ok {
			t.Fatalf("missing K605 diagnostic at %s in %+v", p, res.Diagnostics)
		}
		if d.NextAction != plan.NextActionPrune {
			t.Fatalf("K605 at %s NextAction = %q, want %q", p, d.NextAction, plan.NextActionPrune)
		}
		if !hasDiagnosticAtPath(res.Gate.Diagnostics, p, model.CodeSchemaInactiveVariantPendingPrune) {
			t.Fatalf("missing K605 diagnostic at %s in Gate.Diagnostics", p)
		}
	}

	// Follow-up Prune after Apply deletes the tolerated leaves and produces a schema-valid document.
	storeAfterApply, err := res.ApplyToStore()
	if err != nil {
		t.Fatal(err)
	}
	snapAfterApply := mustObserveLKAL(t, `
service {
  mode = .grpc
  http_port = 8080
  http_tags = ["v1"]
  grpc_addr = "127.0.0.1:9090"
}
`, "/service/mode", "/service/http_port", "/service/http_tags", "/service/grpc_addr")

	pruneRes, err := plan.Plan(plan.Input{
		Resource:    testResID,
		Actor:       actorA,
		Declaration: decl,
		Snapshot:    snapAfterApply,
		Store:       storeAfterApply,
		Scope:       fullScope(t),
		Schema:      sc,
	}, plan.ModePrune)
	if err != nil {
		t.Fatal(err)
	}
	if pruneRes.Gate.Blocked || len(pruneRes.Gate.Changes) != 2 {
		t.Fatalf("expected prune to delete 2 retired inactive leaves cleanly, got blocked=%v changes=%d diags=%+v",
			pruneRes.Gate.Blocked, len(pruneRes.Gate.Changes), pruneRes.Diagnostics)
	}
	if len(pruneRes.ToleratedInactivePaths) != 0 {
		t.Fatalf("ModePrune must not populate ToleratedInactivePaths, got %v", pruneRes.ToleratedInactivePaths)
	}
}

func TestSchemaGate_DiscriminatorSwitchBlocksUntoleratedInactiveFields(t *testing.T) {
	sc := mustCompileSchema(t, testServiceVariantSchema)
	decl := mustDecl(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
}
`)

	t.Run("unowned_inactive_leaf_blocks_K104", func(t *testing.T) {
		store := ownership.NewStore()
		eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
		store = mustPut(t, store, "/service/mode", eMode)
		// /service/http_port is present in target but unowned.
		snap := mustObserveLKAL(t, `
service {
  mode = .http
  http_port = 8080
}
`, "/service/mode", "/service/http_port", "/service/grpc_addr")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || res.Execution != plan.ExecBlocked {
			t.Fatalf("expected unowned inactive leaf to block apply, got %+v", res.Gate)
		}
		if !hasDiagnosticAtPath(res.Diagnostics, "/service/http_port", model.CodeSchemaViolation) {
			t.Fatalf("expected K104 at /service/http_port, got %+v", res.Diagnostics)
		}
		if hasDiagnosticCode(res.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune) || len(res.ToleratedInactivePaths) != 0 {
			t.Fatalf("unowned inactive leaf must not emit K605 or ToleratedInactivePaths: %+v / %v", res.Diagnostics, res.ToleratedInactivePaths)
		}
	})

	t.Run("retired_modified_inactive_leaf_blocks_K104", func(t *testing.T) {
		store := ownership.NewStore()
		eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
		ePortMod, _ := ownership.NewSettledModified(actorA, lkal.Int(8080), 1)
		store = mustPut(t, store, "/service/mode", eMode)
		store = mustPut(t, store, "/service/http_port", ePortMod)

		snap := mustObserveLKAL(t, `
service {
  mode = .http
  http_port = 8080
}
`, "/service/mode", "/service/http_port", "/service/grpc_addr")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || !hasDiagnosticAtPath(res.Diagnostics, "/service/http_port", model.CodeSchemaViolation) {
			t.Fatalf("expected retired Modified inactive leaf to block with K104, got blocked=%v diags=%+v", res.Gate.Blocked, res.Diagnostics)
		}
	})

	t.Run("drifted_created_inactive_leaf_blocks_K104", func(t *testing.T) {
		store := ownership.NewStore()
		eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
		ePortCre, _ := ownership.NewSettledCreated(actorA, lkal.Int(8080), 1)
		store = mustPut(t, store, "/service/mode", eMode)
		store = mustPut(t, store, "/service/http_port", ePortCre)

		// Observed http_port drifted to 9999 so it is StateRetiredCreatedAnomaly, not K604 prune-required.
		snap := mustObserveLKAL(t, `
service {
  mode = .http
  http_port = 9999
}
`, "/service/mode", "/service/http_port", "/service/grpc_addr")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || !hasDiagnosticAtPath(res.Diagnostics, "/service/http_port", model.CodeSchemaViolation) {
			t.Fatalf("expected drifted retired Created inactive leaf to block with K104, got blocked=%v diags=%+v", res.Gate.Blocked, res.Diagnostics)
		}
	})

	t.Run("inactive_variant_record_blocks_K104", func(t *testing.T) {
		recSchema := mustCompileSchema(t, testInactiveRecordVariantSchema)
		store := ownership.NewStore()
		eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
		ePort, _ := ownership.NewSettledCreated(actorA, lkal.Int(8080), 1)
		store = mustPut(t, store, "/service/mode", eMode)
		store = mustPut(t, store, "/service/http_cfg/port", ePort)

		snap := mustObserveLKAL(t, `
service {
  mode = .http
  http_cfg {
    port = 8080
  }
}
`, "/service/mode", "/service/http_cfg/port", "/service/grpc_addr")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      recSchema,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || res.Execution != plan.ExecBlocked {
			t.Fatalf("expected inactive variant record to block apply, got blocked=%v exec=%v", res.Gate.Blocked, res.Execution)
		}
		if !hasDiagnosticAtPath(res.Diagnostics, "/service/http_cfg", model.CodeSchemaViolation) {
			t.Fatalf("expected K104 at /service/http_cfg, got %+v", res.Diagnostics)
		}
		if len(res.ToleratedInactivePaths) != 0 || hasDiagnosticCode(res.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune) {
			t.Fatalf("inactive record must never be tolerated: %v / %+v", res.ToleratedInactivePaths, res.Diagnostics)
		}

		// Even if a caller passes the inactive record path directly to ToleratedInactiveLeaves,
		// non-leaf nodes must be filtered out.
		rec, ok := observation.ReconstructRecord(snap)
		if !ok {
			t.Fatal("ReconstructRecord failed")
		}
		predicted, err := plan.ApplyChangesToRecord(rec, []plan.EnvironmentOp{
			{Path: model.MustParsePath("/service/mode"), Op: ownership.PendingOpSet, Target: lkal.Enum("grpc")},
			{Path: model.MustParsePath("/service/grpc_addr"), Op: ownership.PendingOpSet, Target: lkal.String("127.0.0.1:9090")},
		})
		if err != nil {
			t.Fatal(err)
		}
		tol, err := plan.ToleratedInactiveLeaves(recSchema, predicted, []model.Path{model.MustParsePath("/service/http_cfg")})
		if err != nil {
			t.Fatal(err)
		}
		if len(tol) != 0 {
			t.Fatalf("ToleratedInactiveLeaves tolerated a record key: %v", tol)
		}
	})
}

func TestSchemaGate_ModePruneEmptiedRecordWithRequiredFields(t *testing.T) {
	sc := mustCompileSchema(t, `@lkal "0.1"
lkal-schema = "0.3"

root {
  field "service" {
    type = .record
    field "tls" {
      type = .record
      field "cert" { type = .string, required = true }
      field "key" { type = .string, required = true }
    }
    field "other" {
      type = .record
      field "req" { type = .string, required = true }
      field "keep" { type = .string }
    }
  }
  field "endpoints" {
    type = .map
    min-entries = 1
    value { type = .string }
  }
}
`)

	t.Run("emptied_record_sets_trusted_maintenance_guidance", func(t *testing.T) {
		store := ownership.NewStore()
		eCert, _ := ownership.NewSettledCreated(actorA, lkal.String("/a.pem"), 1)
		eKey, _ := ownership.NewSettledCreated(actorA, lkal.String("/a.key"), 1)
		store = mustPut(t, store, "/service/tls/cert", eCert)
		store = mustPut(t, store, "/service/tls/key", eKey)

		snap := mustObserveLKAL(t, `
service {
  tls {
    cert = "/a.pem"
    key = "/a.key"
  }
}
`, "/service/tls/cert", "/service/tls/key")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: mustDecl(t, ""),
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModePrune)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked || res.Execution != plan.ExecBlocked {
			t.Fatalf("expected prune emptying required record to be blocked, got %+v", res.Gate)
		}
		if len(res.Gate.Changes) != 0 || len(res.Gate.Suppressed) != 2 {
			t.Fatalf("expected 0 changes and 2 suppressed ops, got %+v", res.Gate)
		}
		for _, p := range []string{"/service/tls/cert", "/service/tls/key"} {
			d, ok := findDiagnosticAtPath(res.Diagnostics, p, model.CodeSchemaViolation)
			if !ok {
				t.Fatalf("missing K104 at %s in %+v", p, res.Diagnostics)
			}
			if d.NextAction != plan.NextActionSchemaEmptiedRecord {
				t.Fatalf("NextAction at %s = %q, want %q", p, d.NextAction, plan.NextActionSchemaEmptiedRecord)
			}
			if !strings.Contains(d.NextAction, "emptied") || !strings.Contains(d.NextAction, "trusted maintenance") {
				t.Fatalf("unexpected emptied-record guidance: %q", d.NextAction)
			}
		}
	})

	t.Run("non_emptied_record_keeps_standard_hint", func(t *testing.T) {
		store := ownership.NewStore()
		eReq, _ := ownership.NewSettledCreated(actorA, lkal.String("v"), 1)
		store = mustPut(t, store, "/service/other/req", eReq)

		snap := mustObserveLKAL(t, `
service {
  other {
    req = "v"
    keep = "stay"
  }
}
`, "/service/other/req")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: mustDecl(t, ""),
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModePrune)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked {
			t.Fatalf("expected prune deleting required field to block")
		}
		d, ok := findDiagnosticAtPath(res.Diagnostics, "/service/other/req", model.CodeSchemaViolation)
		if !ok {
			t.Fatalf("missing K104 at /service/other/req: %+v", res.Diagnostics)
		}
		if d.NextAction == plan.NextActionSchemaEmptiedRecord {
			t.Fatalf("non-emptied record must not receive emptied-record guidance: %q", d.NextAction)
		}
	})

	t.Run("emptied_map_min_entries_sets_trusted_maintenance_guidance", func(t *testing.T) {
		store := ownership.NewStore()
		eEp, _ := ownership.NewSettledCreated(actorA, lkal.String("https://a.example"), 1)
		store = mustPut(t, store, "/endpoints/primary", eEp)

		snap := mustObserveLKAL(t, `
endpoints {
  primary = "https://a.example"
}
`, "/endpoints/primary")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: mustDecl(t, ""),
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModePrune)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Gate.Blocked {
			t.Fatalf("expected prune emptying min-entries map to block")
		}
		d, ok := findDiagnosticAtPath(res.Diagnostics, "/endpoints", model.CodeSchemaViolation)
		if !ok {
			t.Fatalf("missing K104 at /endpoints: %+v", res.Diagnostics)
		}
		if d.NextAction != plan.NextActionSchemaEmptiedRecord {
			t.Fatalf("NextAction at /endpoints = %q, want %q", d.NextAction, plan.NextActionSchemaEmptiedRecord)
		}
	})
}

func TestSchemaGate_ModePruneDoesNotTolerateRemainingInactiveLeaf(t *testing.T) {
	sc := mustCompileSchema(t, testServiceVariantSchema)

	store := ownership.NewStore()
	eKeep, _ := ownership.NewSettledCreated(actorA, lkal.Int(10), 1)
	store = mustPut(t, store, "/service/timeout", eKeep)

	// Target already has an unowned inactive http_port while mode = .grpc; pruning timeout must not tolerate http_port.
	snap := mustObserveLKAL(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
  timeout = 10
  http_port = 8080
}
`, "/service/timeout")

	res, err := plan.Plan(plan.Input{
		Resource:    testResID,
		Actor:       actorA,
		Declaration: mustDecl(t, ""),
		Snapshot:    snap,
		Store:       store,
		Scope:       fullScope(t),
		Schema:      sc,
	}, plan.ModePrune)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Gate.Blocked || !hasDiagnosticAtPath(res.Diagnostics, "/service/http_port", model.CodeSchemaViolation) {
		t.Fatalf("expected ModePrune to block with K104 on remaining inactive leaf, got blocked=%v diags=%+v",
			res.Gate.Blocked, res.Diagnostics)
	}
}

func TestSchemaGate_SchemaNilIdenticalBehavior(t *testing.T) {
	decl := mustDecl(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
  timeout = 0
}
`)
	store := ownership.NewStore()
	eMode, _ := ownership.NewSettledCreated(actorA, lkal.Enum("http"), 1)
	ePort, _ := ownership.NewSettledCreated(actorA, lkal.Int(8080), 1)
	store = mustPut(t, store, "/service/mode", eMode)
	store = mustPut(t, store, "/service/http_port", ePort)

	snap := mustObserveLKAL(t, `
service {
  mode = .http
  http_port = 8080
}
`, "/service/mode", "/service/http_port", "/service/grpc_addr", "/service/timeout", "/service/grpc_retries")

	inBase := plan.Input{
		Resource:    testResID,
		Actor:       actorA,
		Declaration: decl,
		Snapshot:    snap,
		Store:       store,
		Scope:       fullScope(t),
	}
	inExplicitNil := inBase
	inExplicitNil.Schema = nil

	for _, mode := range []plan.Mode{plan.ModeApply, plan.ModePrune} {
		r1, err := plan.Plan(inBase, mode)
		if err != nil {
			t.Fatal(err)
		}
		r2, err := plan.Plan(inExplicitNil, mode)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r1, r2) {
			t.Fatalf("mode %v: Schema=nil output differs from zero-value Input", mode)
		}
		if r1.Gate.Blocked || len(r1.ToleratedInactivePaths) != 0 {
			t.Fatalf("mode %v: Schema=nil unexpectedly blocked or tolerated: blocked=%v tol=%v",
				mode, r1.Gate.Blocked, r1.ToleratedInactivePaths)
		}
		if hasDiagnosticCode(r1.Diagnostics, model.CodeSchemaViolation) || hasDiagnosticCode(r1.Diagnostics, model.CodeSchemaInactiveVariantPendingPrune) {
			t.Fatalf("mode %v: Schema=nil emitted schema diagnostics: %+v", mode, r1.Diagnostics)
		}
	}

	p1, err := plan.PlanPreview(inBase)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := plan.PlanPreview(inExplicitNil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p1, p2) {
		t.Fatal("PlanPreview with Schema=nil differs from baseline")
	}

	e1, err := plan.ExplainPath(inBase, model.MustParsePath("/service/grpc_retries"))
	if err != nil {
		t.Fatal(err)
	}
	e2, err := plan.ExplainPath(inExplicitNil, model.MustParsePath("/service/grpc_retries"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e1, e2) || e1.InactiveVariant || e1.SchemaDefault != nil {
		t.Fatalf("ExplainPath with Schema=nil unexpectedly populated schema fields: %+v", e1)
	}
}

func TestSchemaGate_NoChangeAndMetadataOnlySkipValidation(t *testing.T) {
	sc := mustCompileSchema(t, `@lkal "0.1"
lkal-schema = "0.3"

root {
  field "app" {
    type = .record
    field "name" { type = .string, required = true }
    field "port" { type = .int, required = true, min = 1 }
  }
}
`)

	t.Run("converged_no_change_with_preexisting_violation_not_blocked", func(t *testing.T) {
		// Pre-existing violation: port = 0 (< 1) and required name is missing.
		decl := mustDecl(t, `
app {
  port = 0
}
`)
		store := ownership.NewStore()
		ePort, _ := ownership.NewSettledCreated(actorA, lkal.Int(0), 1)
		store = mustPut(t, store, "/app/port", ePort)

		snap := mustObserveLKAL(t, `
app {
  port = 0
}
`, "/app/port")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       store,
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if res.Gate.Blocked || res.Execution != plan.ExecNoOp || res.Convergence != plan.ConvergenceConverged {
			t.Fatalf("expected fixed point NoOp despite pre-existing violation, got blocked=%v exec=%v conv=%v diags=%+v",
				res.Gate.Blocked, res.Execution, res.Convergence, res.Diagnostics)
		}
		if hasDiagnosticCode(res.Diagnostics, model.CodeSchemaViolation) {
			t.Fatalf("no-change plan must not emit K104: %+v", res.Diagnostics)
		}
	})

	t.Run("metadata_only_adopt_with_preexisting_violation_not_blocked", func(t *testing.T) {
		decl := mustDecl(t, `
app {
  port = 0
}
`)
		snap := mustObserveLKAL(t, `
app {
  port = 0
}
`, "/app/port")

		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       ownership.NewStore(),
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if res.Gate.Blocked || len(res.Gate.Changes) != 0 || len(res.Gate.MetadataCandidates) != 1 {
			t.Fatalf("expected metadata-only plan to succeed without schema block, got %+v", res.Gate)
		}
		if hasDiagnosticCode(res.Diagnostics, model.CodeSchemaViolation) {
			t.Fatalf("metadata-only plan must not emit K104: %+v", res.Diagnostics)
		}
	})

	t.Run("partial_snapshot_skips_schema_gate", func(t *testing.T) {
		decl := mustDecl(t, `
app {
  port = 0
}
`)
		// mustSnap constructs a non-whole-file snapshot so ReconstructRecord returns ok=false.
		snap := mustSnap(t, map[string]observation.Observed{
			"/app":      observation.PresentRecord(),
			"/app/port": observation.AbsentObserved(),
		})
		res, err := plan.Plan(plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snap,
			Store:       ownership.NewStore(),
			Scope:       fullScope(t),
			Schema:      sc,
		}, plan.ModeApply)
		if err != nil {
			t.Fatal(err)
		}
		if res.Gate.Blocked || len(res.Gate.Changes) != 1 {
			t.Fatalf("expected partial snapshot to skip planner schema gate, got blocked=%v changes=%d diags=%+v",
				res.Gate.Blocked, len(res.Gate.Changes), res.Diagnostics)
		}
	})
}

func TestSchemaGate_ValidatePredictedOver20ToleratedErrorsDoesNotMaskUntolerated(t *testing.T) {
	var b strings.Builder
	b.WriteString("@lkal \"0.1\"\nlkal-schema = \"0.3\"\nroot {\n  field \"svc\" {\n    type = .record\n    discriminator = \"mode\"\n    field \"mode\" { type = .enum, required = true, values = [.old, .new] }\n    variant \"old\" {\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&b, "      field \"a%02d\" { type = .int }\n", i)
	}
	b.WriteString("    }\n    variant \"new\" {\n      field \"z_port\" { type = .int, required = true, min = 1 }\n    }\n  }\n}\n")
	sc := mustCompileSchema(t, b.String())

	fields := make([]lkal.Field, 0, 27)
	fields = append(fields, lkal.Field{Key: "mode", Value: lkal.Enum("new")})
	tolerated := make([]model.Path, 0, 25)
	for i := 1; i <= 25; i++ {
		name := fmt.Sprintf("a%02d", i)
		fields = append(fields, lkal.Field{Key: name, Value: lkal.Int(i)})
		tolerated = append(tolerated, model.MustParsePath("/svc/"+name))
	}
	fields = append(fields, lkal.Field{Key: "z_port", Value: lkal.Int(0)})
	predicted := lkal.Record{
		Fields: []lkal.Field{{
			Key:   "svc",
			Value: lkal.Record{Fields: fields},
		}},
	}

	beforeCount := len(predicted.Fields[0].Value.(lkal.Record).Fields)
	diags := plan.ValidatePredicted(sc, predicted, tolerated)
	if len(diags) != 1 {
		t.Fatalf("expected exactly 1 untolerated diagnostic (z_port), got %d: %+v", len(diags), diags)
	}
	if diags[0].Code != model.CodeSchemaViolation || !diags[0].Path.Equal(model.MustParsePath("/svc/z_port")) {
		t.Fatalf("unexpected diagnostic: %+v", diags[0])
	}
	// Ensure predicted was not mutated.
	afterCount := len(predicted.Fields[0].Value.(lkal.Record).Fields)
	if afterCount != beforeCount {
		t.Fatalf("ValidatePredicted mutated predicted record: fields %d -> %d", beforeCount, afterCount)
	}
}

func TestSchemaGate_ApplyChangesToRecordPreservesEmptiedAncestors(t *testing.T) {
	base := lkal.Record{
		Fields: []lkal.Field{
			{
				Key: "a",
				Value: lkal.Record{
					Fields: []lkal.Field{
						{
							Key: "b",
							Value: lkal.Record{
								Fields: []lkal.Field{
									{Key: "leaf", Value: lkal.Int(1)},
								},
							},
						},
					},
				},
			},
			{Key: "tags", Value: lkal.List{lkal.String("keep")}},
		},
	}

	changes := []plan.EnvironmentOp{
		{Path: model.MustParsePath("/a/b/leaf"), Op: ownership.PendingOpDelete},
		{Path: model.MustParsePath("/c/d/new_leaf"), Op: ownership.PendingOpSet, Target: lkal.String("created")},
		{Path: model.MustParsePath("/tags"), Op: ownership.PendingOpSet, Target: lkal.List{lkal.String("updated")}},
	}

	got, err := plan.ApplyChangesToRecord(base, changes)
	if err != nil {
		t.Fatal(err)
	}

	// Emptied ancestor /a/b must be preserved as an empty lkal.Record{}.
	aRec := got.Fields[0].Value.(lkal.Record)
	if len(aRec.Fields) != 1 || aRec.Fields[0].Key != "b" {
		t.Fatalf("expected /a/b to remain after deleting its last leaf, got %#v", aRec)
	}
	bRec, ok := aRec.Fields[0].Value.(lkal.Record)
	if !ok || len(bRec.Fields) != 0 {
		t.Fatalf("expected /a/b to be an empty Record, got %#v", aRec.Fields[0].Value)
	}

	// Intermediate records /c and /c/d must be created on Set.
	if len(got.Fields) != 3 || got.Fields[2].Key != "c" {
		t.Fatalf("expected /c to be created, got %#v", got.Fields)
	}
	cRec := got.Fields[2].Value.(lkal.Record)
	dRec := cRec.Fields[0].Value.(lkal.Record)
	if dRec.Fields[0].Key != "new_leaf" || !lkal.Equal(dRec.Fields[0].Value, lkal.String("created")) {
		t.Fatalf("unexpected /c/d/new_leaf: %#v", dRec)
	}

	// Base must remain completely unmutated.
	origB := base.Fields[0].Value.(lkal.Record).Fields[0].Value.(lkal.Record)
	if len(origB.Fields) != 1 || !lkal.Equal(origB.Fields[0].Value, lkal.Int(1)) {
		t.Fatalf("base record was mutated: %#v", base)
	}
	origTags := base.Fields[1].Value.(lkal.List)
	if !slices.Equal(origTags, lkal.List{lkal.String("keep")}) {
		t.Fatalf("base list was mutated: %#v", origTags)
	}
}

func TestSchemaGate_ExplainInactiveVariantAndSchemaDefault(t *testing.T) {
	sc := mustCompileSchema(t, testServiceVariantSchema)
	recSchema := mustCompileSchema(t, testInactiveRecordVariantSchema)

	decl := mustDecl(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
}
`)

	snap := mustObserveLKAL(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
  http_port = 8080
}
`, "/service/mode", "/service/grpc_addr", "/service/http_port",
		"/service/timeout", "/service/grpc_retries", "/service/http_keepalive")
	snapBefore := snap.Clone()

	in := plan.Input{
		Resource:    testResID,
		Actor:       actorA,
		Declaration: decl,
		Snapshot:    snap,
		Store:       ownership.NewStore(),
		Scope:       fullScope(t),
		Schema:      sc,
	}

	t.Run("present_inactive_leaf", func(t *testing.T) {
		ex, err := plan.ExplainPath(in, model.MustParsePath("/service/http_port"))
		if err != nil {
			t.Fatal(err)
		}
		if !ex.InactiveVariant {
			t.Fatal("expected InactiveVariant=true for present inactive leaf /service/http_port")
		}
		if ex.SchemaDefault != nil {
			t.Fatalf("expected SchemaDefault=nil for present leaf, got %#v", ex.SchemaDefault)
		}
	})

	t.Run("present_active_leaf_has_no_default_and_not_inactive", func(t *testing.T) {
		ex, err := plan.ExplainPath(in, model.MustParsePath("/service/grpc_addr"))
		if err != nil {
			t.Fatal(err)
		}
		if ex.InactiveVariant || ex.SchemaDefault != nil {
			t.Fatalf("expected InactiveVariant=false, SchemaDefault=nil, got %v, %#v", ex.InactiveVariant, ex.SchemaDefault)
		}
	})

	t.Run("absent_base_field_with_default", func(t *testing.T) {
		ex, err := plan.ExplainPath(in, model.MustParsePath("/service/timeout"))
		if err != nil {
			t.Fatal(err)
		}
		if ex.InactiveVariant {
			t.Fatal("expected InactiveVariant=false for /service/timeout")
		}
		if ex.SchemaDefault == nil || !lkal.Equal(ex.SchemaDefault, lkal.Int(30)) {
			t.Fatalf("SchemaDefault = %#v, want Int(30)", ex.SchemaDefault)
		}
	})

	t.Run("absent_active_variant_field_with_default", func(t *testing.T) {
		ex, err := plan.ExplainPath(in, model.MustParsePath("/service/grpc_retries"))
		if err != nil {
			t.Fatal(err)
		}
		if ex.InactiveVariant {
			t.Fatal("expected InactiveVariant=false for /service/grpc_retries")
		}
		if ex.SchemaDefault == nil || !lkal.Equal(ex.SchemaDefault, lkal.Int(3)) {
			t.Fatalf("SchemaDefault = %#v, want Int(3)", ex.SchemaDefault)
		}
	})

	t.Run("absent_inactive_variant_field_has_no_default", func(t *testing.T) {
		ex, err := plan.ExplainPath(in, model.MustParsePath("/service/http_keepalive"))
		if err != nil {
			t.Fatal(err)
		}
		if ex.InactiveVariant {
			t.Fatal("expected InactiveVariant=false for absent /service/http_keepalive")
		}
		if ex.SchemaDefault != nil {
			t.Fatalf("expected SchemaDefault=nil for non-selected variant default, got %#v", ex.SchemaDefault)
		}
	})

	t.Run("present_field_with_schema_default_returns_nil_default", func(t *testing.T) {
		snapWithTimeout := mustObserveLKAL(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
  timeout = 60
}
`, "/service/timeout")
		inWithTimeout := in
		inWithTimeout.Snapshot = snapWithTimeout

		ex, err := plan.ExplainPath(inWithTimeout, model.MustParsePath("/service/timeout"))
		if err != nil {
			t.Fatal(err)
		}
		if ex.SchemaDefault != nil {
			t.Fatalf("expected SchemaDefault=nil when observed value is Present, got %#v", ex.SchemaDefault)
		}
	})

	t.Run("leaf_under_inactive_variant_record", func(t *testing.T) {
		snapRec := mustObserveLKAL(t, `
service {
  mode = .grpc
  grpc_addr = "127.0.0.1:9090"
  http_cfg {
    port = 8080
  }
}
`, "/service/http_cfg/port", "/service/http_cfg/note")
		inRec := plan.Input{
			Resource:    testResID,
			Actor:       actorA,
			Declaration: decl,
			Snapshot:    snapRec,
			Store:       ownership.NewStore(),
			Scope:       fullScope(t),
			Schema:      recSchema,
		}

		exPort, err := plan.ExplainPath(inRec, model.MustParsePath("/service/http_cfg/port"))
		if err != nil {
			t.Fatal(err)
		}
		if !exPort.InactiveVariant || exPort.SchemaDefault != nil {
			t.Fatalf("expected InactiveVariant=true, SchemaDefault=nil for /service/http_cfg/port, got %v, %#v",
				exPort.InactiveVariant, exPort.SchemaDefault)
		}

		exNote, err := plan.ExplainPath(inRec, model.MustParsePath("/service/http_cfg/note"))
		if err != nil {
			t.Fatal(err)
		}
		if !exNote.InactiveVariant || exNote.SchemaDefault != nil {
			t.Fatalf("expected InactiveVariant=true, SchemaDefault=nil for /service/http_cfg/note, got %v, %#v",
				exNote.InactiveVariant, exNote.SchemaDefault)
		}
	})

	// Complete is read-only and must never mutate the input snapshot.
	if !reflect.DeepEqual(snap, snapBefore) {
		t.Fatal("ExplainPath mutated input Snapshot")
	}
}
