package observation_test

import (
	"slices"
	"testing"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/observation"
)

func recordKeys(rec lkal.Record) []string {
	keys := make([]string, len(rec.Fields))
	for i, f := range rec.Fields {
		keys[i] = f.Key
	}
	return keys
}

func assertFieldOrderMatches(t *testing.T, got, want lkal.Record) {
	t.Helper()
	if !slices.Equal(recordKeys(got), recordKeys(want)) {
		t.Fatalf("field order mismatch: got %v, want %v", recordKeys(got), recordKeys(want))
	}
	for i := range want.Fields {
		wSub, wIsRec := want.Fields[i].Value.(lkal.Record)
		gSub, gIsRec := got.Fields[i].Value.(lkal.Record)
		if wIsRec != gIsRec {
			t.Fatalf("field %q record kind mismatch: got %T, want %T", want.Fields[i].Key, got.Fields[i].Value, want.Fields[i].Value)
		}
		if wIsRec {
			assertFieldOrderMatches(t, gSub, wSub)
		}
	}
}

func TestReconstructRecord_RoundTripAndFieldOrder(t *testing.T) {
	src := `@lkal "0.1"

z_last = "hello"
service "web" {
  port = 8080
  ratio = 0.50
  enabled = true
  mode = .rolling-update
  memory = 512Mi
  upstream = &service/api
  tags = ["prod", "edge"]
  empty_tags = []
}
"a/b" {
  "with space" = -42
  "" = "empty-key"
}
service "api" {
  second = 2
  first = 1
}
a_first =
  \\line1
  \\line2
`
	f, err := lkal.Parse("target.lkal", []byte(src))
	if err != nil {
		t.Fatalf("lkal.Parse failed: %v", err)
	}
	want := f.Data()

	// Include absent queryPaths to confirm Absent entries do not pollute the rebuilt Record.
	snap, err := observation.ObserveFile(
		f,
		model.MustParsePath("/missing/deep/path"),
		model.MustParsePath("/service/web/nonexistent"),
	)
	if err != nil {
		t.Fatalf("ObserveFile failed: %v", err)
	}

	got, ok := observation.ReconstructRecord(snap)
	if !ok {
		t.Fatalf("expected ReconstructRecord to succeed")
	}
	if !lkal.Equal(got, want) {
		t.Fatalf("reconstructed record differs from parsed record:\ngot:  %#v\nwant: %#v", got, want)
	}
	assertFieldOrderMatches(t, got, want)

	// Cloned snapshot preserves whole-file status and observed field order.
	clonedGot, ok := observation.ReconstructRecord(snap.Clone())
	if !ok {
		t.Fatalf("expected ReconstructRecord on Clone to succeed")
	}
	if !lkal.Equal(clonedGot, want) {
		t.Fatalf("reconstructed cloned record differs from parsed record")
	}
	assertFieldOrderMatches(t, clonedGot, want)

	// Mutating a returned List/Ref must not mutate the underlying snapshot.
	svcRec := got.Fields[1].Value.(lkal.Record)
	webRec := svcRec.Fields[0].Value.(lkal.Record)
	tags := webRec.Fields[6].Value.(lkal.List)
	tags[0] = lkal.String("mutated")
	fresh, ok := observation.ReconstructRecord(snap)
	if !ok || !lkal.Equal(fresh, want) {
		t.Fatalf("mutating reconstructed List affected snapshot")
	}
}

func TestReconstructRecord_EmptyRecords(t *testing.T) {
	t.Run("empty root file", func(t *testing.T) {
		f, err := lkal.Parse("empty.lkal", []byte("@lkal \"0.1\"\n### empty\n"))
		if err != nil {
			t.Fatalf("lkal.Parse failed: %v", err)
		}
		snap, err := observation.ObserveFile(f, model.MustParsePath("/absent/leaf"))
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		got, ok := observation.ReconstructRecord(snap)
		if !ok {
			t.Fatalf("expected ok=true for empty root file observation")
		}
		if !lkal.Equal(got, f.Data()) || len(got.Fields) != 0 {
			t.Fatalf("expected empty root record, got %#v", got)
		}
	})

	t.Run("preserves top-level and nested empty records", func(t *testing.T) {
		src := `@lkal "0.1"
empty_top {}
outer {
  inner_empty {}
  leaf = 1
  deeper {
    nested_empty {}
  }
}
`
		f, err := lkal.Parse("empty-recs.lkal", []byte(src))
		if err != nil {
			t.Fatalf("lkal.Parse failed: %v", err)
		}
		snap, err := observation.ObserveFile(
			f,
			model.MustParsePath("/empty_top/missing"),
			model.MustParsePath("/outer/inner_empty/missing"),
		)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		got, ok := observation.ReconstructRecord(snap)
		if !ok {
			t.Fatalf("expected ok=true for file with empty records")
		}
		if !lkal.Equal(got, f.Data()) {
			t.Fatalf("reconstructed record differs:\ngot:  %#v\nwant: %#v", got, f.Data())
		}
		assertFieldOrderMatches(t, got, f.Data())
	})
}

func TestReconstructRecord_BailOut(t *testing.T) {
	baseFile, err := lkal.Parse("base.lkal", []byte("@lkal \"0.1\"\na {\n  b = 1\n}\n"))
	if err != nil {
		t.Fatalf("lkal.Parse failed: %v", err)
	}

	t.Run("nil snapshot", func(t *testing.T) {
		if _, ok := observation.ReconstructRecord(nil); ok {
			t.Fatalf("expected ok=false for nil snapshot")
		}
	})

	t.Run("empty partial NewSnapshot is not whole-file", func(t *testing.T) {
		snap := observation.NewSnapshot()
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false for empty NewSnapshot")
		}
	})

	t.Run("populated partial NewSnapshot is not whole-file", func(t *testing.T) {
		snap := observation.NewSnapshot()
		snap.Set(model.MustParsePath("/a"), observation.PresentRecord())
		snap.Set(model.MustParsePath("/a/b"), observation.MustPresentLeaf(lkal.Int(1)))
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false for partial NewSnapshot")
		}
	})

	t.Run("Opaque node from ObserveRecord heterogeneous list", func(t *testing.T) {
		snap := observation.ObserveRecord(lkal.Record{
			Fields: []lkal.Field{
				{Key: "ok", Value: lkal.Int(1)},
				{Key: "bad", Value: lkal.List{lkal.Int(1), lkal.String("two")}},
			},
		})
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false when snapshot contains Opaque node")
		}
	})

	t.Run("Opaque node injected into whole-file snapshot", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/a/opaque"), observation.PresentOpaque("unrepresentable"))
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false when Opaque node is present")
		}
	})

	t.Run("Unknown node injected into whole-file snapshot", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/a/unreadable"), observation.UnknownObserved("permission denied"))
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false when Unknown node is present")
		}
	})

	t.Run("invalid UTF-8 key skipped during ObserveRecord", func(t *testing.T) {
		snap := observation.ObserveRecord(lkal.Record{
			Fields: []lkal.Field{
				{Key: string([]byte{0xff}), Value: lkal.Int(1)},
			},
		})
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false when ObserveRecord skipped an invalid UTF-8 key")
		}
	})

	t.Run("inconsistent parent overwritten to Leaf while child remains Present", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/a"), observation.MustPresentLeaf(lkal.Int(99)))
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false when Present child has non-Record ancestor")
		}
	})

	t.Run("overwriting existing leaf with different value clears wholeFile", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/a/b"), observation.MustPresentLeaf(lkal.Int(2)))
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false after overwriting existing leaf with a different value")
		}
	})

	t.Run("overwriting existing leaf with Absent clears wholeFile", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/a/b"), observation.AbsentObserved())
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false after overwriting existing leaf with Absent")
		}
	})

	t.Run("recording new non-Absent entry after construction clears wholeFile", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/a/c"), observation.MustPresentLeaf(lkal.Int(2)))
		if _, ok := observation.ReconstructRecord(snap); ok {
			t.Fatalf("expected ok=false after adding new non-Absent observation")
		}
	})

	t.Run("recording Absent for new path or identical existing entry keeps wholeFile", func(t *testing.T) {
		snap, err := observation.ObserveFile(baseFile)
		if err != nil {
			t.Fatalf("ObserveFile failed: %v", err)
		}
		snap.Set(model.MustParsePath("/missing/new"), observation.AbsentObserved())
		snap.Set(model.MustParsePath("/a/b"), observation.MustPresentLeaf(lkal.Int(1)))
		got, ok := observation.ReconstructRecord(snap)
		if !ok {
			t.Fatalf("expected ok=true after recording Absent for new path and identical existing leaf")
		}
		if !lkal.Equal(got, baseFile.Data()) {
			t.Fatalf("reconstructed record differs:\ngot:  %#v\nwant: %#v", got, baseFile.Data())
		}
	})
}
