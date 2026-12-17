package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// TestConflictOnStaleHeads is the optimistic-concurrency gate. A write based on a stale
// head changes nothing and answers with the heads that are current now, in the
// shape docs/browser-api.md documents.
func TestConflictOnStaleHeads(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "red-lines", pad(400))
	items := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	}
	saveHuman(t, s, "felix", "agents", 0, items)
	// Stale composition head: the second save wins, the third is a conflict.
	saveHuman(t, s, "felix", "agents", 1, items)
	_, err := s.SaveComposition(ctx, "felix", "agents", 1, items, "human:carlos", instructions.AuthorHuman, "stale")
	if !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("stale comp head: want conflict, got %v", err)
	}
	var ce *instructions.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("want a ConflictError, got %v", err)
	}
	if ce.CompRev != 2 || ce.WantCompRev != 1 {
		t.Fatalf("heads in the payload: current %d, sent %d", ce.CompRev, ce.WantCompRev)
	}
	if revsOf(t, s, "felix", "agents") != 2 {
		t.Fatalf("a conflicted save added a revision")
	}
	// A stale segment head on an override edit: someone else moved the
	// segment after the agent read it, so the fork would be wrong.
	if _, err := s.UpdateSegment(ctx, "red-lines", 1, "Red lines", pad(500), "human:carlos"); err != nil {
		t.Fatal(err)
	}
	_, err = s.EditSegmentOverride(ctx, "felix", "agents", 2, "red-lines", 1, pad(600), "agent:felix", instructions.AuthorAgent, "mine")
	if !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("stale segment head: want conflict, got %v", err)
	}
	if !errors.As(err, &ce) || ce.Segments["red-lines"] != 2 || ce.WantSegments["red-lines"] != 1 {
		t.Fatalf("segment heads in the payload: %v / %v", ce.Segments, ce.WantSegments)
	}
	if _, ok := ce.Segments["red-lines"]; !ok {
		t.Fatal("the conflict must carry the current segment head")
	}
	// A stale segment head on a promote is refused the same way, and neither
	// the segment nor the composition moved.
	if _, err := s.EditSegmentOverride(ctx, "felix", "agents", 2, "red-lines", 2, pad(700), "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatal(err)
	}
	_, err = s.PromoteSegment(ctx, "felix", "agents", 2, 1, "red-lines", "human:carlos")
	if !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("promote with a stale segment head: want conflict, got %v", err)
	}
	if segmentRev(t, s, "red-lines") != 2 {
		t.Fatalf("a conflicted promote appended a segment revision")
	}
	comp, got, _, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil || comp.CurrentRev != 3 {
		t.Fatalf("comp = %+v %v", comp, err)
	}
	if got[0].Kind != instructions.KindOverride || got[0].ForkRev != 2 {
		t.Fatalf("a conflicted promote changed the item list: %+v", got[0])
	}
}

// TestArchiveRefusedWhileReferenced is the reference gate: a segment any composition still
// references cannot be archived, in plain or override form, and the refusal
// names the references so the owner knows what to fix.
func TestArchiveRefusedWhileReferenced(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	mustSegment(t, s, "red-lines", pad(400))
	mustSegment(t, s, "unused", pad(400))
	items := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	}
	saveHuman(t, s, "felix", "agents", 0, items)
	saveHuman(t, s, "oli", "identity", 0, []instructions.Item{
		{Kind: instructions.KindOverride, Segment: "red-lines", ForkRev: 1, Body: pad(400)},
		block("Keep", pad(400)),
	})
	_, err := s.ArchiveSegment(ctx, "red-lines", 1, "human:carlos")
	if !errors.Is(err, instructions.ErrReferenced) {
		t.Fatalf("archiving a referenced segment: want referenced, got %v", err)
	}
	if !strings.Contains(err.Error(), "felix/agents") || !strings.Contains(err.Error(), "oli/identity") {
		t.Fatalf("the refusal must name both references: %v", err)
	}
	if segArchived(t, s, "red-lines") {
		t.Fatal("a refused archive still archived the segment")
	}
	// An unreferenced segment archives and unarchives cleanly.
	if _, err := s.ArchiveSegment(ctx, "unused", 1, "human:carlos"); err != nil {
		t.Fatalf("archive an unused segment: %v", err)
	}
	if !segArchived(t, s, "unused") {
		t.Fatal("archive did not stick")
	}
	if _, err := s.ArchiveSegment(ctx, "unused", 1, "human:carlos"); !errors.Is(err, instructions.ErrArchived) {
		t.Fatalf("archiving twice: want segment_archived, got %v", err)
	}
	if _, err := s.UnarchiveSegment(ctx, "unused", 1, "human:carlos"); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
	if segArchived(t, s, "unused") {
		t.Fatal("unarchive did not clear the flag")
	}
	// Adding or restoring an archived segment is refused, and so is
	// updating one, so an archived segment cannot drift silently.
	if _, err := s.ArchiveSegment(ctx, "unused", 1, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveComposition(ctx, "felix", "agents", 1, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "unused"},
		block("Keep", pad(400)),
	}, "human:carlos", instructions.AuthorHuman, "x")
	if !errors.Is(err, instructions.ErrArchived) {
		t.Fatalf("adding an archived segment: want segment_archived, got %v", err)
	}
	if _, err := s.UpdateSegment(ctx, "unused", 1, "Unused", pad(500), "human:carlos"); !errors.Is(err, instructions.ErrArchived) {
		t.Fatalf("updating an archived segment: want segment_archived, got %v", err)
	}
	// Once nothing references red-lines it archives. Dropping felix's item and
	// discarding oli's override is what frees it.
	saveHuman(t, s, "felix", "agents", 1, []instructions.Item{block("Keep", pad(500))})
	if _, err := s.DiscardOverride(ctx, "oli", "identity", 1, "red-lines", "human:carlos", instructions.AuthorHuman, "done"); err != nil {
		t.Fatal(err)
	}
	saveHuman(t, s, "oli", "identity", 2, []instructions.Item{block("Keep", pad(500))})
	if _, err := s.ArchiveSegment(ctx, "red-lines", 1, "human:carlos"); err != nil {
		t.Fatalf("archiving an unreferenced segment: %v", err)
	}
}

func segArchived(t *testing.T, s *Store, id string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT archived_at FROM segments WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n != 0
}

// TestManagedNeedsValidRender and TestDeleteAgentKeepsInstructionHistory are the two guards that decide whether
// an agent is served at all and whether it can be removed.
func TestManagedNeedsValidRender(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	// No composition at all: managed cannot be turned on.
	if _, err := s.SetManaged(ctx, "felix", "agents", true, 0, "human:carlos"); !errors.Is(err, instructions.ErrEmptyComposition) {
		t.Fatalf("managed with no composition: want empty_composition, got %v", err)
	}
	// A composition whose render is inside the size limits can be managed.
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("A", pad(400))})
	if _, err := s.SetManaged(ctx, "felix", "agents", true, 1, "human:carlos"); err != nil {
		t.Fatalf("managed with a good render: %v", err)
	}
	comp, _, _, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil || !comp.Managed {
		t.Fatalf("managed did not stick: %+v %v", comp, err)
	}
	// Turning it off always works, even for a composition that has drifted
	// out of limits: an agent must never be trapped by its own content.
	if _, err := s.SetManaged(ctx, "felix", "agents", false, 1, "human:carlos"); err != nil {
		t.Fatalf("managed off: %v", err)
	}
	// A stale head is a conflict, like every other write.
	if _, err := s.SetManaged(ctx, "felix", "agents", true, 9, "human:carlos"); !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("managed with a stale head: want conflict, got %v", err)
	}
}

func TestDeleteAgentKeepsInstructionHistory(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	mustSegment(t, s, "red-lines", pad(400))
	// An agent with no instructions deletes as before.
	if err := s.RemoveAgent(ctx, "oli"); err != nil {
		t.Fatalf("RemoveAgent with no history: %v", err)
	}
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "red-lines"}})
	if err := s.RemoveAgent(ctx, "felix"); !errors.Is(err, instructions.ErrInstructionHistory) {
		t.Fatalf("RemoveAgent with history: want instruction_history, got %v", err)
	}
	if _, _, _, err := s.CompositionWithItems(ctx, "felix", "agents", 0); err != nil {
		t.Fatalf("the guard destroyed the history it protects: %v", err)
	}
	if n := countRenders(t, s, "felix", "agents"); n != 1 {
		t.Fatalf("render rows = %d after a refused delete, want 1", n)
	}
	// An unknown agent is still not_found, not instruction_history.
	if err := s.RemoveAgent(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveAgent of an unknown agent: want not_found, got %v", err)
	}
}
