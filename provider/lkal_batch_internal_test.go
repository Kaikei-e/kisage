package provider

import (
	"fmt"
	"testing"

	"github.com/Kaikei-e/kisage/model"
)

func TestReceiptFromError_DirectDiagnosticBeforeList(t *testing.T) {
	p := model.MustParsePath("/app/port")
	innerList := model.DiagnosticList{
		{Code: model.CodeInvalidInput, Reason: "inner 1"},
		{Code: model.CodeInvalidInput, Reason: "inner 2"},
	}
	outerDiag := model.Diagnostic{
		Code:   model.CodeStructureConflict,
		Reason: "outer direct diagnostic",
		Cause:  innerList,
	}

	t.Run("direct Diagnostic wrapping DiagnosticList preserves outer Diagnostic", func(t *testing.T) {
		r := receiptFromError("b-1", p, outerDiag)
		if r.Outcome != ReceiptNotApplied {
			t.Fatalf("expected ReceiptNotApplied, got %v", r.Outcome)
		}
		if len(r.Diagnostics) != 1 {
			t.Fatalf("expected 1 diagnostic, got %+v", r.Diagnostics)
		}
		if r.Diagnostics[0].Code != model.CodeStructureConflict ||
			r.Diagnostics[0].Reason != "outer direct diagnostic" ||
			!r.Diagnostics[0].Path.Equal(p) {
			t.Fatalf("unexpected diagnostic: %+v", r.Diagnostics[0])
		}
	})

	t.Run("wrapped DiagnosticList expands all entries", func(t *testing.T) {
		r := receiptFromError("b-2", p, fmt.Errorf("wrapped: %w", innerList))
		if r.Outcome != ReceiptNotApplied {
			t.Fatalf("expected ReceiptNotApplied, got %v", r.Outcome)
		}
		if len(r.Diagnostics) != 2 {
			t.Fatalf("expected 2 diagnostics, got %+v", r.Diagnostics)
		}
		for i, want := range []string{"inner 1", "inner 2"} {
			if r.Diagnostics[i].Reason != want || !r.Diagnostics[i].Path.Equal(p) {
				t.Fatalf("diag[%d] = %+v, want reason=%q path=%s", i, r.Diagnostics[i], want, p)
			}
		}
	})
}
