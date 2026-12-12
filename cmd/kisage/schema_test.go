package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kaikei-e/kisage/cli"
	"github.com/Kaikei-e/kisage/host"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/provider"
)

const cmdTestVariantSchema = `@lkal "0.1"
lkal-schema = "0.3"
id = "kisage/cmd/service"
version = "1.0.0"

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

func schemaFixture(t *testing.T, schemaContent string) (host.Config, string, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, "store")
	locks := filepath.Join(dir, "locks")
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.lkal")
	decl := filepath.Join(dir, "desired.lkal")
	schemaFile := filepath.Join(dir, "service.schema.lkal")
	writeFile(t, target, []byte("@lkal \"0.1\"\n"))
	writeFile(t, decl, []byte("@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 8080\n}\n"))
	writeFile(t, schemaFile, []byte(schemaContent))

	physical, err := provider.InspectPhysicalIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	cfg := host.Config{
		Version:        1,
		Actor:          "host-actor",
		StoreID:        "store",
		StoreDirectory: store,
		LockDirectory:  locks,
		Resources: []host.ResourceConfig{{
			ID:              "service-cfg",
			ManagementRoot:  dir,
			TargetPath:      target,
			DeviceID:        physical.DeviceID,
			DeclarationFile: decl,
			SchemaFile:      schemaFile,
			Scope: []host.RuleConfig{{
				Path:        "/",
				Match:       "root",
				Permissions: []string{"Set", "Delete", "Own", "Resolve"},
			}},
		}},
	}
	cfgPath := filepath.Join(dir, "host.json")
	writeConfig(t, cfgPath, cfg)
	return cfg, cfgPath, target, decl, schemaFile
}

func TestCommandSchemaFileEndToEndLifecycle(t *testing.T) {
	_, cfgPath, target, decl, _ := schemaFixture(t, cmdTestVariantSchema)

	var out, stderr bytes.Buffer
	if code := run([]string{"init-store"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeOK {
		t.Fatalf("init-store failed: code=%d err=%s", code, stderr.String())
	}

	// CLI must reject any --schema-file flag as an unknown usage flag (exit 64).
	out.Reset()
	stderr.Reset()
	if code := run([]string{"plan", decl, "--schema-file", "/tmp/evil.schema.lkal"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeUsage {
		t.Fatalf("expected exit 64 for --schema-file flag, got %d (out=%s err=%s)", code, out.String(), stderr.String())
	}

	// Initial apply establishes Created ownership on /service/mode and /service/http_port.
	out.Reset()
	stderr.Reset()
	if code := run([]string{"apply", decl, "-json"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeOK {
		t.Fatalf("initial apply failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	var initDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &initDoc); err != nil {
		t.Fatal(err)
	}
	if initDoc.Schema == nil || initDoc.Schema.ID != "kisage/cmd/service" || initDoc.Schema.Version != "1.0.0" {
		t.Fatalf("unexpected schema on initial apply: %+v", initDoc.Schema)
	}
	if initDoc.Summary.Convergence != "Converged" {
		t.Fatalf("expected Converged, got %+v", initDoc.Summary)
	}

	// Violating declaration -> plan blocked with K104 (exit 1), target unchanged.
	beforeViolation, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, decl, []byte("@lkal \"0.1\"\nservice {\n  mode = .http\n  http_port = 0\n}\n"))
	out.Reset()
	stderr.Reset()
	if code := run([]string{"plan", decl, "-json"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeError {
		t.Fatalf("expected plan exit 1 on K104, got %d (out=%s err=%s)", code, out.String(), stderr.String())
	}
	var blockedPlan cli.PlanDocument
	if err := json.Unmarshal(out.Bytes(), &blockedPlan); err != nil {
		t.Fatal(err)
	}
	if blockedPlan.Summary.Execution != "Blocked" || len(blockedPlan.Plans.Apply.Summary.Diagnostics) == 0 || blockedPlan.Plans.Apply.Summary.Diagnostics[0].Code != string(model.CodeSchemaViolation) {
		t.Fatalf("expected K104 block in plan, got %+v", blockedPlan)
	}
	afterViolation, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(beforeViolation, afterViolation) {
		t.Fatalf("plan modified target file")
	}

	// Discriminator switch: apply succeeds with K605 + inactiveVariantFields, then prune clears it.
	writeFile(t, decl, []byte("@lkal \"0.1\"\nservice {\n  mode = .grpc\n  grpc_addr = \"127.0.0.1:9000\"\n}\n"))
	out.Reset()
	stderr.Reset()
	if code := run([]string{"apply", decl, "-json"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeOK {
		t.Fatalf("discriminator switch apply failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	var switchDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &switchDoc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(switchDoc.NormalExecution.InactiveVariantFields, []string{"/service/http_port"}) {
		t.Fatalf("expected inactiveVariantFields=[/service/http_port], got %v", switchDoc.NormalExecution.InactiveVariantFields)
	}
	hasK605 := false
	for _, d := range switchDoc.Summary.Diagnostics {
		if d.Code == string(model.CodeSchemaInactiveVariantPendingPrune) && d.Path == "/service/http_port" {
			hasK605 = true
			break
		}
	}
	if !hasK605 {
		t.Fatalf("expected K605 at /service/http_port, got %+v", switchDoc.Summary.Diagnostics)
	}

	// Explain inactive variant field and absent field with schema default.
	out.Reset()
	stderr.Reset()
	if code := run([]string{"explain", decl, "/service/http_port", "-json"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeOK {
		t.Fatalf("explain inactive variant failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	var expDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &expDoc); err != nil {
		t.Fatal(err)
	}
	if expDoc.Explanation == nil || !expDoc.Explanation.InactiveVariant {
		t.Fatalf("expected inactiveVariant=true, got %+v", expDoc.Explanation)
	}

	out.Reset()
	stderr.Reset()
	if code := run([]string{"explain", decl, "/service/timeout", "-json"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeOK {
		t.Fatalf("explain schema default failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	expDoc = cli.CommandDocument{}
	if err := json.Unmarshal(out.Bytes(), &expDoc); err != nil {
		t.Fatal(err)
	}
	if expDoc.Explanation == nil || expDoc.Explanation.SchemaDefault != "30" {
		t.Fatalf("expected schemaDefault=\"30\", got %+v", expDoc.Explanation)
	}

	// Prune removes /service/http_port and clears K605 + inactiveVariantFields.
	out.Reset()
	stderr.Reset()
	if code := run([]string{"prune", decl, "-json"}, strings.NewReader(""), &out, &stderr, cfgPath); code != cli.ExitCodeOK {
		t.Fatalf("prune failed: code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
	var pruneDoc cli.CommandDocument
	if err := json.Unmarshal(out.Bytes(), &pruneDoc); err != nil {
		t.Fatal(err)
	}
	if len(pruneDoc.NormalExecution.InactiveVariantFields) != 0 || len(pruneDoc.Summary.Diagnostics) != 0 || pruneDoc.Summary.Convergence != "Converged" {
		t.Fatalf("expected prune to clear K605/inactiveVariantFields and converge, got %+v", pruneDoc)
	}
}

func TestCommandSchemaCompileFailureExitsOneWithK103(t *testing.T) {
	badSchema := `@lkal "0.1"
lkal-schema = "0.3"
root {
  field "a" { use = &def/missing }
  field "b" {
    type = .string
    pattern = "[unclosed"
  }
}
`
	_, cfgPath, _, decl, _ := schemaFixture(t, badSchema)

	for _, args := range [][]string{
		{"plan", decl, "-json"},
		{"plan", decl, "-detailed-exitcode", "-json"},
		{"apply", decl, "-json"},
		{"plan", decl},
		{"mcp"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := run(args, strings.NewReader(""), &out, &stderr, cfgPath)
			if code != cli.ExitCodeError {
				t.Fatalf("args=%v: expected exit code 1 (not 64), got %d (stderr=%q)", args, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), string(model.CodeSchemaCompileError)) {
				t.Fatalf("args=%v: expected K103 in stderr, got %q", args, stderr.String())
			}
			if slices.Contains(args, "-json") {
				if args[0] == "plan" {
					var doc cli.PlanDocument
					if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
						t.Fatalf("unmarshal plan JSON: %v\n%s", err, out.String())
					}
					if doc.Summary.Execution != "Failed" || len(doc.Plans.Apply.Summary.Diagnostics) != 2 {
						t.Fatalf("expected Failed with 2 K103 diagnostics, got %+v", doc)
					}
					for _, d := range doc.Plans.Apply.Summary.Diagnostics {
						if d.Code != string(model.CodeSchemaCompileError) {
							t.Fatalf("expected K103 diagnostic, got %+v", d)
						}
					}
				} else {
					var doc cli.CommandDocument
					if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
						t.Fatalf("unmarshal command JSON: %v\n%s", err, out.String())
					}
					if doc.Summary.Execution != "Failed" || len(doc.Summary.Diagnostics) != 2 {
						t.Fatalf("expected Failed with 2 K103 diagnostics, got %+v", doc)
					}
					for _, d := range doc.Summary.Diagnostics {
						if d.Code != string(model.CodeSchemaCompileError) {
							t.Fatalf("expected K103 diagnostic, got %+v", d)
						}
					}
				}
			}
		})
	}
}
