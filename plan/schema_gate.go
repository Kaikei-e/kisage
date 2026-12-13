package plan

import (
	"fmt"
	"slices"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/observation"
	"github.com/Kaikei-e/kisage/ownership"
)

// ToleratedInactiveLeaves returns the sorted canonical paths of inactive-variant
// fields in data that are leaves (not lkal.Record) and appear in pruneRequired.
// Inactive record keys are never tolerated because prune only deletes leaves and
// preserves emptied ancestor records (ADR 0001 §4).
func ToleratedInactiveLeaves(s *schema.Schema, data lkal.Value, pruneRequired []model.Path) ([]model.Path, error) {
	if s == nil {
		return nil, nil
	}
	inactive, err := s.InactiveVariantFields(data)
	if err != nil {
		return nil, err
	}
	if len(inactive) == 0 || len(pruneRequired) == 0 {
		return nil, nil
	}
	rec, ok := data.(lkal.Record)
	if !ok {
		return nil, nil
	}

	pruneSet := buildPathSet(pruneRequired)
	var out []model.Path
	for _, raw := range inactive {
		p, parseErr := model.ParsePath(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		if !pruneSet[p.String()] {
			continue
		}
		val, found := lookupRecordValue(rec, p)
		if !found {
			continue
		}
		if _, isRec := val.(lkal.Record); isRec || !model.IsLeafValue(val) {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, nil
	}
	slices.SortFunc(out, model.Path.Compare)
	out = slices.CompactFunc(out, model.Path.Equal)
	return out, nil
}

// ApplyChangesToRecord purely applies leaf Set and Delete changes to a defensive
// clone of base, creating absent intermediate records on Set and preserving
// emptied ancestor records on Delete (ADR 0001 §4).
func ApplyChangesToRecord(base lkal.Record, changes []EnvironmentOp) (lkal.Record, error) {
	cur := cloneRecord(base)
	for _, op := range changes {
		var err error
		switch op.Op {
		case ownership.PendingOpSet:
			if err := model.ValidateLeafPath(op.Path); err != nil {
				return lkal.Record{}, err
			}
			normVal, reason := model.ValidateAndNormalizeLeaf(op.Target)
			if reason != "" {
				return lkal.Record{}, model.Diagnostic{
					Code:   model.CodeInvalidInput,
					Path:   op.Path.Clone(),
					Reason: reason,
				}
			}
			cur, err = setRecordLeaf(cur, op.Path, normVal)
		case ownership.PendingOpDelete:
			if err := model.ValidateLeafPath(op.Path); err != nil {
				return lkal.Record{}, err
			}
			cur, err = deleteRecordLeaf(cur, op.Path, true)
		default:
			return lkal.Record{}, model.Diagnostic{
				Code:   model.CodeInvalidInput,
				Path:   op.Path.Clone(),
				Reason: fmt.Sprintf("invalid environment operation %v", op.Op),
			}
		}
		if err != nil {
			return lkal.Record{}, err
		}
	}
	return cur, nil
}

// ValidatePredicted deep-clones predicted, removes tolerated leaves while
// preserving emptied ancestors, and validates the resulting "as if pruned"
// document against s so LKAL's 20-error cap cannot mask untolerated violations.
func ValidatePredicted(s *schema.Schema, predicted lkal.Record, tolerated []model.Path) model.DiagnosticList {
	if s == nil {
		return nil
	}
	candidate := cloneRecord(predicted)
	for _, p := range tolerated {
		if len(p) == 0 {
			continue
		}
		candidate, _ = deleteRecordLeaf(candidate, p, false)
	}
	err := s.ValidateValue(candidate)
	if err == nil {
		return nil
	}
	diags := model.DiagnosticsFromLKAL(model.CodeSchemaViolation, err, NextActionFixSchemaViolation)
	model.SortDiagnostics(diags)
	return diags
}

func applySchemaGate(
	s *schema.Schema,
	mode Mode,
	snap *observation.Snapshot,
	gate *GateOutcome,
) ([]model.Path, error) {
	rec, ok := observation.ReconstructRecord(snap)
	if !ok {
		return nil, nil
	}
	predicted, err := ApplyChangesToRecord(rec, gate.Changes)
	if err != nil {
		return nil, err
	}

	var tolerated []model.Path
	if mode == ModeApply {
		pruneRequired := collectPruneRequiredPaths(gate.DeferredActions)
		tolerated, err = ToleratedInactiveLeaves(s, predicted, pruneRequired)
		if err != nil {
			diags := model.DiagnosticsFromLKAL(model.CodeSchemaViolation, err, NextActionFixSchemaViolation)
			model.SortDiagnostics(diags)
			suppressGate(gate, diags)
			return nil, nil
		}
	}

	violations := ValidatePredicted(s, predicted, tolerated)
	if len(violations) > 0 {
		if mode == ModePrune {
			emptied := findEmptiedRecords(rec, predicted, gate.Changes)
			if len(emptied) > 0 {
				for i := range violations {
					if isPathAtOrUnderAny(violations[i].Path, emptied) {
						violations[i].NextAction = NextActionSchemaEmptiedRecord
					}
				}
			}
		}
		suppressGate(gate, violations)
		return nil, nil
	}

	if len(tolerated) > 0 {
		for _, p := range tolerated {
			gate.Diagnostics = append(gate.Diagnostics, model.Diagnostic{
				Code:       model.CodeSchemaInactiveVariantPendingPrune,
				Path:       p.Clone(),
				Reason:     fmt.Sprintf("inactive-variant leaf %s is tolerated during apply pending prune", p),
				NextAction: NextActionPrune,
			})
		}
		model.SortDiagnostics(gate.Diagnostics)
		return clonePaths(tolerated), nil
	}
	return nil, nil
}

func suppressGate(gate *GateOutcome, blockDiags []model.Diagnostic) {
	gate.Blocked = true
	gate.Changes = nil
	gate.MetadataCandidates = nil
	gate.OwnershipUpdates = nil
	gate.Suppressed = nil
	for i := range gate.PathResults {
		if gate.PathResults[i].Decision == DecisionAuthorized {
			gate.PathResults[i].Decision = DecisionSuppressed
			gate.Suppressed = append(gate.Suppressed, gate.PathResults[i])
		}
	}
	gate.Diagnostics = append(gate.Diagnostics, blockDiags...)
	model.SortDiagnostics(gate.Diagnostics)
}

func collectPruneRequiredPaths(deferred []DeferredAction) []model.Path {
	var out []model.Path
	for _, da := range deferred {
		if da.StateClass == StateRetiredCreatedPrunable && da.ReasonCode == model.CodePruneRequired {
			out = append(out, da.Path.Clone())
		}
	}
	return out
}

func findEmptiedRecords(before, after lkal.Record, changes []EnvironmentOp) []model.Path {
	seen := make(map[string]bool)
	var emptied []model.Path
	for _, op := range changes {
		if op.Op != ownership.PendingOpDelete {
			continue
		}
		parent, ok := op.Path.Parent()
		if !ok {
			continue
		}
		key := parent.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		beforeVal, bOK := lookupRecordValue(before, parent)
		afterVal, aOK := lookupRecordValue(after, parent)
		if !bOK || !aOK {
			continue
		}
		beforeRec, bIsRec := beforeVal.(lkal.Record)
		afterRec, aIsRec := afterVal.(lkal.Record)
		if bIsRec && aIsRec && len(beforeRec.Fields) > 0 && len(afterRec.Fields) == 0 {
			emptied = append(emptied, parent)
		}
	}
	slices.SortFunc(emptied, model.Path.Compare)
	return emptied
}

func isPathAtOrUnderAny(p model.Path, records []model.Path) bool {
	if len(p) == 0 {
		return false
	}
	for _, r := range records {
		if r.Equal(p) || r.IsProperAncestorOf(p) {
			return true
		}
	}
	return false
}

func explainSchemaInfo(
	s *schema.Schema,
	snap *observation.Snapshot,
	path model.Path,
	observed observation.Observed,
) (bool, lkal.Value) {
	if s == nil {
		return false, nil
	}
	rec, ok := observation.ReconstructRecord(snap)
	if !ok {
		return false, nil
	}
	inactiveVariant := false
	if inactivePaths, err := s.InactiveVariantFields(rec); err == nil {
		for _, raw := range inactivePaths {
			ip, parseErr := model.ParsePath(raw)
			if parseErr != nil {
				continue
			}
			if ip.Equal(path) || ip.IsProperAncestorOf(path) {
				inactiveVariant = true
				break
			}
		}
	}
	var schemaDefault lkal.Value
	if observed.IsAbsent() {
		if completed, err := s.Complete(rec); err == nil {
			if completedRec, isRec := completed.(lkal.Record); isRec {
				if val, found := lookupRecordValue(completedRec, path); found {
					schemaDefault = cloneValue(val)
				}
			}
		}
	}
	return inactiveVariant, schemaDefault
}

func buildPathSet(paths []model.Path) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		if len(p) > 0 {
			set[p.String()] = true
		}
	}
	return set
}

func clonePaths(paths []model.Path) []model.Path {
	if len(paths) == 0 {
		return nil
	}
	out := make([]model.Path, len(paths))
	for i, p := range paths {
		out[i] = p.Clone()
	}
	return out
}

func cloneRecord(rec lkal.Record) lkal.Record {
	if len(rec.Fields) == 0 {
		return lkal.Record{}
	}
	fields := make([]lkal.Field, len(rec.Fields))
	for i, f := range rec.Fields {
		fields[i] = lkal.Field{
			Key:   f.Key,
			Value: cloneValue(f.Value),
		}
	}
	return lkal.Record{Fields: fields}
}

func cloneValue(v lkal.Value) lkal.Value {
	if rec, ok := v.(lkal.Record); ok {
		return cloneRecord(rec)
	}
	return model.CloneLeafValue(v)
}

func lookupRecordValue(rec lkal.Record, p model.Path) (lkal.Value, bool) {
	if len(p) == 0 {
		return rec, true
	}
	var cur lkal.Value = rec
	for _, seg := range p {
		r, ok := cur.(lkal.Record)
		if !ok {
			return nil, false
		}
		found := false
		for _, f := range r.Fields {
			if f.Key == seg {
				cur = f.Value
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return cur, true
}

func setRecordLeaf(rec lkal.Record, p model.Path, val lkal.Value) (lkal.Record, error) {
	return setRecordLeafAt(rec, p, 0, val)
}

func setRecordLeafAt(rec lkal.Record, fullPath model.Path, depth int, val lkal.Value) (lkal.Record, error) {
	key := fullPath[depth]
	isLeafSeg := depth == len(fullPath)-1

	for i, f := range rec.Fields {
		if f.Key != key {
			continue
		}
		if isLeafSeg {
			if _, isRec := f.Value.(lkal.Record); isRec {
				return lkal.Record{}, model.Diagnostic{
					Code:   model.CodeStructureConflict,
					Path:   fullPath.Clone(),
					Reason: fmt.Sprintf("cannot set leaf at %s: existing node is a Record", fullPath),
				}
			}
			rec.Fields[i].Value = model.CloneLeafValue(val)
			return rec, nil
		}
		subRec, isRec := f.Value.(lkal.Record)
		if !isRec {
			return lkal.Record{}, model.Diagnostic{
				Code:   model.CodeStructureConflict,
				Path:   fullPath[:depth+1].Clone(),
				Reason: fmt.Sprintf("cannot traverse non-Record ancestor %s while setting %s", fullPath[:depth+1], fullPath),
			}
		}
		updated, err := setRecordLeafAt(subRec, fullPath, depth+1, val)
		if err != nil {
			return lkal.Record{}, err
		}
		rec.Fields[i].Value = updated
		return rec, nil
	}

	if isLeafSeg {
		rec.Fields = append(rec.Fields, lkal.Field{
			Key:   key,
			Value: model.CloneLeafValue(val),
		})
		return rec, nil
	}
	subRec, err := setRecordLeafAt(lkal.Record{}, fullPath, depth+1, val)
	if err != nil {
		return lkal.Record{}, err
	}
	rec.Fields = append(rec.Fields, lkal.Field{
		Key:   key,
		Value: subRec,
	})
	return rec, nil
}

func deleteRecordLeaf(rec lkal.Record, p model.Path, strict bool) (lkal.Record, error) {
	return deleteRecordLeafAt(rec, p, 0, strict)
}

func deleteRecordLeafAt(rec lkal.Record, fullPath model.Path, depth int, strict bool) (lkal.Record, error) {
	key := fullPath[depth]
	isLeafSeg := depth == len(fullPath)-1

	for i, f := range rec.Fields {
		if f.Key != key {
			continue
		}
		if isLeafSeg {
			if _, isRec := f.Value.(lkal.Record); isRec {
				if strict {
					return lkal.Record{}, model.Diagnostic{
						Code:   model.CodeStructureConflict,
						Path:   fullPath.Clone(),
						Reason: fmt.Sprintf("cannot delete leaf at %s: existing node is a Record", fullPath),
					}
				}
				return rec, nil
			}
			rec.Fields = slices.Delete(rec.Fields, i, i+1)
			if len(rec.Fields) == 0 {
				rec.Fields = nil
			}
			return rec, nil
		}
		subRec, isRec := f.Value.(lkal.Record)
		if !isRec {
			if strict {
				return lkal.Record{}, model.Diagnostic{
					Code:   model.CodeStructureConflict,
					Path:   fullPath[:depth+1].Clone(),
					Reason: fmt.Sprintf("cannot traverse non-Record ancestor %s while deleting %s", fullPath[:depth+1], fullPath),
				}
			}
			return rec, nil
		}
		updated, err := deleteRecordLeafAt(subRec, fullPath, depth+1, strict)
		if err != nil {
			return lkal.Record{}, err
		}
		// Keep emptied child records in place so ADR 0001 §4 preservation is mirrored.
		rec.Fields[i].Value = updated
		return rec, nil
	}
	return rec, nil
}
