package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// recordRead writes a render_reads row directly. The reader that normally
// upserts it is the delivery layer, which is a later change's scope;
// the status view has to be testable without it.
func recordRead(t *testing.T, s *Store, agent, doc string, seq int, at time.Time) {
	t.Helper()
	_, err := s.db.Exec("INSERT INTO render_reads(agent_id,doc,seq,read_at) VALUES(?,?,?,?) ON CONFLICT(agent_id,doc) DO UPDATE SET seq=excluded.seq, read_at=excluded.read_at",
		agent, doc, seq, at.Unix())
	if err != nil {
		t.Fatal(err)
	}
}

// ageRender moves a render row's created_at into the past, so the stale rule
// can be tested without waiting ten minutes.
func ageRender(t *testing.T, s *Store, agent, doc string, seq int, d time.Duration) {
	t.Helper()
	_, err := s.db.Exec("UPDATE renders SET created_at=? WHERE agent_id=? AND doc=? AND seq=?",
		time.Now().Add(-d).Unix(), agent, doc, seq)
	if err != nil {
		t.Fatal(err)
	}
}

// TestSegmentListCounts pins the two numbers the Segments screen shows: how
// many compositions reference a segment plainly and how many hold an override
// of it. An override holder is not a follower (D19), so the two counts stay
// apart rather than being summed.
func TestSegmentListCounts(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	mustSegment(t, s, "red-lines", "SHARED")
	mustSegment(t, s, "unused", "UNUSED")
	follow := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	}
	saveHuman(t, s, "felix", "agents", 0, follow)
	saveHuman(t, s, "oli", "agents", 0, follow)
	if _, err := s.EditSegmentOverride(ctx, "oli", "agents", 1, "red-lines", 1, "OLI ONLY", "agent:oli", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatal(err)
	}
	page, err := s.Segments(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.NextCursor != "" {
		t.Fatalf("segments = %+v", page)
	}
	var got, unused SegmentRow
	for _, r := range page.Items {
		if r.ID == "red-lines" {
			got = r
		} else {
			unused = r
		}
	}
	// felix plainly, oli by override: one each, and never counted twice.
	if got.References != 1 || got.Overrides != 1 {
		t.Fatalf("red-lines counts = %d plain, %d overrides, want 1 and 1", got.References, got.Overrides)
	}
	if got.Rev != 1 || got.Archived || got.Size != len("SHARED") {
		t.Fatalf("red-lines head = %+v", got)
	}
	if unused.References != 0 || unused.Overrides != 0 {
		t.Fatalf("unused counts = %+v", unused)
	}
	// An archived segment still shows up: the list is how the owner finds it to
	// unarchive it.
	if _, err := s.ArchiveSegment(ctx, "unused", 1, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	after, err := s.Segments(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range after.Items {
		if r.ID == "unused" && !r.Archived {
			t.Fatalf("an archived segment reads as live: %+v", r)
		}
	}
}

// TestSegmentDetailDrift checks what the segment editor needs: the current
// body, every revision newest first, and every override with its drift, which
// is the shared rev minus the fork point.
func TestSegmentDetailDrift(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "red-lines", "V1")
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Keep", pad(400)),
	})
	if _, err := s.EditSegmentOverride(ctx, "felix", "agents", 1, "red-lines", 1, "MINE", "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatal(err)
	}
	// The shared segment moves twice under the override, so drift reaches 2.
	if _, err := s.UpdateSegment(ctx, "red-lines", 1, "Red lines", "V2", "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSegment(ctx, "red-lines", 2, "Red lines", "V3", "human:carlos"); err != nil {
		t.Fatal(err)
	}
	d, err := s.Segment(ctx, "red-lines")
	if err != nil {
		t.Fatal(err)
	}
	if d.Rev != 3 || d.Body != "V3" || d.References != 0 || d.OverrideN != 1 {
		t.Fatalf("segment = %+v", d)
	}
	if len(d.Revisions) != 3 || d.Revisions[0].Rev != 3 || d.Revisions[2].Body != "V1" {
		t.Fatalf("revisions = %+v, want newest first", d.Revisions)
	}
	if len(d.Overrides) != 1 {
		t.Fatalf("overrides = %+v", d.Overrides)
	}
	o := d.Overrides[0]
	if o.Agent != "felix" || o.Doc != "agents" || o.ForkRev != 1 || o.Drift != 2 || o.Body != "MINE" {
		t.Fatalf("override = %+v, want drift 2 from fork 1", o)
	}
	if len(d.Followers) != 0 {
		t.Fatalf("an override holder must not be a follower: %+v", d.Followers)
	}
	// A plain follower is listed, so the editor can say who follows.
	if _, err := s.DiscardOverride(ctx, "felix", "agents", 2, "red-lines", "human:carlos", instructions.AuthorHuman, ""); err != nil {
		t.Fatal(err)
	}
	d, err = s.Segment(ctx, "red-lines")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Followers) != 1 || d.Followers[0].Agent != "felix" || d.References != 1 || d.OverrideN != 0 {
		t.Fatalf("after discard = %+v", d)
	}
	// A stored revision reads back exactly, and a missing one is not found.
	r2, err := s.SegmentBody(ctx, "red-lines", 2)
	if err != nil || r2.Body != "V2" || r2.Rev != 2 {
		t.Fatalf("revision 2 = %+v %v", r2, err)
	}
	if _, err := s.SegmentBody(ctx, "red-lines", 9); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("missing revision: want not found, got %v", err)
	}
	if _, err := s.Segment(ctx, "nope"); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("missing segment: want not found, got %v", err)
	}
}

// TestCompositionRevisionsAndRenders pins the two history lists, including
// D10's rule that a revision which changed no text names no render.
func TestCompositionRevisionsAndRenders(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	items := []instructions.Item{block("A", pad(400))}
	saveHuman(t, s, "felix", "agents", 0, items)
	// Same items again: a new revision, no new render.
	saveHuman(t, s, "felix", "agents", 1, items)
	saveHuman(t, s, "felix", "agents", 2, []instructions.Item{block("A", pad(600))})
	revs, err := s.CompositionRevisions(ctx, "felix", "agents", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(revs.Items) != 3 || revs.Items[0].Rev != 3 || revs.Items[2].Rev != 1 {
		t.Fatalf("revisions = %+v", revs.Items)
	}
	if revs.Items[0].RenderSeq != 2 || revs.Items[1].RenderSeq != 0 || revs.Items[2].RenderSeq != 1 {
		t.Fatalf("render_seq per revision = %d/%d/%d, want 2/0/1 (D10)",
			revs.Items[0].RenderSeq, revs.Items[1].RenderSeq, revs.Items[2].RenderSeq)
	}
	for _, r := range revs.Items {
		if r.Items != 1 || r.AuthorKind != instructions.AuthorHuman || r.ReviewedBy == "" {
			t.Fatalf("revision row = %+v", r)
		}
	}
	renders, err := s.CompositionRenders(ctx, "felix", "agents", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(renders.Items) != 2 || renders.Items[0].Seq != 2 || renders.Items[0].Cause != instructions.CauseComposition {
		t.Fatalf("renders = %+v", renders.Items)
	}
	if renders.Items[0].Digest == "" || renders.Items[0].Size == 0 {
		t.Fatalf("render head = %+v", renders.Items[0])
	}
	// Paging: one per page walks the list and the cursor ends empty.
	p1, err := s.CompositionRenders(ctx, "felix", "agents", "1", "")
	if err != nil || len(p1.Items) != 1 || p1.NextCursor == "" {
		t.Fatalf("page 1 = %+v %v", p1, err)
	}
	p2, err := s.CompositionRenders(ctx, "felix", "agents", "1", p1.NextCursor)
	if err != nil || len(p2.Items) != 1 || p2.NextCursor != "" {
		t.Fatalf("page 2 = %+v %v", p2, err)
	}
	if p1.Items[0].Seq == p2.Items[0].Seq {
		t.Fatal("the cursor repeated a render")
	}
	if _, err := s.CompositionRenders(ctx, "felix", "agents", "0", ""); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("limit 0: want invalid, got %v", err)
	}
	if _, err := s.CompositionRenders(ctx, "felix", "agents", "5", "abc"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("bad cursor: want invalid, got %v", err)
	}
}

// TestRenderDiffComparesStoredRenders checks the diff is over stored text
// (D10), numbers its lines, and 404s on a render that never existed.
func TestRenderDiffComparesStoredRenders(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	fill := block("Filler", pad(400))
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("A", "keep me\nchange me\ntail"), fill})
	saveHuman(t, s, "felix", "agents", 1, []instructions.Item{block("A", "keep me\nchanged\ntail"), fill})
	d, from, to, err := s.RenderDiff(ctx, "felix", "agents", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if d.Equal || d.FromSeq != 1 || d.ToSeq != 2 {
		t.Fatalf("diff heads = %+v", d)
	}
	if d.Additions != 1 || d.Deletions != 1 {
		t.Fatalf("counts = +%d -%d, want 1 and 1: %+v", d.Additions, d.Deletions, d.Lines)
	}
	var plus, minus, kept int
	for _, l := range d.Lines {
		switch l.Kind {
		case "+":
			plus++
			if l.Text != "changed" || l.Line == 0 {
				t.Fatalf("added line = %+v", l)
			}
		case "-":
			minus++
			if l.Text != "change me" {
				t.Fatalf("removed line = %+v", l)
			}
		case " ":
			kept++
		}
	}
	if plus != 1 || minus != 1 || kept < 2 {
		t.Fatalf("hunk = %d context, +%d, -%d", kept, plus, minus)
	}
	if !strings.Contains(d.Text, "+changed") || !strings.Contains(d.Text, "-change me") {
		t.Fatalf("unified text = %q", d.Text)
	}
	// Both stored rows come back, so the UI can show either side whole.
	if from.Text == "" || to.Text == "" || from.Seq != 1 || to.Seq != 2 {
		t.Fatalf("stored rows = %+v %+v", from, to)
	}
	if !strings.HasPrefix(from.Text, "<!-- composed by skills-mcp:") {
		t.Fatal("diff is not over the stored render, header missing (D10)")
	}
	// A diff against itself is equal, and a missing render is not found.
	same, _, _, err := s.RenderDiff(ctx, "felix", "agents", 2, 2)
	if err != nil || !same.Equal || same.Additions != 0 {
		t.Fatalf("self diff = %+v %v", same, err)
	}
	if _, _, _, err := s.RenderDiff(ctx, "felix", "agents", 1, 9); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("missing render: want not found, got %v", err)
	}
}

// TestReviewQueueCarriesDiff pins the queue the Review screen reads: only
// unreviewed revisions, oldest first, each with the diff of the render it
// produced against the render before it, and a count for the tab badge.
func TestReviewQueueCarriesDiff(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	// A human save is created reviewed, so it must not appear.
	// Each body clears D15's 256-byte minimum; only the first line moves.
	body := func(first string) string { return first + "\n" + pad(300) }
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("A", body("one"))})
	if _, err := s.SaveComposition(ctx, "felix", "agents", 1, []instructions.Item{block("A", body("two"))}, "agent:felix", instructions.AuthorAgent, "note one"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveComposition(ctx, "felix", "agents", 2, []instructions.Item{block("A", body("three"))}, "agent:felix", instructions.AuthorAgent, "note two"); err != nil {
		t.Fatal(err)
	}
	// A revision that changed no text still needs reviewing, with no diff.
	if _, err := s.SaveComposition(ctx, "felix", "agents", 3, []instructions.Item{block("A", body("three"))}, "agent:felix", instructions.AuthorAgent, "no change"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReviewCount(ctx); err != nil || n != 3 {
		t.Fatalf("ReviewCount = %d %v, want 3 (a human save is reviewed already)", n, err)
	}
	page, err := s.ReviewQueue(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("queue = %+v", page.Items)
	}
	if page.Items[0].Rev != 2 || page.Items[2].Rev != 4 {
		t.Fatalf("queue order = %d,%d,%d, want oldest first", page.Items[0].Rev, page.Items[1].Rev, page.Items[2].Rev)
	}
	first := page.Items[0]
	if first.Agent != "felix" || first.Doc != "agents" || first.AuthorKind != instructions.AuthorAgent || first.ReviewedBy != "" {
		t.Fatalf("queue row = %+v", first)
	}
	// The render this revision produced follows the human save's render, so
	// one line went each way.
	if first.Diff.Additions != 1 || first.Diff.Deletions != 1 || first.Diff.FromSeq != 1 || first.Diff.ToSeq != 2 {
		t.Fatalf("first entry diff = %+v, want one line each way between renders 1 and 2", first.Diff)
	}
	if first.Size == 0 || first.RenderSeq != 2 {
		t.Fatalf("queue row lacks the render it produced: %+v", first)
	}
	mid := page.Items[1]
	if mid.Diff.Additions != 1 || mid.Diff.Deletions != 1 || mid.Diff.FromSeq != 2 || mid.Diff.ToSeq != 3 {
		t.Fatalf("second diff = %+v, want one line each way between renders 2 and 3", mid.Diff)
	}
	// The no-text-change revision carries an empty diff and no render of its own.
	last := page.Items[2]
	if !last.Diff.Equal || last.RenderSeq != 0 {
		t.Fatalf("unchanged revision = %+v", last)
	}
	// Keeping one drops it out of the queue and the badge.
	if err := s.MarkReviewed(ctx, "felix", "agents", 2, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReviewCount(ctx); err != nil || n != 2 {
		t.Fatalf("ReviewCount after keep = %d %v, want 2", n, err)
	}
	again, err := s.ReviewQueue(ctx, "", "")
	if err != nil || len(again.Items) != 2 || again.Items[0].Rev != 3 {
		t.Fatalf("queue after keep = %+v %v", again.Items, err)
	}
	// A second agent's unreviewed revision joins the same queue.
	saveHuman(t, s, "oli", "agents", 0, []instructions.Item{block("B", body("oli one"))})
	if _, err := s.SaveComposition(ctx, "oli", "agents", 1, []instructions.Item{block("B", body("oli two"))}, "agent:oli", instructions.AuthorAgent, "oli note"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReviewCount(ctx); err != nil || n != 3 {
		t.Fatalf("ReviewCount with a second agent = %d %v, want 3", n, err)
	}
	all, err := s.ReviewQueue(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range all.Items {
		seen[e.Agent] = true
	}
	if !seen["felix"] || !seen["oli"] {
		t.Fatalf("queue agents = %v", seen)
	}
	// A queue entry whose render is the very first one has nothing to compare
	// against, so everything in it reads as added.
	mustAgent(t, s, "viola")
	if _, err := s.SaveComposition(ctx, "viola", "agents", 0, []instructions.Item{block("V", body("viola first"))}, "agent:viola", instructions.AuthorAgent, "first save"); err != nil {
		t.Fatal(err)
	}
	viola, err := s.ReviewQueue(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var v *ReviewEntry
	for i, e := range viola.Items {
		if e.Agent == "viola" {
			v = &viola.Items[i]
		}
	}
	if v == nil {
		t.Fatalf("viola's first save is not in the queue: %+v", viola.Items)
	}
	if v.RenderSeq != 1 || v.Diff.FromSeq != 0 || v.Diff.Deletions != 0 || v.Diff.Additions == 0 {
		t.Fatalf("an entry whose render is the first one = %+v, want all additions with no predecessor", *v)
	}
}

// TestInstructionStatusReadAndStale checks the status row an agent's delivery
// state produces: current render versus what it last read, the limit fields
// the UI needs, and the stale rule.
func TestInstructionStatusReadAndStale(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("A", pad(400))})
	saveHuman(t, s, "oli", "agents", 0, []instructions.Item{block("A", pad(400))})
	// Only felix is managed, so only felix can be stale.
	if _, err := s.SetManaged(ctx, "felix", "agents", true, 1, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	page, err := s.InstructionStatus(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("status = %+v", page.Items)
	}
	var f, o StatusRow
	for _, r := range page.Items {
		if r.Agent == "felix" {
			f = r
		} else {
			o = r
		}
	}
	if !f.Managed || f.Seq != 1 || f.CompRev != 1 || f.Digest == "" || f.Size == 0 {
		t.Fatalf("felix status = %+v", f)
	}
	if f.Unit != "utf8_bytes" || f.Limit != instructions.Max("agents") || f.Warn != instructions.Warn("agents") {
		t.Fatalf("felix limits = %+v", f)
	}
	// Managed, a render exists, and nothing has been read: stale once the
	// agent has had longer than StaleAfter to pick it up. A render that only
	// just became current is not stale yet, so a save does not put every
	// managed agent on the alert board before its sessions can refresh.
	if f.ReadSeq != 0 || !f.ReadAt.IsZero() {
		t.Fatalf("felix should read as never-read: %+v", f)
	}
	if f.Stale {
		t.Fatalf("a render that just became current is not stale yet: %+v", f)
	}
	ageRender(t, s, "felix", "agents", 1, StaleAfter+time.Minute)
	held, err := s.InstructionStatus(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range held.Items {
		if r.Agent == "felix" && !r.Stale {
			t.Fatalf("behind for over ten minutes must read stale: %+v", r)
		}
	}
	if held.Items[0].RenderAt.IsZero() {
		t.Fatal("status must report when the current render was made")
	}
	// Unmanaged and unread is never stale: nothing is expected of that agent.
	if o.Managed || o.Stale {
		t.Fatalf("unmanaged agent should not be stale: %+v", o)
	}
	// Reading the current render clears the flag, even long after it landed.
	recordRead(t, s, "felix", "agents", 1, time.Now().Add(-StaleAfter-time.Minute))
	after, err := s.InstructionStatus(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range after.Items {
		if r.Agent == "felix" && (r.ReadSeq != 1 || r.Stale) {
			t.Fatalf("felix after reading the current render = %+v", r)
		}
	}
	// A render newer than the last read is not stale the instant it lands...
	recordRead(t, s, "felix", "agents", 1, time.Now())
	saveHuman(t, s, "felix", "agents", 1, []instructions.Item{block("A", pad(900))})
	after, err = s.InstructionStatus(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range after.Items {
		if r.Agent == "felix" && (r.Stale || r.Seq != 2 || r.ReadSeq != 1) {
			t.Fatalf("a brand new render must not read stale yet: %+v", r)
		}
	}
	// ...and is stale once the agent has been behind it for StaleAfter.
	ageRender(t, s, "felix", "agents", 2, StaleAfter+time.Minute)
	after, err = s.InstructionStatus(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range after.Items {
		if r.Agent == "felix" && (!r.Stale || r.Seq != 2 || r.ReadSeq != 1) {
			t.Fatalf("felix with an unread newer render = %+v", r)
		}
	}
	// The unreviewed count is per (agent, doc).
	if _, err := s.SaveComposition(ctx, "oli", "agents", 1, []instructions.Item{block("A", pad(500))}, "agent:oli", instructions.AuthorAgent, "agent edit"); err != nil {
		t.Fatal(err)
	}
	after, err = s.InstructionStatus(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range after.Items {
		if r.Agent == "oli" && r.Unreviewed != 1 {
			t.Fatalf("oli unreviewed = %d, want 1", r.Unreviewed)
		}
		if r.Agent == "felix" && r.Unreviewed != 0 {
			t.Fatalf("felix unreviewed = %d, want 0: a human save is reviewed", r.Unreviewed)
		}
	}
	if n, _, err := s.LastRead(ctx, "oli", "agents"); err != nil || n != 0 {
		t.Fatalf("LastRead for a doc never read = %d %v", n, err)
	}
}

// TestPreviewChangesNothing proves the preview path renders exactly what a
// save would, reports D15 trouble instead of throwing it, and writes nothing.
func TestPreviewChangesNothing(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustSegment(t, s, "red-lines", pad(400))
	items := []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Extra", pad(500)),
	}
	out, err := s.Preview(ctx, "felix", "agents", items)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Errors) != 0 || out.Text == "" || out.Seq != 1 || !out.Changed {
		t.Fatalf("preview = %+v", out)
	}
	if !strings.HasPrefix(out.Text, "<!-- composed by skills-mcp: agent=felix doc=agents render=1 digest="+out.Digest) {
		t.Fatalf("preview text lacks the D9 header for the seq it reports: %q", first(out.Text, 120))
	}
	if out.Unit != "utf8_bytes" || out.Limit != instructions.Max("agents") || out.Warn != instructions.Warn("agents") {
		t.Fatalf("preview limits = %+v", out)
	}
	// Nothing was written.
	revs, err := s.CompositionRevisions(ctx, "felix", "agents", "", "")
	if err != nil || len(revs.Items) != 0 {
		t.Fatalf("preview wrote revisions: %+v %v", revs.Items, err)
	}
	if _, _, _, err := s.CompositionWithItems(ctx, "felix", "agents", 0); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("preview created a composition: %v", err)
	}
	if n := countRenders(t, s, "felix", "agents"); n != 0 {
		t.Fatalf("preview wrote %d render rows", n)
	}
	// An oversized body reports a violation instead of failing the request:
	// the UI shows it while the owner types, and the save is what rejects (D16).
	over, err := s.Preview(ctx, "felix", "agents", []instructions.Item{block("Huge", pad(instructions.BodyMax+1))})
	if err != nil {
		t.Fatalf("preview of an oversized body must not fail the request: %v", err)
	}
	if len(over.Violations) == 0 && len(over.Errors) == 0 {
		t.Fatal("an oversized body previewed clean")
	}
	// An unknown segment is an error to display, not a request failure.
	br, err := s.Preview(ctx, "felix", "agents", []instructions.Item{{Kind: instructions.KindSegment, Segment: "nope"}})
	if err != nil || len(br.Errors) == 0 {
		t.Fatalf("preview of an unknown segment = %+v %v", br, err)
	}
	// An unknown doc is a caller error.
	if _, err := s.Preview(ctx, "felix", "bogus", items); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("preview unknown doc: want invalid, got %v", err)
	}
	// The seq preview reports is the one the next save takes, and saving the
	// same items again reads as unchanged (D10).
	saveHuman(t, s, "felix", "agents", 0, items)
	p2, err := s.Preview(ctx, "felix", "agents", items)
	if err != nil || p2.Seq != 2 || p2.Changed {
		t.Fatalf("preview after a save = %+v %v, want seq 2 and unchanged", p2, err)
	}
	p3, err := s.Preview(ctx, "felix", "agents", []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "red-lines"},
		block("Extra", pad(900)),
	})
	if err != nil || !p3.Changed {
		t.Fatalf("preview of a real change = %+v %v", p3, err)
	}
}

// TestCandidatesGroupsSharedBlocks checks the block-to-segment suggestion
// list: only blocks two different agents actually share, and a lone block or a
// within-agent repeat is not a candidate.
func TestCandidatesGroupsSharedBlocks(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "oli")
	mustAgent(t, s, "viola")
	shared := "Always cite the file and line you changed.\n" + pad(300)
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("Cite", shared), block("Only felix", "felix-only text\n"+pad(300))})
	saveHuman(t, s, "oli", "agents", 0, []instructions.Item{block("Cite", shared)})
	// viola shares only the title, which is weaker evidence than a body.
	saveHuman(t, s, "viola", "agents", 0, []instructions.Item{block("Cite", "different body entirely here\n"+pad(310))})
	page, err := s.Candidates(ctx, "agents", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var bodyG []Candidate
	for _, c := range page.Items {
		if c.Reason == "body" {
			bodyG = append(bodyG, c)
		}
	}
	if len(bodyG) != 1 {
		t.Fatalf("body groups = %+v, want exactly the shared block", bodyG)
	}
	g := bodyG[0]
	if g.Agents != 2 || len(g.Items) != 2 || g.Title != "Cite" {
		t.Fatalf("body group = %+v", g)
	}
	agents := map[string]bool{}
	for _, it := range g.Items {
		agents[it.Agent] = true
		if it.BlockID == "" || it.Doc != "agents" {
			t.Fatalf("candidate hit lacks its block: %+v", it)
		}
	}
	if !agents["felix"] || !agents["oli"] {
		t.Fatalf("body group agents = %v", agents)
	}
	// A block only one agent has is never suggested, however distinctive.
	for _, c := range page.Items {
		for _, it := range c.Items {
			if it.Title == "Only felix" {
				t.Fatalf("a one-agent block was suggested: %+v", c)
			}
		}
	}
	// Blocks that only one agent repeats within its own file are not shared
	// content either.
	saveHuman(t, s, "felix", "agents", 1, []instructions.Item{block("Twice", "same text\n"+pad(300)), block("Twice", "same text\n"+pad(300))})
	again, err := s.Candidates(ctx, "agents", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range again.Items {
		for _, it := range c.Items {
			if it.Title == "Twice" && c.Agents < 2 {
				t.Fatalf("a within-agent repeat was suggested: %+v", c)
			}
		}
	}
	// Each doc is searched on its own, and an unknown doc is a caller error.
	if _, err := s.Candidates(ctx, "soul", "", ""); err != nil {
		t.Fatalf("candidates for soul: %v", err)
	}
	if _, err := s.Candidates(ctx, "bogus", "", ""); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("candidates for an unknown doc: want invalid, got %v", err)
	}
}

// TestDiffScript covers the diff helper directly: context runs, several hunks,
// an empty side, and identical text.
func TestDiffScript(t *testing.T) {
	d := instructions.DiffRenders(1, "a\nb\nc\nd\ne\nf\ng\nh", 2, "a\nB\nc\nd\ne\nf\ng\nH")
	if d.Additions != 2 || d.Deletions != 2 {
		t.Fatalf("two changed lines = +%d -%d, want 2 and 2", d.Additions, d.Deletions)
	}
	// Both changes are far apart, so each keeps up to DiffContext neighbours
	// and the middle stays out of the output.
	for _, l := range d.Lines {
		if l.Kind == " " && l.Line > 4 && l.Line < 5 {
			t.Fatalf("unchanged middle leaked into the hunks: %+v", d.Lines)
		}
	}
	if !strings.HasSuffix(d.Text, "\n") {
		t.Fatal("unified text must end with a newline")
	}
	empty := instructions.DiffRenders(0, "", 1, "one\n")
	if empty.Equal || empty.Additions == 0 {
		t.Fatalf("adding to an empty render = %+v", empty)
	}
	same := instructions.DiffRenders(3, "same\n", 4, "same\n")
	if !same.Equal || same.Text != "" || len(same.Lines) != 0 {
		t.Fatalf("identical text = %+v", same)
	}
}
