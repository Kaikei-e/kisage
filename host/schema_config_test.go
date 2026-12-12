package host_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Kaikei-e/kisage/cli"
	"github.com/Kaikei-e/kisage/host"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/protocol"
	"github.com/Kaikei-e/kisage/provider"
)

const validHostTestSchema = `@lkal "0.1"
lkal-schema = "0.3"
id = "kisage/test/host-schema"
version = "1.0.0"

root {
  field "app" {
    type = .record
    field "port" {
      type = .int
      required = true
      min = 1
      max = 65535
    }
  }
}
`

func writeHostFixture(t *testing.T, schemaFile string) (string, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	storeDir := filepath.Join(dir, "store")
	lockDir := filepath.Join(dir, "locks")
	if err := os.Mkdir(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(dir, "target.lkal")
	declPath := filepath.Join(dir, "decl.lkal")
	if err := os.WriteFile(targetPath, []byte("@lkal \"0.1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\napp {\n  port = 8080\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	phys, err := provider.InspectPhysicalIdentity(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := host.Config{
		Version:        1,
		Actor:          "host-actor",
		StoreID:        "store-main",
		StoreDirectory: storeDir,
		LockDirectory:  lockDir,
		Resources: []host.ResourceConfig{{
			ID:              "res-app",
			ManagementRoot:  dir,
			TargetPath:      targetPath,
			DeviceID:        phys.DeviceID,
			DeclarationFile: declPath,
			SchemaFile:      schemaFile,
			Scope: []host.RuleConfig{{
				Path:        "/",
				Match:       "root",
				Permissions: []string{"Set", "Delete", "Own", "Resolve"},
			}},
		}},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "host.json")
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, cfgPath, targetPath, declPath
}

func TestHostConfigSchemaFile_ValidCompilesOnceAndBinds(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	schemaPath := filepath.Join(dir, "service.schema.lkal")
	// 0644 (not group/world writable) is permitted so root-owned schemas remain readable.
	if err := os.WriteFile(schemaPath, []byte(validHostTestSchema), 0o644); err != nil {
		t.Fatal(err)
	}

	_, cfgPath, _, declPath := writeHostFixture(t, schemaPath)
	if err := host.InitializeStore(cfgPath); err != nil {
		t.Fatalf("InitializeStore failed: %v", err)
	}
	rt, err := host.Open(cfgPath)
	if err != nil {
		t.Fatalf("host.Open failed with valid schemaFile: %v", err)
	}
	defer func() { _ = rt.Close() }()

	// Overwrite the schema file with invalid LKAL after Open to prove it was compiled once at open.
	if err := os.WriteFile(schemaPath, []byte("not valid lkal"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Write a violating declaration (port = 0) and confirm the compiled schema blocks plan with K104.
	if err := os.WriteFile(declPath, []byte("@lkal \"0.1\"\napp {\n  port = 0\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := cli.NewRunner(rt.Host).Run([]string{"plan", declPath, "-json"}, &out, &stderr)
	if code != cli.ExitCodeError {
		t.Fatalf("expected exit 1 on schema violation, got %d (out=%s, err=%s)", code, out.String(), stderr.String())
	}
	var doc cli.PlanDocument
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal plan JSON: %v\n%s", err, out.String())
	}
	if doc.Schema == nil || doc.Schema.ID != "kisage/test/host-schema" || doc.Schema.Version != "1.0.0" {
		t.Fatalf("unexpected bound schema view: %+v", doc.Schema)
	}
	if doc.Summary.Execution != "Blocked" {
		t.Fatalf("expected Blocked, got %q", doc.Summary.Execution)
	}
	foundK104 := false
	for _, d := range doc.Plans.Apply.Summary.Diagnostics {
		if d.Code == string(model.CodeSchemaViolation) && d.Path == "/app/port" {
			foundK104 = true
			break
		}
	}
	if !foundK104 {
		t.Fatalf("expected K104 at /app/port, got %+v", doc.Plans.Apply.Summary.Diagnostics)
	}
}

func TestHostConfigSchemaFile_InvalidAndUnsafeReturnK103Exit1(t *testing.T) {
	baseDir := t.TempDir()
	if err := os.Chmod(baseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realSchema := filepath.Join(baseDir, "valid.schema.lkal")
	if err := os.WriteFile(realSchema, []byte(validHostTestSchema), 0o600); err != nil {
		t.Fatal(err)
	}

	symlinkSchema := filepath.Join(baseDir, "link.schema.lkal")
	if err := os.Symlink(realSchema, symlinkSchema); err != nil {
		t.Fatal(err)
	}

	realSub := filepath.Join(baseDir, "real-sub")
	if err := os.Mkdir(realSub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realSub, "s.schema.lkal"), []byte(validHostTestSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(baseDir, "link-sub")
	if err := os.Symlink(realSub, symlinkDir); err != nil {
		t.Fatal(err)
	}

	groupWritableSchema := filepath.Join(baseDir, "group-writable.schema.lkal")
	if err := os.WriteFile(groupWritableSchema, []byte(validHostTestSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(groupWritableSchema, 0o660); err != nil {
		t.Fatal(err)
	}

	worldWritableSchema := filepath.Join(baseDir, "world-writable.schema.lkal")
	if err := os.WriteFile(worldWritableSchema, []byte(validHostTestSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(worldWritableSchema, 0o666); err != nil {
		t.Fatal(err)
	}

	writableParentDir := filepath.Join(baseDir, "writable-parent")
	if err := os.Mkdir(writableParentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	inWritableParent := filepath.Join(writableParentDir, "s.schema.lkal")
	if err := os.WriteFile(inWritableParent, []byte(validHostTestSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(writableParentDir, 0o770); err != nil {
		t.Fatal(err)
	}

	hardlinkBase := filepath.Join(baseDir, "hardlink-a.schema.lkal")
	hardlinkCopy := filepath.Join(baseDir, "hardlink-b.schema.lkal")
	if err := os.WriteFile(hardlinkBase, []byte(validHostTestSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(hardlinkBase, hardlinkCopy); err != nil {
		t.Fatal(err)
	}

	dirAsSchema := filepath.Join(baseDir, "dir-schema")
	if err := os.Mkdir(dirAsSchema, 0o700); err != nil {
		t.Fatal(err)
	}

	l6xxSingle := filepath.Join(baseDir, "l602.schema.lkal")
	if err := os.WriteFile(l6xxSingle, []byte(`@lkal "0.1"
lkal-schema = "0.3"
root {
  field "app" { use = &def/missing }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	l6xxMulti := filepath.Join(baseDir, "l6xx-multi.schema.lkal")
	if err := os.WriteFile(l6xxMulti, []byte(`@lkal "0.1"
lkal-schema = "0.3"
root {
  field "a" { use = &def/missing }
  field "b" {
    type = .string
    pattern = "[unclosed"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		schemaPath  string
		mutateCfg   func(cfg *host.Config, cfgPath, targetPath, declPath string)
		minDiags    int
		wantSubstr  string
		checkOnLoad bool
	}{
		{
			name:        "relative-path",
			schemaPath:  "relative.schema.lkal",
			minDiags:    1,
			wantSubstr:  "clean absolute",
			checkOnLoad: true,
		},
		{
			name:        "unclean-path",
			schemaPath:  filepath.Join(baseDir, "real-sub") + "/../valid.schema.lkal",
			minDiags:    1,
			wantSubstr:  "clean absolute",
			checkOnLoad: true,
		},
		{
			name: "same-as-target-path",
			mutateCfg: func(cfg *host.Config, _, targetPath, _ string) {
				cfg.Resources[0].SchemaFile = targetPath
			},
			minDiags:    1,
			wantSubstr:  "distinct from targetPath",
			checkOnLoad: true,
		},
		{
			name: "same-as-target-alias",
			mutateCfg: func(cfg *host.Config, _, targetPath, _ string) {
				cfg.Resources[0].TargetPath = filepath.Join(filepath.Dir(targetPath), "store") + "/../" + filepath.Base(targetPath)
				cfg.Resources[0].SchemaFile = targetPath
			},
			minDiags:    1,
			wantSubstr:  "distinct from targetPath",
			checkOnLoad: true,
		},
		{
			name: "same-as-declaration-file",
			mutateCfg: func(cfg *host.Config, _, _, declPath string) {
				cfg.Resources[0].SchemaFile = declPath
			},
			minDiags:    1,
			wantSubstr:  "distinct from declarationFile",
			checkOnLoad: true,
		},
		{
			name: "same-as-host-config",
			mutateCfg: func(cfg *host.Config, cfgPath, _, _ string) {
				cfg.Resources[0].SchemaFile = cfgPath
			},
			minDiags:    1,
			wantSubstr:  "distinct from host configuration",
			checkOnLoad: true,
		},
		{
			name:       "symlink",
			schemaPath: symlinkSchema,
			minDiags:   1,
			wantSubstr: "symbolic link",
		},
		{
			name:       "symlink-ancestor",
			schemaPath: filepath.Join(symlinkDir, "s.schema.lkal"),
			minDiags:   1,
			wantSubstr: syscall.ENOTDIR.Error(),
		},
		{
			name:       "group-writable",
			schemaPath: groupWritableSchema,
			minDiags:   1,
			wantSubstr: "group/world-writable",
		},
		{
			name:       "world-writable",
			schemaPath: worldWritableSchema,
			minDiags:   1,
			wantSubstr: "group/world-writable",
		},
		{
			name:       "writable-parent-dir",
			schemaPath: inWritableParent,
			minDiags:   1,
			wantSubstr: "group/world-writable directory",
		},
		{
			name:       "hardlink",
			schemaPath: hardlinkBase,
			minDiags:   1,
			wantSubstr: "hardlinks",
		},
		{
			name:       "directory",
			schemaPath: dirAsSchema,
			minDiags:   1,
			wantSubstr: "special file or directory",
		},
		{
			name:       "missing-file",
			schemaPath: filepath.Join(baseDir, "missing.schema.lkal"),
			minDiags:   1,
			wantSubstr: "does not exist",
		},
		{
			name:       "l6xx-unresolved-def",
			schemaPath: l6xxSingle,
			minDiags:   1,
			wantSubstr: "L602",
		},
		{
			name:       "l6xx-multi-error",
			schemaPath: l6xxMulti,
			minDiags:   2,
			wantSubstr: "L602",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, cfgPath, targetPath, declPath := writeHostFixture(t, tc.schemaPath)
			if tc.mutateCfg != nil {
				raw, err := os.ReadFile(cfgPath)
				if err != nil {
					t.Fatal(err)
				}
				var cfg host.Config
				if err := json.Unmarshal(raw, &cfg); err != nil {
					t.Fatal(err)
				}
				tc.mutateCfg(&cfg, cfgPath, targetPath, declPath)
				updated, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfgPath, updated, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if tc.checkOnLoad {
				if _, err := host.LoadConfig(cfgPath); err == nil {
					t.Fatal("expected LoadConfig error")
				} else {
					assertK103CompileError(t, err, tc.minDiags, tc.wantSubstr)
				}
			}

			_, err := host.Open(cfgPath)
			if err == nil {
				t.Fatalf("expected host.Open to fail for %s", tc.name)
			}
			assertK103CompileError(t, err, tc.minDiags, tc.wantSubstr)
		})
	}
}

func assertK103CompileError(t *testing.T, err error, minDiags int, wantSubstr string) {
	t.Helper()
	var list model.DiagnosticList
	if !errors.As(err, &list) {
		t.Fatalf("expected model.DiagnosticList, got %T: %v", err, err)
	}
	if len(list) < minDiags {
		t.Fatalf("expected at least %d K103 diagnostics, got %d: %+v", minDiags, len(list), list)
	}
	for i, d := range list {
		if d.Code != model.CodeSchemaCompileError {
			t.Errorf("diag[%d].Code = %q, want %q (%+v)", i, d.Code, model.CodeSchemaCompileError, d)
		}
		if d.NextAction == "" {
			t.Errorf("diag[%d] missing NextAction guidance (%+v)", i, d)
		}
	}
	if cli.IsUsageError(err) {
		t.Fatalf("K103 schema error must not be classified as usage error (exit 64): %v", err)
	}
	if code := cli.ComputeStandardExitCode(protocol.SummaryFailed, err); code != cli.ExitCodeError {
		t.Fatalf("expected exit code 1, got %d for %v", code, err)
	}
	if wantSubstr != "" && !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("error %q does not contain %q", err.Error(), wantSubstr)
	}
}

func TestHostConfigSchemaFile_CrossResourceConflictsReturnK103(t *testing.T) {
	dir, cfgPath, _, _ := writeHostFixture(t, "")
	target2 := filepath.Join(dir, "target2.lkal")
	decl2 := filepath.Join(dir, "decl2.lkal")
	if err := os.WriteFile(target2, []byte("@lkal \"0.1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(decl2, []byte("@lkal \"0.1\"\napp {\n  port = 9090\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	phys2, err := provider.InspectPhysicalIdentity(target2)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var baseCfg host.Config
	if err := json.Unmarshal(raw, &baseCfg); err != nil {
		t.Fatal(err)
	}
	baseCfg.Resources = append(baseCfg.Resources, host.ResourceConfig{
		ID:              "res-other",
		ManagementRoot:  dir,
		TargetPath:      target2,
		DeviceID:        phys2.DeviceID,
		DeclarationFile: decl2,
		Scope: []host.RuleConfig{{
			Path:        "/",
			Match:       "root",
			Permissions: []string{"Set", "Delete", "Own", "Resolve"},
		}},
	})

	cases := []struct {
		name       string
		schemaFile string
		wantSubstr string
	}{
		{
			name:       "matches-other-resource-target",
			schemaFile: target2,
			wantSubstr: "distinct from targetPath",
		},
		{
			name:       "matches-other-resource-declaration",
			schemaFile: decl2,
			wantSubstr: "distinct from declarationFile",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseCfg
			cfg.Resources = append([]host.ResourceConfig(nil), baseCfg.Resources...)
			cfg.Resources[0].SchemaFile = tc.schemaFile
			updated, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, updated, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := host.LoadConfig(cfgPath); err == nil {
				t.Fatal("expected LoadConfig error")
			} else {
				assertK103CompileError(t, err, 1, tc.wantSubstr)
			}
			if _, err := host.Open(cfgPath); err == nil {
				t.Fatal("expected host.Open error")
			} else {
				assertK103CompileError(t, err, 1, tc.wantSubstr)
			}
		})
	}
}
