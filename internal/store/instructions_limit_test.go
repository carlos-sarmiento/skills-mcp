package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// TestRenderSizeLimits is the size-limit gate. A save whose render breaks
// a size limit is rejected whole, and so is a segment update that would push any plain
// follower over its limit, even a follower the caller never mentioned.
// The inclusive boundary is checked too: exactly the limit is allowed.
func TestRenderSizeLimits(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	// Exact limit is fine: pad leaves room for the header and the join.
	head := 90 // the header line plus its newline
	justRight := pad(instructions.AgentsMax - head)
	if _, err := s.SaveComposition(ctx, "felix", "agents", 0, []instructions.Item{block("A", justRight)}, "human:carlos", instructions.AuthorHuman, "x"); err != nil {
		t.Fatalf("a render of exactly the limit was rejected: %v", err)
	}
	_, err := s.SaveComposition(ctx, "felix", "agents", 1, []instructions.Item{block("A", justRight+"x")}, "human:carlos", instructions.AuthorHuman, "x")
	if !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("one byte over the limit: want ErrLimit, got %v", err)
	}
	var le *instructions.LimitError
	if !errors.As(err, &le) || len(le.Violations) != 1 {
		t.Fatalf("want one violation, got %v", err)
	}
	if le.Violations[0].Agent != "felix" || le.Violations[0].Doc != "agents" {
		t.Fatalf("offender = %+v", le.Violations[0])
	}
	comp, _, _, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil || comp.CurrentRev != 1 {
		t.Fatalf("the rejected save moved the head: %+v %v", comp, err)
	}
	// Below the minimum body: a composition is never delivered as a stub.
	if _, err := s.SaveComposition(ctx, "felix", "agents", 1, []instructions.Item{block("A", "tiny")}, "human:carlos", instructions.AuthorHuman, "x"); !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("tiny body: want ErrLimit, got %v", err)
	}
	// A body over the per-body cap is rejected before anything is stored.
	if _, err := s.CreateSegment(ctx, "huge", "Huge", pad(instructions.BodyMax+1), "human:carlos"); !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("oversized segment: want ErrLimit, got %v", err)
	}
	// A persona doc is measured in UTF-16 units, not bytes. 16001 units of
	// U+00A9 (2 bytes each) is under 32768 bytes but over the persona cap.
	wide := strings.Repeat(string(rune(0xA9)), instructions.PersonaMax+1)
	if _, err := s.SaveComposition(ctx, "felix", "soul", 0, []instructions.Item{block("A", wide+pad(300))}, "human:carlos", instructions.AuthorHuman, "x"); !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("persona over the code-unit cap: want ErrLimit, got %v", err)
	}
	// Limits over followers: felix and oli both follow red-lines. A new revision
	// that would push oli over the cap is rejected whole, and felix's own
	// revision of the segment is unaffected by that rejection.
	mustSegment(t, s, "red-lines", pad(400))
	fItems := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	}
	saveHuman(t, s, "oli", "agents", 0, fItems)
	// felix gets an independent composition of its own at the same size.
	saveHuman(t, s, "felix", "agents", 1, fItems)
	// The follower render is the new body, a blank line, the 400-byte Keep block,
	// its newline and the header, so anything above 32274 breaks the cap.
	big := pad(instructions.AgentsMax - head - 300)
	_, err = s.UpdateSegment(ctx, "red-lines", 1, "Red lines", big, "human:carlos")
	if !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("follower breach: want ErrLimit, got %v", err)
	}
	var le2 *instructions.LimitError
	if !errors.As(err, &le2) || len(le2.Violations) != 2 {
		t.Fatalf("want both offenders, got %v", err)
	}
	for _, v := range le2.Violations {
		if v.Doc != "agents" {
			t.Errorf("offender %+v is not an agents render", v)
		}
	}
	// The whole write rolled back: the segment is still at revision 1 and
	// neither follower gained a render row.
	seg := segmentRev(t, s, "red-lines")
	if seg != 1 {
		t.Fatalf("segment rev = %d after a rejected update, want 1", seg)
	}
	if n := countRenders(t, s, "oli", "agents"); n != 1 {
		t.Fatalf("oli render rows = %d, want 1", n)
	}
	// A follower that holds an override is not affected by a segment update,
	// so oli's own override body still governs its render.
	if _, err := s.EditSegmentOverride(ctx, "oli", "agents", 1, "red-lines", 1, pad(500), "agent:oli", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatalf("EditSegmentOverride: %v", err)
	}
	before := countRenders(t, s, "oli", "agents")
	if _, err := s.UpdateSegment(ctx, "red-lines", 1, "Red lines", pad(600), "human:carlos"); err != nil {
		t.Fatalf("UpdateSegment with an override holder: %v", err)
	}
	if after := countRenders(t, s, "oli", "agents"); after != before {
		t.Fatalf("override holder gained a render: %d to %d", before, after)
	}
	// felix, the only plain follower, did move.
	if after := countRenders(t, s, "felix", "agents"); after != 3 {
		t.Fatalf("felix render rows = %d, want 3", after)
	}
}

// TestLimitPersonaTotalAcrossFollowers covers this case: when one
// segment update re-renders several persona docs of the same agent, the
// combined persona cap must count every planned size together, not each one against
// its siblings' old renders.
func TestLimitPersonaTotalAcrossFollowers(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "voice", pad(400))
	withSeg := func(n int) []instructions.Item {
		return []instructions.Item{{Kind: instructions.KindSegment, Segment: "voice"}, block("Own", pad(n))}
	}
	// About 39,100 units in all, under the 40,000 combined cap.
	saveHuman(t, s, "felix", "soul", 0, withSeg(13000))
	saveHuman(t, s, "felix", "user", 0, withSeg(13000))
	saveHuman(t, s, "felix", "identity", 0, []instructions.Item{block("Own", pad(12000))})
	// +700 per follower. Each alone against its siblings' old sizes stays
	// under the cap; together they go about 400 over.
	_, err := s.UpdateSegment(ctx, "voice", 1, "Voice", pad(1100), "human:carlos")
	if !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("combined persona breach across two followers: want ErrLimit, got %v", err)
	}
	var le *instructions.LimitError
	if !errors.As(err, &le) || len(le.Violations) != 2 {
		t.Fatalf("want one total violation per planned persona doc, got %v", err)
	}
	for _, v := range le.Violations {
		if v.Kind != instructions.KindTotal || v.Size <= instructions.PersonaTotalMax {
			t.Errorf("violation %+v is not a combined-total breach", v)
		}
	}
	if seg := segmentRev(t, s, "voice"); seg != 1 {
		t.Fatalf("segment rev = %d after a rejected update, want 1", seg)
	}
	for _, doc := range []string{"soul", "user"} {
		if n := countRenders(t, s, "felix", doc); n != 1 {
			t.Fatalf("%s render rows = %d after a rejected update, want 1", doc, n)
		}
	}
	// A smaller step that keeps the sum under the cap still goes through.
	if _, err := s.UpdateSegment(ctx, "voice", 1, "Voice", pad(500), "human:carlos"); err != nil {
		t.Fatalf("an update that keeps the combined total under the cap: %v", err)
	}
}

// segmentRev reads a segment's current revision.
func segmentRev(t *testing.T, s *Store, id string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT current_rev FROM segments WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAgentShrinkGuard is the shrink guard: an agent save that
// would cut the rendered body by more than half is refused and needs a human.
// A human save, a revert and a promote may all cut, so the owner is never stuck.
func TestAgentShrinkGuard(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	big := []instructions.Item{block("A", pad(4000)), block("B", pad(4000)), block("C", pad(4000))}
	saveHuman(t, s, "felix", "agents", 0, big)
	// An agent save that keeps just over half is allowed. prevBody is three
	// blocks of 4000 joined by a blank line, so 12002; half of that is 6001.
	half := []instructions.Item{block("A", pad(3100)), block("B", pad(3100)), block("C", pad(100))}
	if _, err := s.SaveComposition(ctx, "felix", "agents", 1, half, "agent:felix", instructions.AuthorAgent, "trim"); err != nil {
		t.Fatalf("a save that keeps just over half was refused: %v", err)
	}
	// An agent save that cuts to a quarter is refused.
	small := []instructions.Item{block("A", pad(900))}
	_, err := s.SaveComposition(ctx, "felix", "agents", 2, small, "agent:felix", instructions.AuthorAgent, "cut")
	if !errors.Is(err, instructions.ErrShrink) {
		t.Fatalf("want ErrShrink, got %v", err)
	}
	// The refusal needs a note that says so, so the agent can tell the owner.
	if !strings.Contains(err.Error(), "human") {
		t.Errorf("shrink error should say a human must save it: %v", err)
	}
	// The same cut by the owner goes through: the shrink guard covers agents, not the owner.
	if _, err := s.SaveComposition(ctx, "felix", "agents", 2, small, "human:carlos", instructions.AuthorHuman, "I cut it"); err != nil {
		t.Fatalf("a human cut was refused: %v", err)
	}
	// A revert is always available, even though it lands on an even smaller
	// revision than the one just refused.
	tinier := []instructions.Item{block("A", pad(400))}
	if _, err := s.SaveComposition(ctx, "felix", "agents", 3, tinier, "human:carlos", instructions.AuthorHuman, "smaller"); err != nil {
		t.Fatalf("human save of a smaller revision: %v", err)
	}
	if _, err := s.RevertComposition(ctx, "felix", "agents", 4, 1, "back to the big one", "human:carlos"); err != nil {
		t.Fatalf("revert across a big shrink: %v", err)
	}
	// An agent note is required, because the note is how the owner learns why.
	same := []instructions.Item{block("A", pad(500))}
	if _, err := s.SaveComposition(ctx, "felix", "agents", 5, same, "agent:felix", instructions.AuthorAgent, ""); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("an agent save with no note: want ErrInvalid, got %v", err)
	}
}
