package observation

import (
	"slices"
	"unicode/utf8"

	lkal "github.com/Kaikei-e/LKAL"
)

// ReconstructRecord rebuilds the full root lkal.Record of an observed target from
// a whole-file observation Snapshot, preserving empty records and observed field order.
// It returns ok=false if snap is nil, was not produced by a whole-file observation,
// contains any Opaque or Unknown observation, or has inconsistent parent/child nodes.
func ReconstructRecord(snap *Snapshot) (lkal.Record, bool) {
	if snap == nil || !snap.wholeFile {
		return lkal.Record{}, false
	}

	present := make([]snapshotEntry, 0, len(snap.byKey))
	for _, entry := range snap.byKey {
		if len(entry.path) == 0 {
			return lkal.Record{}, false
		}
		for _, seg := range entry.path {
			if !utf8.ValidString(seg) {
				return lkal.Record{}, false
			}
		}
		switch {
		case entry.observed.IsUnknown(), entry.observed.IsOpaque():
			return lkal.Record{}, false
		case entry.observed.IsAbsent():
			continue
		case entry.observed.IsLeaf(), entry.observed.IsRecord():
			present = append(present, entry)
		default:
			return lkal.Record{}, false
		}
	}

	// Every Present node must have all proper ancestors recorded as Present(Record);
	// otherwise a Leaf or Absent ancestor would contradict the descendant.
	for _, entry := range present {
		for _, anc := range entry.path.Ancestors() {
			ancEntry, ok := snap.byKey[anc.String()]
			if !ok || !ancEntry.observed.IsRecord() {
				return lkal.Record{}, false
			}
		}
	}

	// Insert parents before children while keeping the observed sibling order.
	slices.SortFunc(present, compareReconstructEntries)

	root := &recordBuilder{}
	for _, entry := range present {
		if !insertReconstructEntry(root, entry) {
			return lkal.Record{}, false
		}
	}
	return root.build(), true
}

func compareReconstructEntries(a, b snapshotEntry) int {
	if len(a.path) != len(b.path) {
		if len(a.path) < len(b.path) {
			return -1
		}
		return 1
	}
	if a.order != b.order {
		if a.order < b.order {
			return -1
		}
		return 1
	}
	return a.path.Compare(b.path)
}

type recordBuilder struct {
	fields []*fieldBuilder
	byKey  map[string]*fieldBuilder
}

type fieldBuilder struct {
	key    string
	isRec  bool
	leaf   lkal.Value
	record *recordBuilder
}

func insertReconstructEntry(root *recordBuilder, entry snapshotEntry) bool {
	parent := root
	for i := 0; i < len(entry.path)-1; i++ {
		seg := entry.path[i]
		child, ok := parent.byKey[seg]
		if !ok || !child.isRec || child.record == nil {
			return false
		}
		parent = child.record
	}

	key := entry.path[len(entry.path)-1]
	if parent.byKey == nil {
		parent.byKey = make(map[string]*fieldBuilder)
	}
	if _, dup := parent.byKey[key]; dup {
		return false
	}

	if entry.observed.IsRecord() {
		fb := &fieldBuilder{
			key:    key,
			isRec:  true,
			record: &recordBuilder{},
		}
		parent.byKey[key] = fb
		parent.fields = append(parent.fields, fb)
		return true
	}

	val, ok := entry.observed.LeafValue()
	if !ok {
		return false
	}
	fb := &fieldBuilder{
		key:  key,
		leaf: val,
	}
	parent.byKey[key] = fb
	parent.fields = append(parent.fields, fb)
	return true
}

func (rb *recordBuilder) build() lkal.Record {
	if len(rb.fields) == 0 {
		return lkal.Record{}
	}
	fields := make([]lkal.Field, len(rb.fields))
	for i, fb := range rb.fields {
		if fb.isRec {
			fields[i] = lkal.Field{
				Key:   fb.key,
				Value: fb.record.build(),
			}
		} else {
			fields[i] = lkal.Field{
				Key:   fb.key,
				Value: fb.leaf,
			}
		}
	}
	return lkal.Record{Fields: fields}
}
