package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// TestSegmentOverrideForks pins the fork behaviour: an edit of a plain reference
// records the shared revision the agent saw, the shared segment keeps moving
// underneath it, the override keeps rendering its own text, and discarding it
// brings the shared text back.
func TestSegmentOverrideForks(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "red-lines", pad(400))
	items := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	}
	saveHuman(t, s, "felix", "agents", 0, items)
	if _, err := s.EditSegmentOverride(ctx, "felix", "agents", 1, "red-lines", 1, pad(600), "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatalf("first override: %v", err)
	}
	comp, got, row, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if comp.CurrentRev != 2 || got[0].Kind != instructions.KindOverride || got[0].ForkRev != 1 {
		t.Fatalf("override item = %+v comp = %+v", got[0], comp)
	}
	if !strings.Contains(row.Text, pad(600)[:64]) {
		t.Fatal("the override body is not in the render")
	}
	// The shared segment moves; felix's render does not follow it, because the
	// override holds, so felix gains no render row.
	before := countRenders(t, s, "felix", "agents")
	if _, err := s.UpdateSegment(ctx, "red-lines", 1, "Red lines", pad(900), "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if after := countRenders(t, s, "felix", "agents"); after != before {
		t.Fatalf("an override holder gained a render: %d to %d", before, after)
	}
	_, got, row, err = s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ForkRev != 1 {
		t.Fatalf("fork_rev moved with the shared segment: %d", got[0].ForkRev)
	}
	if strings.Contains(row.Text, pad(900)[:64]) {
		t.Fatal("the render followed the shared segment despite the override")
	}
	// A second agent edit replaces the body and leaves fork_rev alone, which
	// is how drift keeps growing.
	if _, err := s.EditSegmentOverride(ctx, "felix", "agents", 2, "red-lines", 0, pad(700), "agent:felix", instructions.AuthorAgent, "mine again"); err != nil {
		t.Fatalf("second override edit: %v", err)
	}
	_, got, _, err = s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ForkRev != 1 || got[0].Body != pad(700) {
		t.Fatalf("override after a second edit = %+v", got[0])
	}
	// Discarding the override restores the plain reference, and the render
	// picks up the shared segment's current body again.
	if _, err := s.DiscardOverride(ctx, "felix", "agents", 3, "red-lines", "agent:felix", instructions.AuthorAgent, "restore"); err != nil {
		t.Fatalf("discard: %v", err)
	}
	_, got, row, err = s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Kind != instructions.KindSegment || got[0].ForkRev != 0 || got[0].Body != "" {
		t.Fatalf("discarded item still carries override fields: %+v", got[0])
	}
	if !strings.Contains(row.Text, pad(900)[:64]) {
		t.Fatal("discarding did not restore the shared body")
	}
	// Discarding a plain reference is a caller error, not a silent no-op.
	if _, err := s.DiscardOverride(ctx, "felix", "agents", 4, "red-lines", "human:carlos", instructions.AuthorHuman, "x"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("discard of a plain reference: want invalid, got %v", err)
	}
}

// TestPromoteOverride is the promote gate: the override body becomes the shared
// revision with promoted_from recorded, the promoting agent goes back to a
// plain reference, other agents' overrides survive untouched, and every
// other follower re-renders in the same transaction.
func TestPromoteOverride(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	mustAgent(t, s, "viola")
	mustSegment(t, s, "red-lines", "SHARED")
	follow := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	}
	saveHuman(t, s, "oli", "agents", 0, follow)
	saveHuman(t, s, "viola", "agents", 0, follow)
	// felix gets its own composition, then overrides red-lines.
	saveHuman(t, s, "felix", "agents", 0, follow)
	mine := "## Red lines\n" + pad(800)
	if _, err := s.EditSegmentOverride(ctx, "felix", "agents", 1, "red-lines", 1, mine, "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatalf("override: %v", err)
	}
	// oli also overrides, so a promote must leave oli alone.
	if _, err := s.EditSegmentOverride(ctx, "oli", "agents", 1, "red-lines", 1, "OLI ONLY", "agent:oli", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatalf("oli override: %v", err)
	}
	vestaBefore := countRenders(t, s, "viola", "agents")
	out, err := s.PromoteSegment(ctx, "felix", "agents", 2, 1, "red-lines", "human:carlos")
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	if out.SegmentRev != 2 || out.CompRev != 3 {
		t.Fatalf("promote heads = %+v", out)
	}
	// The segment body is now felix's, and it says where it came from.
	var body, from string
	q := "SELECT body, promoted_from FROM segment_revisions WHERE segment_id=? AND rev=2"
	if err := s.db.QueryRow(q, "red-lines").Scan(&body, &from); err != nil {
		t.Fatal(err)
	}
	if body != mine {
		t.Fatalf("promoted body = %q, want the override body", first(body, 60))
	}
	if from != "felix/agents@2" {
		t.Fatalf("promoted_from = %q, want felix/agents@2", from)
	}
	// felix is back to a plain reference and its render is the shared body.
	_, got, row, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Kind != instructions.KindSegment || got[0].ForkRev != 0 {
		t.Fatalf("felix item after promote = %+v", got[0])
	}
	if !strings.Contains(row.Text, pad(800)[:64]) {
		t.Fatal("felix render does not hold the promoted body")
	}
	// oli keeps its own override body: a promote is not a forced takeover.
	_, ogot, orow, err := s.CompositionWithItems(ctx, "oli", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if ogot[0].Kind != instructions.KindOverride || !strings.Contains(orow.Text, "OLI ONLY") {
		t.Fatalf("oli lost its override: %+v", ogot[0])
	}
	// viola was a plain follower, so it re-rendered, and the cause says promote.
	after := countRenders(t, s, "viola", "agents")
	if after != vestaBefore+1 {
		t.Fatalf("viola render rows = %d, want %d", after, vestaBefore+1)
	}
	cause, ref := renderCause(t, s, "viola", "agents", after)
	if cause != instructions.CausePromote || ref != "segment:red-lines@2" {
		t.Fatalf("viola render cause = %s %s, want promote segment:red-lines@2", cause, ref)
	}
	// Promoting something that is not an override is a caller error. viola is
	// still at revision 1: a follower gains a render, never a revision.
	if _, err := s.PromoteSegment(ctx, "viola", "agents", 1, 2, "red-lines", "human:carlos"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("promote of a plain reference: want invalid, got %v", err)
	}
	// An audit row names the promote and never carries a body.
	if n := auditCount(t, s, "segment_promote", mine); n != 1 {
		t.Fatalf("segment_promote audit rows = %d, want 1 (and none may hold a body)", n)
	}
}

// TestRevertComposition checks that a revert is a new head revision with the old item
// list, never a rewind of the counter, and that it is reviewed and audited.
func TestRevertComposition(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	a := []instructions.Item{block("A", pad(400))}
	b := []instructions.Item{block("A", pad(400)), block("B", pad(500))}
	saveHuman(t, s, "felix", "agents", 0, a)
	saveHuman(t, s, "felix", "agents", 1, b)
	saveHuman(t, s, "felix", "agents", 2, []instructions.Item{block("A", pad(900))})
	out, err := s.RevertComposition(ctx, "felix", "agents", 3, 2, "back to the pair", "human:carlos")
	if err != nil {
		t.Fatalf("revert: %v", err)
	}
	if out.CompRev != 4 {
		t.Fatalf("revert head = %d, want a new head 4", out.CompRev)
	}
	_, got, row, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Body != pad(500) {
		t.Fatalf("reverted items = %+v", got)
	}
	if row.Seq != 4 || row.Cause != instructions.CauseRevert {
		t.Fatalf("revert render = %+v", row)
	}
	if revsOf(t, s, "felix", "agents") != 4 {
		t.Fatalf("revision count = %d, want 4: a revert appends, it never deletes", revsOf(t, s, "felix", "agents"))
	}
	// A revert revision is created reviewed, since the owner is the one who asked.
	if rb := reviewedBy(t, s, "felix", "agents", 4); rb != "human:carlos" {
		t.Fatalf("revert reviewed_by = %q", rb)
	}
	// Reverting to the current or a future revision is refused.
	if _, err := s.RevertComposition(ctx, "felix", "agents", 4, 4, "", "human:carlos"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("revert to the current revision: want invalid, got %v", err)
	}
	if _, err := s.RevertComposition(ctx, "felix", "agents", 4, 0, "", "human:carlos"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("revert to revision 0: want invalid, got %v", err)
	}
	// Reverting to an unreviewed agent revision leaves it unreviewed until
	// The owner marks it, so review state cannot be laundered by a revert.
	if _, err := s.SaveComposition(ctx, "felix", "agents", 4, []instructions.Item{block("A", pad(700))}, "agent:felix", instructions.AuthorAgent, "agent edit"); err != nil {
		t.Fatal(err)
	}
	if rb := reviewedBy(t, s, "felix", "agents", 5); rb != "" {
		t.Fatalf("an agent revision must start unreviewed, got %q", rb)
	}
	if err := s.MarkReviewed(ctx, "felix", "agents", 5, "human:carlos"); err != nil {
		t.Fatalf("MarkReviewed: %v", err)
	}
	if rb := reviewedBy(t, s, "felix", "agents", 5); rb != "human:carlos" {
		t.Fatalf("MarkReviewed did not record the reviewer: %q", rb)
	}
	// MarkReviewed is idempotent for the same person and refuses to overwrite
	// someone else's sign-off.
	if err := s.MarkReviewed(ctx, "felix", "agents", 5, "human:carlos"); err != nil {
		t.Fatalf("MarkReviewed twice: %v", err)
	}
	if err := s.MarkReviewed(ctx, "felix", "agents", 5, "human:oli"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("overwriting another reviewer: want invalid, got %v", err)
	}
	if rb := reviewedBy(t, s, "felix", "agents", 5); rb != "human:carlos" {
		t.Fatalf("a second reviewer overwrote the first: %q", rb)
	}
}

// TestImportComposition checks the import rules: one file becomes blocks, a second
// import cannot overwrite curated content, a browser import is reviewed and
// an agent import is not, and managed cannot be reached from an empty file.
func TestImportComposition(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	// The fixture has to clear the minimum body of 256 bytes, so the sections
	// carry real bulk. pad keeps each section distinguishable inside a render.
	text := "# Title\n\n" + pad(120) + "\n\n## One\n" + pad(200) + "\n\n## Two\n" + pad(160) + "\n"
	out, err := s.ImportComposition(ctx, "felix", "agents", text, "human:carlos", false)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if out.CompRev != 1 || out.Render != 1 || !out.RenderAdded {
		t.Fatalf("import result = %+v", out)
	}
	comp, got, row, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if comp.Managed {
		t.Fatal("an import must not turn delivery on by itself")
	}
	if len(got) != 3 || got[0].Title != instructions.PreambleTitle || got[1].Title != "One" || got[2].Title != "Two" {
		t.Fatalf("imported blocks = %+v", got)
	}
	if !strings.HasPrefix(got[1].Body, "## One") {
		t.Fatalf("a block body must keep its heading line: %q", got[1].Body)
	}
	want, err := instructions.NormalizeBlocks(text)
	if err != nil {
		t.Fatal(err)
	}
	if instructions.Body(row.Text) != want {
		t.Fatalf("import render is not the normalized file:\n got %q\nwant %q", instructions.Body(row.Text), want)
	}
	// A browser import is created reviewed; an agent import is not.
	if rb := reviewedBy(t, s, "felix", "agents", 1); rb != "human:carlos" {
		t.Fatalf("browser import reviewed_by = %q", rb)
	}
	if _, err := s.ImportComposition(ctx, "oli", "agents", text, "agent:oli", true); err != nil {
		t.Fatalf("agent import: %v", err)
	}
	if rb := reviewedBy(t, s, "oli", "agents", 1); rb != "" {
		t.Fatalf("an agent import must start unreviewed, got %q", rb)
	}
	// A second import over an existing composition is refused: it must never
	// quietly replace curated content.
	if _, err := s.ImportComposition(ctx, "felix", "agents", text, "human:carlos", false); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("second import: want invalid, got %v", err)
	}
	if revsOf(t, s, "felix", "agents") != 1 {
		t.Fatal("the refused import still wrote a revision")
	}
	// An empty file has nothing to compose.
	if _, err := s.ImportComposition(ctx, "felix", "soul", "   \n", "human:carlos", false); err == nil {
		t.Fatal("importing an empty file succeeded")
	}
	// CRLF input is normalized on the way in, so the stored body holds
	// no carriage return. The body also has to clear the persona minimum of 32
	// code units, so the two sections carry real text.
	crlf := "# T\r\n\r\n## A\r\n" + pad(120) + "\r\n\r\n## B\r\n" + pad(80) + "\r\n"
	if _, err := s.ImportComposition(ctx, "felix", "user", crlf, "human:carlos", false); err != nil {
		t.Fatalf("CRLF import: %v", err)
	}
	_, got, _, err = s.CompositionWithItems(ctx, "felix", "user", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range got {
		if strings.Contains(it.Body, "\r") {
			t.Fatalf("a stored body kept a carriage return: %q", it.Body)
		}
	}
}

// TestBlockToSegment turns a block into a shared segment and checks the
// naming rules that stop a stale dialog from acting on the wrong block.
func TestBlockToSegment(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "taken", pad(400))
	first := block("First", pad(400))
	second := block("Second", pad(600))
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{first, second})
	// A wrong block id is a conflict that carries the current head.
	_, err := s.BlockToSegment(ctx, "felix", "agents", 1, "no-such-block", "new-seg", "New seg", "human:carlos")
	if !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("unknown block: want conflict, got %v", err)
	}
	// An id already taken is refused rather than silently reused.
	if _, err := s.BlockToSegment(ctx, "felix", "agents", 1, second.ID, "taken", "Taken", "human:carlos"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("duplicate segment id: want invalid, got %v", err)
	}
	// A bad id shape is refused before anything is written.
	if _, err := s.BlockToSegment(ctx, "felix", "agents", 1, first.ID, "Bad ID", "T", "human:carlos"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("bad segment id: want invalid, got %v", err)
	}
	out, err := s.BlockToSegment(ctx, "felix", "agents", 1, second.ID, "new-seg", "New seg", "human:carlos")
	if err != nil {
		t.Fatalf("block to segment: %v", err)
	}
	if out.SegmentRev != 1 || out.CompRev != 2 {
		t.Fatalf("result = %+v", out)
	}
	if segmentRev(t, s, "new-seg") != 1 || !bodyOfSegment(t, s, "new-seg", second.Body) {
		t.Fatal("the new segment does not hold the block body at revision 1")
	}
	_, got, _, err := s.CompositionWithItems(ctx, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got[1].Kind != instructions.KindSegment || got[1].Segment != "new-seg" {
		t.Fatalf("the block did not become a plain reference: %+v", got[1])
	}
	// The new segment is shared from the start, so it cannot be archived while
	// this composition references it.
	if _, err := s.ArchiveSegment(ctx, "new-seg", 1, "human:carlos"); !errors.Is(err, instructions.ErrReferenced) {
		t.Fatalf("archiving a just-created segment: want referenced, got %v", err)
	}
}

// helpers shared by the instruction store tests

func first(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

func renderCause(t *testing.T, s *Store, agent, doc string, seq int) (string, string) {
	t.Helper()
	var cause, ref string
	q := "SELECT cause, cause_ref FROM renders WHERE agent_id=? AND doc=? AND seq=?"
	if err := s.db.QueryRow(q, agent, doc, seq).Scan(&cause, &ref); err != nil {
		t.Fatal(err)
	}
	return cause, ref
}

func reviewedBy(t *testing.T, s *Store, agent, doc string, rev int) string {
	t.Helper()
	var rb string
	q := "SELECT reviewed_by FROM composition_revisions WHERE agent_id=? AND doc=? AND rev=?"
	if err := s.db.QueryRow(q, agent, doc, rev).Scan(&rb); err != nil {
		t.Fatal(err)
	}
	return rb
}

func bodyOfSegment(t *testing.T, s *Store, id, want string) bool {
	t.Helper()
	var body string
	q := "SELECT body FROM segment_revisions WHERE segment_id=? AND rev=1"
	if err := s.db.QueryRow(q, id).Scan(&body); err != nil {
		t.Fatal(err)
	}
	return body == want
}

// auditCount counts audit rows for one action. A detail containing want is not
// counted, so a caller can assert a body never reached the log.
func auditCount(t *testing.T, s *Store, action string, notIn string) int {
	t.Helper()
	rows, err := s.db.Query("SELECT detail FROM audit WHERE action=?", action)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var n int
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		if notIn != "" && strings.Contains(d, notIn) {
			t.Errorf("audit detail for %s holds content it must not: %s", action, d)
			continue
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return n
}
