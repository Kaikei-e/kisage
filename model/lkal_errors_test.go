package model_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/model"
)

func TestDiagnosticListErrorAndUnwrap(t *testing.T) {
	var empty model.DiagnosticList
	if empty.Error() != "" {
		t.Fatalf("expected empty string for empty DiagnosticList, got %q", empty.Error())
	}
	if empty.Unwrap() != nil {
		t.Fatalf("expected nil Unwrap for empty DiagnosticList, got %v", empty.Unwrap())
	}

	cause1 := errors.New("root cause 1")
	cause2 := errors.New("root cause 2")
	list := model.DiagnosticList{
		{
			Code:   model.CodeSchemaViolation,
			Path:   model.MustParsePath("/app/port"),
			Reason: "[L501 at 3:10] type mismatch",
			Cause:  cause1,
		},
		{
			Code:   model.CodeSchemaViolation,
			Reason: "[L502] missing required field",
			Cause:  cause2,
		},
	}

	want := "K104 /app/port: [L501 at 3:10] type mismatch\nK104: [L502] missing required field"
	if got := list.Error(); got != want {
		t.Fatalf("DiagnosticList.Error() = %q, want %q", got, want)
	}

	var err error = list
	var extractedList model.DiagnosticList
	if !errors.As(err, &extractedList) || len(extractedList) != 2 {
		t.Fatalf("expected errors.As to extract DiagnosticList of len 2, got %v", extractedList)
	}
	var firstDiag model.Diagnostic
	if !errors.As(err, &firstDiag) || firstDiag.Code != model.CodeSchemaViolation || !firstDiag.Path.Equal(model.MustParsePath("/app/port")) {
		t.Fatalf("expected errors.As to extract first Diagnostic, got %+v", firstDiag)
	}
	if !errors.Is(err, cause1) || !errors.Is(err, cause2) {
		t.Fatalf("expected errors.Is to match wrapped causes")
	}
}

func TestDiagnosticsFromLKAL_ErrorListEntries(t *testing.T) {
	eLocated := &lkal.Error{
		File: "decl.lkal",
		Pos:  lkal.Pos{Line: 4, Col: 9},
		Code: "L501",
		Msg:  "type mismatch",
		Hint: "expected int, got string",
		Path: "service/api-1/port_80.v2",
	}
	eUnlocated := &lkal.Error{
		File: "decl.lkal",
		Code: "L502",
		Msg:  "missing required field",
		Hint: "",
		Path: "service/api-1/host",
	}
	eRoot := &lkal.Error{
		Pos:  lkal.Pos{Line: 1, Col: 1},
		Code: "L501",
		Msg:  "type mismatch",
		Hint: "expected record, got string",
		Path: "",
	}
	eQuoted := &lkal.Error{
		Pos:  lkal.Pos{Line: 7, Col: 3},
		Code: "L506",
		Msg:  "value not allowed",
		Hint: `use "a" or "b"`,
		Path: `"a/b"/"with space"/"q\"u\\ote"/""/leaf`,
	}
	eBadPath := &lkal.Error{
		Code: "L401",
		Msg:  "malformed path",
		Path: `"unterminated`,
	}

	wrapped := fmt.Errorf("validation failed: %w", &lkal.ErrorList{
		Errors: []*lkal.Error{eLocated, eUnlocated, eRoot, eQuoted, eBadPath},
	})

	diags := model.DiagnosticsFromLKAL(model.CodeSchemaViolation, wrapped, "fix declaration")
	if len(diags) != 5 {
		t.Fatalf("expected 5 diagnostics, got %d: %+v", len(diags), diags)
	}

	// 1. Located entry with bare path and explicit hint.
	if diags[0].Code != model.CodeSchemaViolation {
		t.Errorf("diags[0].Code = %q, want %q", diags[0].Code, model.CodeSchemaViolation)
	}
	if !slices.Equal(diags[0].Path.Segments(), []string{"service", "api-1", "port_80.v2"}) {
		t.Errorf("diags[0].Path = %v", diags[0].Path)
	}
	if diags[0].Reason != "[L501 at decl.lkal:4:9] type mismatch" {
		t.Errorf("diags[0].Reason = %q", diags[0].Reason)
	}
	if diags[0].NextAction != "expected int, got string" {
		t.Errorf("diags[0].NextAction = %q", diags[0].NextAction)
	}
	if diags[0].Cause != eLocated {
		t.Errorf("diags[0].Cause = %v, want %v", diags[0].Cause, eLocated)
	}

	// 2. Unlocated entry falls back to caller-supplied nextAction.
	if !slices.Equal(diags[1].Path.Segments(), []string{"service", "api-1", "host"}) {
		t.Errorf("diags[1].Path = %v", diags[1].Path)
	}
	if diags[1].Reason != "[L502] missing required field" {
		t.Errorf("diags[1].Reason = %q", diags[1].Reason)
	}
	if diags[1].NextAction != "fix declaration" {
		t.Errorf("diags[1].NextAction = %q, want %q", diags[1].NextAction, "fix declaration")
	}
	if diags[1].Cause != eUnlocated {
		t.Errorf("diags[1].Cause = %v, want %v", diags[1].Cause, eUnlocated)
	}

	// 3. Root-path entry leaves Path empty.
	if len(diags[2].Path) != 0 {
		t.Errorf("diags[2].Path = %v, want empty", diags[2].Path)
	}
	if diags[2].Reason != "[L501 at 1:1] type mismatch" {
		t.Errorf("diags[2].Reason = %q", diags[2].Reason)
	}
	if diags[2].NextAction != "expected record, got string" {
		t.Errorf("diags[2].NextAction = %q", diags[2].NextAction)
	}
	if diags[2].Cause != eRoot {
		t.Errorf("diags[2].Cause = %v, want %v", diags[2].Cause, eRoot)
	}

	// 4. Quoted-path entry decodes segments cleanly.
	wantQuotedSegs := []string{"a/b", "with space", `q"u\ote`, "", "leaf"}
	if !slices.Equal(diags[3].Path.Segments(), wantQuotedSegs) {
		t.Errorf("diags[3].Path = %#v, want %#v", diags[3].Path.Segments(), wantQuotedSegs)
	}
	if diags[3].Reason != "[L506 at 7:3] value not allowed" {
		t.Errorf("diags[3].Reason = %q", diags[3].Reason)
	}
	if diags[3].Cause != eQuoted {
		t.Errorf("diags[3].Cause = %v, want %v", diags[3].Cause, eQuoted)
	}

	// 5. Unparseable Path leaves Path empty rather than failing.
	if len(diags[4].Path) != 0 {
		t.Errorf("diags[4].Path = %v, want empty on unparseable path", diags[4].Path)
	}
	if diags[4].Reason != "[L401] malformed path" {
		t.Errorf("diags[4].Reason = %q", diags[4].Reason)
	}
	if diags[4].NextAction != "fix declaration" {
		t.Errorf("diags[4].NextAction = %q", diags[4].NextAction)
	}
	if diags[4].Cause != eBadPath {
		t.Errorf("diags[4].Cause = %v, want %v", diags[4].Cause, eBadPath)
	}
}

func TestDiagnosticsFromLKAL_NonLKALAndNilErrors(t *testing.T) {
	if got := model.DiagnosticsFromLKAL(model.CodeSchemaCompileError, nil, "check schema"); got != nil {
		t.Fatalf("expected nil for nil error, got %+v", got)
	}

	plain := errors.New("schema file not readable")
	diags := model.DiagnosticsFromLKAL(model.CodeSchemaCompileError, plain, "check schema file permissions")
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic for non-LKAL error, got %d: %+v", len(diags), diags)
	}
	d := diags[0]
	if d.Code != model.CodeSchemaCompileError || len(d.Path) != 0 || d.Reason != "schema file not readable" || d.NextAction != "check schema file permissions" || d.Cause != plain {
		t.Fatalf("unexpected diagnostic: %+v", d)
	}

	// Ensure existing Diagnostic JSON shape is unchanged.
	rawJSON, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("json.Marshal(Diagnostic) failed: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(rawJSON, &fields); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	for k := range fields {
		if k != "code" && k != "path" && k != "reason" && k != "nextAction" {
			t.Fatalf("unexpected JSON key %q in Diagnostic output: %s", k, rawJSON)
		}
	}
}

func TestParsePathAndDiagnosticsFromLKAL_RealLKALProducedPaths(t *testing.T) {
	// Verify ParsePath accepts canonical LKAL paths formatted by LKAL itself for
	// bare [A-Za-z0-9_.-]+ segments and LKAL-quoted segments.
	cases := [][]string{
		{"app", "service-1", "v1.2_beta", "0"},
		{"a/b", "c"},
		{"with space", "tab\there", "quote\"here", `back\slash`},
		{"line\nbreak", "cr\rhere", "ctrl\x07bell"},
		{"", "empty-first"},
		{"def", "", "use"},
		{""},
		{"設定", "日本語/キー"},
	}
	for _, segs := range cases {
		// LKAL's schema package formats Error.Path as string(lkal.FormatValue(lkal.Ref(segs))[1:]).
		lkalCanonical := string(lkal.FormatValue(lkal.Ref(segs))[1:])
		parsed, err := model.ParsePath(lkalCanonical)
		if err != nil {
			t.Fatalf("ParsePath(%q) for segs %#v failed: %v", lkalCanonical, segs, err)
		}
		if !slices.Equal(parsed.Segments(), segs) {
			t.Fatalf("ParsePath(%q) = %#v, want %#v", lkalCanonical, parsed.Segments(), segs)
		}
	}

	// End-to-end verification using real LKAL schema compilation and validation errors
	// covering located bare/quoted paths, unlocated paths, and root-path errors.
	schemaSrc := `@lkal "0.1"
lkal-schema = "0.2"
root {
  field "service-1.v2" {
    type = .record
    field "port_num" { type = .int, min = 1 }
  }
  field "quoted/path" {
    type = .record
    field "with space" { type = .int, required = true }
    field "" { type = .string, required = true }
  }
}
`
	compiled, err := schema.Compile("app.schema.lkal", []byte(schemaSrc))
	if err != nil {
		t.Fatalf("schema.Compile failed: %v", err)
	}

	badFile, err := lkal.Parse("bad.lkal", []byte(`@lkal "0.1"
"service-1.v2" {
  port_num = "not-an-int"
}
"quoted/path" {}
`))
	if err != nil {
		t.Fatalf("lkal.Parse failed: %v", err)
	}

	valErr := compiled.Validate(badFile)
	if valErr == nil {
		t.Fatalf("expected schema validation errors")
	}
	diags := model.DiagnosticsFromLKAL(model.CodeSchemaViolation, valErr, "update declaration")
	if len(diags) != 3 {
		t.Fatalf("expected 3 schema diagnostics, got %d: %+v", len(diags), diags)
	}

	wantPaths := [][]string{
		{"service-1.v2", "port_num"},
		{"quoted/path", ""},
		{"quoted/path", "with space"},
	}
	for i, wantSegs := range wantPaths {
		if diags[i].Code != model.CodeSchemaViolation {
			t.Errorf("diags[%d].Code = %q, want %q", i, diags[i].Code, model.CodeSchemaViolation)
		}
		if !slices.Equal(diags[i].Path.Segments(), wantSegs) {
			t.Errorf("diags[%d].Path = %#v, want %#v (reason=%q)", i, diags[i].Path.Segments(), wantSegs, diags[i].Reason)
		}
		var lkalErr *lkal.Error
		if !errors.As(diags[i], &lkalErr) {
			t.Errorf("diags[%d] does not unwrap to *lkal.Error", i)
		}
	}

	// Unlocated root-path error from schema.ValidateValue on a non-record value.
	rootErr := compiled.ValidateValue(lkal.String("not-a-record"))
	rootDiags := model.DiagnosticsFromLKAL(model.CodeSchemaViolation, rootErr, "fallback")
	if len(rootDiags) != 1 {
		t.Fatalf("expected 1 root diagnostic, got %d: %+v", len(rootDiags), rootDiags)
	}
	if len(rootDiags[0].Path) != 0 {
		t.Errorf("expected empty root path, got %#v", rootDiags[0].Path)
	}
	if rootDiags[0].Reason != "[L501] type mismatch" {
		t.Errorf("rootDiags[0].Reason = %q, want %q", rootDiags[0].Reason, "[L501] type mismatch")
	}
	if rootDiags[0].NextAction != "expected record, got string" {
		t.Errorf("rootDiags[0].NextAction = %q", rootDiags[0].NextAction)
	}
}
