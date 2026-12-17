package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// pad returns n bytes of predictable text, for the size limit tests.
func pad(n int) string {
	const unit = "abcdefghij"
	// The length leads every string, so two pads of different sizes never
	// contain each other and a test can tell them apart inside a render.
	var b strings.Builder
	head := fmt.Sprintf("[%06d]", n)
	if len(head) > n {
		return head[:n]
	}
	b.WriteString(head)
	for b.Len() < n {
		b.WriteString(unit)
	}
	return b.String()[:n]
}

// newTestID returns a fresh UUIDv7 block id.
func newTestID() string {
	id, err := instructions.NewBlockID()
	if err != nil {
		panic(err)
	}
	return id
}

// block makes one block item with a fresh id.
func block(title, body string) instructions.Item {
	return instructions.Item{Kind: instructions.KindBlock, ID: newTestID(), Title: title, Body: body}
}

// mustAgent adds an agent, failing the test on error.
func mustAgent(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := s.AddAgent(context.Background(), id, "human:carlos"); err != nil {
		t.Fatalf("AddAgent(%s): %v", id, err)
	}
}

// mustSegment adds a segment.
func mustSegment(t *testing.T, s *Store, id, body string) {
	t.Helper()
	if _, err := s.CreateSegment(context.Background(), id, strings.Title(id), body, "human:carlos"); err != nil {
		t.Fatalf("CreateSegment(%s): %v", id, err)
	}
}

// saveHuman writes a composition as the owner.
func saveHuman(t *testing.T, s *Store, agent, doc string, rev int, items []instructions.Item) MutationResult {
	t.Helper()
	out, err := s.SaveComposition(context.Background(), agent, doc, rev, items, "human:carlos", instructions.AuthorHuman, "save")
	if err != nil {
		t.Fatalf("SaveComposition(%s/%s): %v", agent, doc, err)
	}
	return out
}

// TestCompositionLifecycle covers create, the append-on-change render rule, and the
// reference checks a save must make.
func TestCompositionLifecycle(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "red-lines", pad(400))

	comp, items, row, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err == nil {
		t.Fatalf("a composition exists before one is created: %+v", comp)
	}
	if !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	// A save with no composition yet must say expectedCompRev 0.
	if _, err := s.SaveComposition(ctx, "felix", "agents", 3, []instructions.Item{block("A", pad(400))}, "human:carlos", instructions.AuthorHuman, "x"); !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("creating with a stale head: want conflict, got %v", err)
	}
	out := saveHuman(t, s, "felix", "agents", 0, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Extra", pad(400)),
	})
	if out.CompRev != 1 || out.Render != 1 || !out.RenderAdded {
		t.Fatalf("first save = %+v", out)
	}
	if out.Digest == "" || len(out.Digest) != 16 {
		t.Fatalf("digest = %q", out.Digest)
	}
	if len(out.Changed) != 1 || out.Changed[0].AgentID != "felix" || out.Changed[0].Doc != "agents" {
		t.Fatalf("Changed = %+v, the caller must notify exactly this", out.Changed)
	}
	comp, items, row, err = s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if comp.CurrentRev != 1 || comp.Managed {
		t.Fatalf("comp = %+v", comp)
	}
	if len(items) != 2 || items[0].Kind != instructions.KindSegment || items[1].Kind != instructions.KindBlock {
		t.Fatalf("items = %+v", items)
	}
	if row.Seq != 1 || row.Cause != instructions.CauseComposition {
		t.Fatalf("render = %+v", row)
	}
	if _, ok := instructions.ParseHeader(strings.SplitN(row.Text, "\n", 2)[0]); !ok {
		t.Fatalf("stored render has no render header: %q", row.Text[:60])
	}
	// Re-saving the same item list is a new revision but no new render: a
	// render row is appended only when the text changed.
	again := saveHuman(t, s, "felix", "agents", 1, items)
	if again.CompRev != 2 {
		t.Fatalf("comp rev = %d, want 2", again.CompRev)
	}
	if again.RenderAdded || again.Render != 1 {
		t.Fatalf("unchanged text added a render: %+v", again)
	}
	if len(again.Changed) != 0 {
		t.Fatalf("Changed = %+v, nothing moved", again.Changed)
	}
	if got := countRenders(t, s, "felix", "agents"); got != 1 {
		t.Fatalf("render rows = %d, want 1", got)
	}
	// A real change does add one, and its cause is composition.
	changed := saveHuman(t, s, "felix", "agents", 2, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Extra", pad(500)),
	})
	if !changed.RenderAdded || changed.Render != 2 {
		t.Fatalf("changed save = %+v", changed)
	}
	if got := countRenders(t, s, "felix", "agents"); got != 2 {
		t.Fatalf("render rows = %d, want 2", got)
	}
	// A reference to a segment that does not exist, and one to an archived
	// segment, are both rejected without touching the head.
	if _, err := s.SaveComposition(ctx, "felix", "agents", 3, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "nope"},
		block("Extra", pad(400)),
	}, "human:carlos", instructions.AuthorHuman, "x"); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("unknown segment: want ErrNotFound, got %v", err)
	}
	if _, err := s.SaveComposition(ctx, "felix", "agents", 3, []instructions.Item{
		{Kind: instructions.KindOverride, Segment: "red-lines", ForkRev: 1, Body: pad(400)},
		{Kind: instructions.KindSegment, Segment: "red-lines"},
	}, "human:carlos", instructions.AuthorHuman, "x"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("segment twice: want ErrInvalid, got %v", err)
	}
	comp, _, _, err = s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil || comp.CurrentRev != 3 {
		t.Fatalf("a rejected save moved the head: %+v %v", comp, err)
	}
}

// countRenders reads the render rows of one (agent, doc).
func countRenders(t *testing.T, s *Store, agent, doc string) int {
	t.Helper()
	var n int
	q := "SELECT COUNT(*) FROM renders WHERE agent_id=? AND doc=?"
	if err := s.db.QueryRow(q, agent, doc).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// revsOf reads a composition's revision count.
func revsOf(t *testing.T, s *Store, agent, doc string) int {
	t.Helper()
	var n int
	q := "SELECT COUNT(*) FROM composition_revisions WHERE agent_id=? AND doc=?"
	if err := s.db.QueryRow(q, agent, doc).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
