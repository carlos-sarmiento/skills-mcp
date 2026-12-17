package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// opsOf decodes an op list from JSON the way the delivery tool does, so a test
// exercises the same parser an agent's arguments go through.
func opsOf(t *testing.T, src string) []instructions.Op {
	t.Helper()
	ops, err := instructions.ParseOps([]byte(src))
	if err != nil {
		t.Fatalf("decode ops %s: %v", src, err)
	}
	return ops
}

// ApplyAgentOps writes every op as one revision, or nothing at all.
func TestApplyAgentOps(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	b1 := block("One", pad(500))
	b2 := block("Two", pad(500))
	out := saveHuman(t, s, "felix", "agents", 0, []instructions.Item{b1, b2})

	ops := opsOf(t, fmt.Sprintf(`[{"op":"add_block","title":"Three","body":"%s","after":"block:%s"},
		{"op":"edit_block","id":"%s","title":"Second"}]`, strings.Repeat("z", 400), b1.ID, b2.ID))
	res, err := s.ApplyAgentOps(ctx, "felix", "agents", out.CompRev, ops, "agent:felix", "reorganise")
	if err != nil {
		t.Fatalf("ApplyAgentOps: %v", err)
	}
	if res.CompRev != 2 || res.Render == 0 || len(res.Digest) != 16 {
		t.Fatalf("result = %+v", res)
	}
	_, items, _, _ := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if len(items) != 3 || items[1].Title != "Three" || items[2].Title != "Second" {
		t.Fatalf("items = %+v", items)
	}
	if items[1].Kind != instructions.KindBlock || items[1].ID == b1.ID || items[1].ID == b2.ID {
		t.Fatalf("add_block reused an id or has the wrong kind: %+v", items[1])
	}

	// edit_segment forks a shared segment; restore_segment drops the fork.
	mustSegment(t, s, "rules", pad(400))
	saveHuman(t, s, "felix", "soul", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "rules"}, block("Self", pad(400))})
	head, err := s.SegmentHeads(ctx, []string{"rules"})
	if err != nil || len(head) != 1 {
		t.Fatalf("SegmentHeads: %v %v", head, err)
	}
	seg := head["rules"]
	fork := fmt.Sprintf(`[{"op":"edit_segment","segment":"rules","shared_rev":%d,"body":"%s"}]`, seg.Rev, strings.Repeat("q", 420))
	res, err = s.ApplyAgentOps(ctx, "felix", "soul", 1, opsOf(t, fork), "agent:felix", "fork it")
	if err != nil {
		t.Fatalf("edit_segment: %v", err)
	}
	_, items, _, _ = s.CompositionWithItems(ctx, "felix", "soul", 0)
	if items[0].Kind != instructions.KindOverride || items[0].ForkRev != seg.Rev {
		t.Fatalf("after the fork: %+v", items[0])
	}
	res, err = s.ApplyAgentOps(ctx, "felix", "soul", res.CompRev,
		opsOf(t, `[{"op":"restore_segment","segment":"rules"}]`), "agent:felix", "undo the fork")
	if err != nil {
		t.Fatalf("restore_segment: %v", err)
	}
	_, items, _, _ = s.CompositionWithItems(ctx, "felix", "soul", 0)
	if items[0].Kind != instructions.KindSegment || items[0].ForkRev != 0 {
		t.Fatalf("after restore: %+v", items[0])
	}

	// A stale composition rev conflicts and writes nothing.
	before := res.CompRev
	stale := fmt.Sprintf(`[{"op":"edit_block","id":"%s","title":"X"}]`, newTestID())
	if _, err := s.ApplyAgentOps(ctx, "felix", "soul", 1, opsOf(t, stale), "agent:felix", "stale"); !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("stale comp_rev = %v, want a conflict", err)
	}
	comp, _, _, _ := s.CompositionWithItems(ctx, "felix", "soul", 0)
	if comp.CurrentRev != before {
		t.Fatalf("the conflict moved current_rev to %d, want %d", comp.CurrentRev, before)
	}
	// A stale shared_rev breaks the fork rule.
	staleSeg := fmt.Sprintf(`[{"op":"edit_segment","segment":"rules","shared_rev":%d,"body":"%s"}]`, seg.Rev+1, strings.Repeat("w", 420))
	if _, err := s.ApplyAgentOps(ctx, "felix", "soul", comp.CurrentRev, opsOf(t, staleSeg), "agent:felix", "stale seg"); !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("stale shared_rev = %v, want a conflict", err)
	}
	// An unknown op, a bad ref, a missing field and an empty list are caller errors.
	for _, bad := range []string{
		`[{"op":"add_segment","segment":"rules"}]`,
		`[{"op":"remove_block","id":"nope"}]`,
		`[{"op":"add_block","title":"x"}]`,
		`[{"op":"move_item","ref":"block:not-a-uuid"}]`,
		fmt.Sprintf(`[{"op":"edit_block","id":"%s"}]`, newTestID()),
		`[]`,
	} {
		// A malformed list is refused either by the op parser or by ValidateOps
		// inside ApplyAgentOps; both are ErrInvalid, and neither may write.
		ops, derr := instructions.ParseOps([]byte(bad))
		if derr != nil && !errors.Is(derr, instructions.ErrInvalid) {
			t.Errorf("parse %s = %v, want ErrInvalid", bad, derr)
			continue
		}
		if derr == nil {
			if _, err := s.ApplyAgentOps(ctx, "felix", "soul", comp.CurrentRev, ops, "agent:felix", "bad"); !errors.Is(err, instructions.ErrInvalid) {
				t.Errorf("apply %s = %v, want ErrInvalid", bad, err)
			}
		}
	}
	if _, err := s.ApplyAgentOps(ctx, "felix", "soul", comp.CurrentRev, opsOf(t, stale), "agent:felix", ""); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("an empty note = %v, want ErrInvalid", err)
	}
	if _, err := s.ApplyAgentOps(ctx, "felix", "soul", comp.CurrentRev, opsOf(t, stale), "agent:felix", strings.Repeat("e", 201)); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("a 201-character note = %v", err)
	}
	if _, err := s.ApplyAgentOps(ctx, "felix", "bogus", 1, opsOf(t, `[{"op":"add_block","title":"x","body":"y"}]`), "agent:felix", "note"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("unknown doc = %v", err)
	}
}

// The shrink guard applies to an agent's own op list: a cut of more than half the body is a
// shrink refusal that writes nothing, while the owner may make the same cut.
func TestApplyAgentOpsShrink(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	big := block("Long", pad(3000))
	small := block("Short", pad(900))
	out := saveHuman(t, s, "felix", "agents", 0, []instructions.Item{big, small})
	cut := fmt.Sprintf(`[{"op":"remove_block","id":"%s"}]`, big.ID)
	if _, err := s.ApplyAgentOps(ctx, "felix", "agents", out.CompRev, opsOf(t, cut), "agent:felix", "cut it"); !errors.Is(err, instructions.ErrShrink) {
		t.Fatalf("a 60 percent cut = %v, want ErrShrink", err)
	}
	comp, items, row, _ := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if comp.CurrentRev != 1 || row.Seq != out.Render || len(items) != 2 {
		t.Fatalf("the refused cut was written: rev %d render %d items %d", comp.CurrentRev, row.Seq, len(items))
	}
	if _, err := s.SaveComposition(ctx, "felix", "agents", 1, []instructions.Item{small}, "human:carlos", instructions.AuthorHuman, "trim"); err != nil {
		t.Fatalf("the human trim failed: %v", err)
	}
}

// The op parser is strict: one op discriminator, exactly the fields that op
// takes, and nothing else.
func TestOpParsing(t *testing.T) {
	for _, bad := range []string{
		`[{}]`,
		`[{"op":"nonsense"}]`,
		`{"op":"add_block","title":"t","body":"b"}`,
		`[{"op":"add_block","title":"x","body":"y","id":"z"}]`,
		`[{"op":"edit_block","id":"x","segment":"y"}]`,
		`[{"op":"edit_segment","segment":"abc123","body":"x"}]`,
		`[{"op":"edit_segment","segment":"abc123","shared_rev":0,"body":"x"}]`,
		`[{"op":"move_item"}]`,
		`[{"op":"restore_segment"}]`,
	} {
		if _, err := instructions.ParseOps([]byte(bad)); !errors.Is(err, instructions.ErrInvalid) {
			t.Errorf("decode %s = %v, want ErrInvalid", bad, err)
		}
	}
	for _, good := range []string{
		`[{"op":"add_block","title":"t","body":"b"}]`,
		`[{"op":"add_block","title":"t","body":"b","after":"segment:abc123"}]`,
		`[{"op":"edit_block","id":"01987a2e-7d9c-7a40-8b1f-9f2f2f2f2f2f","title":"t"}]`,
		`[{"op":"edit_block","id":"01987a2e-7d9c-7a40-8b1f-9f2f2f2f2f2f","body":"b"}]`,
		`[{"op":"remove_block","id":"01987a2e-7d9c-7a40-8b1f-9f2f2f2f2f2f"}]`,
		`[{"op":"move_item","ref":"segment:abc123"}]`,
		`[{"op":"edit_segment","segment":"abc123","shared_rev":3,"body":"b"}]`,
		`[{"op":"restore_segment","segment":"abc123"}]`,
	} {
		if _, err := instructions.ParseOps([]byte(good)); err != nil {
			t.Errorf("decode %s: %v", good, err)
		}
	}
}

// ManagedRenders lists exactly the managed docs that have a render, ReadRender
// answers any stored seq and records the read, and SegmentHeads answers the heads.
func TestDeliveryReads(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "rules", pad(400))
	one := saveHuman(t, s, "felix", "agents", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "rules"}})
	saveHuman(t, s, "felix", "soul", 0, []instructions.Item{block("Self", pad(400))})

	docs, err := s.ManagedRenders(ctx, "felix")
	if err != nil || len(docs) != 0 {
		t.Fatalf("unmanaged docs = %v %v", docs, err)
	}
	if _, err := s.SetManaged(ctx, "felix", "agents", true, 1, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetManaged(ctx, "felix", "soul", true, 1, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	// An agent with no composition at all is served an empty map, not a null.
	mustAgent(t, s, "oli")
	if got, err := s.ManagedRenders(ctx, "oli"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("an agent with no composition = %v %v", got, err)
	}
	docs, err = s.ManagedRenders(ctx, "felix")
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 2 || docs["agents"].Render != one.Render || len(docs["agents"].Digest) != 16 {
		t.Fatalf("managed docs = %+v", docs)
	}
	if got, ok := docs["soul"]; !ok || got.Digest == "" {
		t.Fatalf("soul missing from %+v", docs)
	}
	if got, err := s.ManagedRenders(ctx, "nobody"); err != nil || len(got) != 0 {
		t.Fatalf("an unknown agent = %v %v", got, err)
	}

	text, digest, err := s.ReadRender(ctx, "felix", "agents", one.Render, one.Digest)
	if err != nil || digest != one.Digest || !strings.Contains(text, "agent=felix doc=agents") {
		t.Fatalf("ReadRender = %q %q %v", text, digest, err)
	}
	// A seq addressed with the wrong digest is not that render: no text, and
	// nothing recorded as read, so the stale flag cannot be advanced by a URI
	// that was never real. The error names the digest the row does hold.
	if _, got, err := s.ReadRender(ctx, "felix", "agents", one.Render, strings.Repeat("a", 16)); !errors.Is(err, instructions.ErrNotFound) || got != one.Digest || err == nil && got == "" {
		t.Fatalf("a mismatched digest = %q %v, want not-found and the real digest %q", got, err, one.Digest)
	}
	if seq, err := s.LastRenderRead(ctx, "felix", "identity"); err != nil || seq != 0 {
		t.Fatalf("a refused read recorded %d %v", seq, err)
	}
	if seq, err := s.LastRenderRead(ctx, "felix", "agents"); err != nil || seq != one.Render {
		t.Fatalf("last read = %d %v", seq, err)
	}
	two := saveHuman(t, s, "felix", "agents", one.CompRev, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "rules"}, block("More", pad(400))})
	if two.Render == one.Render {
		t.Fatal("the second save appended no render")
	}
	oldText, oldDigest, err := s.ReadRender(ctx, "felix", "agents", one.Render, one.Digest)
	if err != nil || oldDigest != one.Digest || oldText != text {
		t.Fatalf("the old seq changed: %q %q %v", oldText, oldDigest, err)
	}
	// The record answers the newest seq the agent has seen and never goes back.
	if seq, err := s.LastRenderRead(ctx, "felix", "agents"); err != nil || seq < one.Render {
		t.Fatalf("last read = %d %v", seq, err)
	}
	if _, _, err := s.ReadRender(ctx, "felix", "agents", 9999, one.Digest); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("an absent seq = %v, want ErrNotFound", err)
	}
	if _, _, err := s.ReadRender(ctx, "felix", "identity", 1, one.Digest); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("an absent doc = %v, want ErrNotFound", err)
	}
	if seq, err := s.LastRenderRead(ctx, "felix", "identity"); err != nil || seq != 0 {
		t.Fatalf("an unread doc = %d %v", seq, err)
	}

	head, err := s.SegmentHeads(ctx, []string{"rules", "nope", "rules"})
	if err != nil {
		t.Fatalf("SegmentHeads: %v", err)
	}
	if len(head) != 1 {
		t.Fatalf("SegmentHeads repeated id and unknown id = %+v, want only rules", head)
	}
	if seg := head["rules"]; seg.Rev != 1 || seg.Body == "" || seg.Archived || seg.Title == "" {
		t.Fatalf("SegmentHeads head = %+v", seg)
	}
	if empty, err := s.SegmentHeads(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("SegmentHeads(nil) = %v %v", empty, err)
	}
}

// RenderPreview renders items without writing, and reports what a save would
// produce.
func TestRenderPreview(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "rules", pad(400))
	out := saveHuman(t, s, "felix", "agents", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "rules"}})
	_, items, row, _ := s.CompositionWithItems(ctx, "felix", "agents", 0)
	prev, err := s.RenderPreview(ctx, "felix", "agents", items)
	if err != nil {
		t.Fatalf("RenderPreview: %v", err)
	}
	// A preview of the current items must report the current render; the
	// comparison against a real save below proves it matches a save exactly.
	if prev.Digest != row.Digest {
		t.Fatalf("preview digest %q, want the current digest %q", prev.Digest, row.Digest)
	}
	next := append(append([]instructions.Item{}, items...), block("More", pad(400)))
	p, err := s.RenderPreview(ctx, "felix", "agents", next)
	if err != nil {
		t.Fatalf("preview of the next save: %v", err)
	}
	saved := saveHuman(t, s, "felix", "agents", out.CompRev, next)
	if p.Digest != saved.Digest || p.Size != saved.Size {
		t.Fatalf("preview %+v differs from the save %+v", p, saved)
	}
	if _, err := s.RenderPreview(ctx, "felix", "agents", []instructions.Item{{Kind: instructions.KindSegment, Segment: "ghost"}}); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("a ghost reference = %v, want ErrNotFound", err)
	}
}
