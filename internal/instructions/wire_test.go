package instructions

import (
	"encoding/json"
	"testing"
	"time"
)

// The wire keys are part of the contract: docs/browser-api.md and the web
// client both name them, and the browser reads them with no code generation
// between the two. A field that loses its tag marshals as its Go name, which
// reads fine in the Go tests and silently returns PromotedFrom where the UI
// expects promoted_from. These tests pin the keys so that cannot happen again.
func TestWireKeys(t *testing.T) {
	cases := []struct {
		name string
		val  any
		want []string
	}{
		{"SegmentRevision", SegmentRevision{CreatedAt: time.Unix(0, 0).UTC()},
			[]string{"segment_id", "rev", "body", "author", "promoted_from", "created_at"}},
		{"Diff", Diff{Lines: []DiffLine{{Kind: "+", Line: 1, Text: "x"}}},
			[]string{"from_seq", "to_seq", "equal", "additions", "deletions", "lines", "text"}},
		{"DiffLine", DiffLine{}, []string{"kind", "line", "text"}},
		{"RenderRow", RenderRow{CreatedAt: time.Unix(0, 0).UTC()},
			[]string{"agent_id", "doc", "seq", "comp_rev", "cause", "cause_ref", "text", "digest", "size", "created_at"}},
		{"LimitViolation", LimitViolation{Segment: "red-lines"},
			[]string{"agent", "doc", "segment", "size", "limit", "kind", "unit"}},
	}
	for _, c := range cases {
		raw, err := json.Marshal(c.val)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s unmarshal: %v", c.name, err)
		}
		for _, k := range c.want {
			if _, ok := got[k]; !ok {
				t.Errorf("%s: key %q missing from %s", c.name, k, raw)
			}
		}
		for k := range got {
			// Anything with a capital letter is an untagged Go field name.
			for i := 0; i < len(k); i++ {
				if k[i] >= 'A' && k[i] <= 'Z' {
					t.Errorf("%s: key %q is a Go field name, not a wire key", c.name, k)
					break
				}
			}
		}
	}
}

// Item answers for itself (Render and the store both rely on that), so its
// keys are pinned here rather than by the caller that embeds it.
func TestItemWireKeys(t *testing.T) {
	raw, err := json.Marshal(Item{Kind: KindOverride, Segment: "red-lines", Body: "b", ForkRev: 2})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"kind", "segment", "body", "fork_rev"} {
		if _, ok := got[k]; !ok {
			t.Errorf("override item: key %q missing from %s", k, raw)
		}
	}
	// A segment reference must not carry the override and block fields, or the
	// UI cannot tell an empty body from a plain reference.
	plain, err := json.Marshal(Item{Kind: KindSegment, Segment: "red-lines"})
	if err != nil {
		t.Fatal(err)
	}
	var pm map[string]json.RawMessage
	if err := json.Unmarshal(plain, &pm); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"body", "fork_rev", "id", "title"} {
		if _, ok := pm[k]; ok {
			t.Errorf("plain reference carries %q in %s", k, plain)
		}
	}
}
