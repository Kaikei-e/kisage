package model

import (
	"errors"
	"fmt"
	"strings"

	lkal "github.com/Kaikei-e/LKAL"
)

// DiagnosticList is an ordered sequence of Diagnostics that implements error.
type DiagnosticList []Diagnostic

// Error implements the error interface by joining each diagnostic's Error() line with '\n'.
func (l DiagnosticList) Error() string {
	if len(l) == 0 {
		return ""
	}
	var b strings.Builder
	for i, d := range l {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(d.Error())
	}
	return b.String()
}

// Unwrap returns each Diagnostic in order so errors.Is and errors.As match
// individual diagnostics and their underlying causes.
func (l DiagnosticList) Unwrap() []error {
	if len(l) == 0 {
		return nil
	}
	errs := make([]error, len(l))
	for i := range l {
		errs[i] = l[i]
	}
	return errs
}

// DiagnosticsFromLKAL converts an LKAL error into an ordered DiagnosticList.
// When err unwraps to a non-empty *lkal.ErrorList, one Diagnostic is emitted per
// entry in list order; any other non-nil error yields a single Diagnostic.
func DiagnosticsFromLKAL(code DiagnosticCode, err error, nextAction string) DiagnosticList {
	if err == nil {
		return nil
	}
	var errList *lkal.ErrorList
	if errors.As(err, &errList) && len(errList.Errors) > 0 {
		out := make(DiagnosticList, len(errList.Errors))
		for i, e := range errList.Errors {
			out[i] = diagnosticFromLKALError(code, e, nextAction)
		}
		return out
	}
	return DiagnosticList{{
		Code:       code,
		Reason:     err.Error(),
		NextAction: nextAction,
		Cause:      err,
	}}
}

func diagnosticFromLKALError(code DiagnosticCode, e *lkal.Error, nextAction string) Diagnostic {
	var p Path
	if e.Path != "" {
		if parsed, err := ParsePath(e.Path); err == nil {
			p = parsed
		}
	}
	var reason string
	switch {
	case e.File != "" && e.Pos.Line > 0:
		reason = fmt.Sprintf("[%s at %s:%d:%d] %s", e.Code, e.File, e.Pos.Line, e.Pos.Col, e.Msg)
	case e.Pos.Line > 0:
		reason = fmt.Sprintf("[%s at %d:%d] %s", e.Code, e.Pos.Line, e.Pos.Col, e.Msg)
	default:
		reason = fmt.Sprintf("[%s] %s", e.Code, e.Msg)
	}
	action := nextAction
	if e.Hint != "" {
		action = e.Hint
	}
	return Diagnostic{
		Code:       code,
		Path:       p,
		Reason:     reason,
		NextAction: action,
		Cause:      e,
	}
}
