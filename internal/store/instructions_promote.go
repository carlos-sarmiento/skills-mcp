package store

import (
	"context"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// segmentRefAt names a segment revision, for a cause_ref such as
// segment:red-lines@7.
func segmentRefAt(id string, rev int) string {
	return fmt.Sprintf("%s@%d", instructions.SegmentRef(id), rev)
}

// ---------------------------------------------------------------------------
// Promote, block-to-segment, revert and review (D16, D20, D21, D22)
// ---------------------------------------------------------------------------

// PromoteSegment takes an agent's override body and makes it the shared
// segment revision, then turns that agent's item back into a plain reference
// (D20). Both heads the caller based the write on are required and compared
// (D18). The new segment revision records promoted_from as
// <agent>/<doc>@<comp_rev>, the only place that link is kept.
//
// Every other plain follower is re-rendered in the same transaction, and any
// limit breach rejects the whole write (D16). Other agents' overrides are left
// alone, which is what keeps D19 and D20 from fighting.
func (s *Store) PromoteSegment(ctx context.Context, agent, doc string, expectedCompRev, expectedSegmentRev int, segment, by string) (MutationResult, error) {
	var out MutationResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	comp, items, err := s.txLoadComposition(ctx, tx, agent, doc, expectedCompRev)
	if err != nil {
		return out, err
	}
	idx := itemIndex(items, segment)
	if idx < 0 {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, Msg: instructions.SegmentRef(segment) + " is not in this composition"}
	}
	if items[idx].Kind != instructions.KindOverride {
		return out, fmt.Errorf("%w: %s is not an override in %s/%s, so there is nothing to promote", instructions.ErrInvalid, instructions.SegmentRef(segment), agent, doc)
	}
	seg, ok, err := s.txSegmentHead(ctx, tx, segment)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(segment))
	}
	if seg.Archived {
		return out, fmt.Errorf("%w: %s is archived", instructions.ErrArchived, instructions.SegmentRef(segment))
	}
	if seg.Rev != expectedSegmentRev {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, WantSegments: map[string]int{segment: expectedSegmentRev}, Segments: map[string]int{segment: seg.Rev}}
	}
	body := items[idx].Body
	if err := instructions.ValidateBody(body); err != nil {
		return out, err
	}
	if vs := instructions.CheckBody(instructions.SegmentRef(segment), body); len(vs) > 0 {
		return out, limitErr(vs)
	}
	promotedFrom := compRef(agent, doc, comp.CurrentRev)
	newSegRev := seg.Rev + 1
	res, err := tx.ExecContext(ctx, "UPDATE segments SET current_rev=? WHERE id=? AND current_rev=?", newSegRev, segment, seg.Rev)
	if err != nil {
		return out, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, WantSegments: map[string]int{segment: expectedSegmentRev}, Segments: map[string]int{segment: seg.Rev}, Msg: "the segment moved while promoting"}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO segment_revisions(segment_id,rev,body,author,promoted_from,created_at) VALUES(?,?,?,?,?,?)", segment, newSegRev, body, by, promotedFrom, now()); err != nil {
		return out, err
	}
	next := make([]instructions.Item, len(items))
	copy(next, items)
	next[idx] = instructions.Item{Kind: instructions.KindSegment, Segment: segment}
	compRev := comp.CurrentRev + 1
	note := "promote " + instructions.SegmentRef(segment) + " to revision " + fmt.Sprintf("%d", newSegRev)
	p, err := s.txApplyComposition(ctx, tx, agent, doc, compRev, next, by, instructions.AuthorPromote, note, instructions.CausePromote, segmentRefAt(segment, newSegRev), true)
	if err != nil {
		return out, err
	}
	out.CompRev = compRev
	out.SegmentRev = newSegRev
	if err := s.txFinish(ctx, tx, &out, p); err != nil {
		return out, err
	}
	followers, err := s.txRenderFollowers(ctx, tx, segment, instructions.CausePromote, segmentRefAt(segment, newSegRev))
	if err != nil {
		return out, err
	}
	out.Changed = append(out.Changed, followers...)
	if err := s.auditTx(ctx, tx, by, "segment_promote", map[string]any{"segment": segment, "rev": newSegRev, "from": promotedFrom, "comp_rev": compRev, "size": len(body), "followers": len(followers)}); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	return out, nil
}
