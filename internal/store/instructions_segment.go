package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Segments (D15, D16, D21)
// ---------------------------------------------------------------------------

// CreateSegment adds a segment with revision 1. The body is normalized per
// D27 and rejected over D15's body limit.
func (s *Store) CreateSegment(ctx context.Context, id, title, body, by string) (MutationResult, error) {
	var out MutationResult
	b, err := checkSegmentInput(id, title, body)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := s.txCreateSegment(ctx, tx, id, title, b, by, false); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	out.SegmentRev = 1
	return out, nil
}

// checkSegmentInput validates a segment id, title and body and returns the
// body normalized per D27.
func checkSegmentInput(id, title, body string) (string, error) {
	if err := instructions.ValidateSegmentID(id); err != nil {
		return "", err
	}
	if err := instructions.ValidateTitle(title); err != nil {
		return "", err
	}
	b, err := instructions.Normalize(body)
	if err != nil {
		return "", err
	}
	if err := instructions.ValidateBody(b); err != nil {
		return "", err
	}
	if vs := instructions.CheckBody(instructions.SegmentRef(id), b); len(vs) > 0 {
		return "", limitErr(vs)
	}
	return b, nil
}

// txCreateSegment inserts revision 1 of a new segment. b is already
// normalized and checked. global marks it as a rule for every agent's
// AGENTS.md (share_instruction).
func (s *Store) txCreateSegment(ctx context.Context, tx *sql.Tx, id, title, b, by string, global bool) error {
	g := 0
	if global {
		g = 1
	}
	if _, ok, err := s.txSegmentHead(ctx, tx, id); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("%w: %s already exists; pick another id or edit it instead", instructions.ErrInvalid, instructions.SegmentRef(id))
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO segments(id,title,current_rev,archived_at,created_at,global) VALUES(?,?,?,0,?,?)", id, title, 1, now(), g); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO segment_revisions(segment_id,rev,body,author,promoted_from,created_at) VALUES(?,?,?,?,?,?)", id, 1, b, by, "", now()); err != nil {
		return err
	}
	return s.auditTx(ctx, tx, by, "segment_create", map[string]any{"segment": id, "rev": 1, "size": len(b), "global": global})
}

// UpdateSegment appends a revision to a segment after its expected head
// (D18), then re-renders every plain follower inside the same transaction and
// rejects the whole write when any one render breaks a limit (D16). Zero rows
// survive a rejection. An archived segment cannot be updated, and an override
// holder is not a follower, so its render does not move (D19).
func (s *Store) UpdateSegment(ctx context.Context, id string, expectedRev int, title, body, by string) (MutationResult, error) {
	var out MutationResult
	if err := instructions.ValidateTitle(title); err != nil {
		return out, err
	}
	b, err := instructions.Normalize(body)
	if err != nil {
		return out, err
	}
	if err := instructions.ValidateBody(b); err != nil {
		return out, err
	}
	if vs := instructions.CheckBody(instructions.SegmentRef(id), b); len(vs) > 0 {
		return out, limitErr(vs)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	newRev, changed, err := s.txUpdateSegment(ctx, tx, id, expectedRev, title, b, by)
	if err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	out.SegmentRev = newRev
	out.Changed = changed
	return out, nil
}

// txUpdateSegment is UpdateSegment inside the caller's transaction. b is
// already normalized and checked.
func (s *Store) txUpdateSegment(ctx context.Context, tx *sql.Tx, id string, expectedRev int, title, b, by string) (int, []ChangedDoc, error) {
	seg, ok, err := s.txSegmentHead(ctx, tx, id)
	if err != nil {
		return 0, nil, err
	}
	if !ok {
		return 0, nil, fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(id))
	}
	if seg.Archived {
		return 0, nil, fmt.Errorf("%w: cannot update %s", instructions.ErrArchived, instructions.SegmentRef(id))
	}
	if seg.Rev != expectedRev {
		return 0, nil, &instructions.ConflictError{Segments: map[string]int{id: seg.Rev}, WantSegments: map[string]int{id: expectedRev}}
	}
	newRev := seg.Rev + 1
	res, err := tx.ExecContext(ctx, "UPDATE segments SET title=?, current_rev=? WHERE id=? AND current_rev=?", title, newRev, id, expectedRev)
	if err != nil {
		return 0, nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, nil, &instructions.ConflictError{Segments: map[string]int{id: seg.Rev}, WantSegments: map[string]int{id: expectedRev}, Msg: "the segment moved while saving"}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO segment_revisions(segment_id,rev,body,author,promoted_from,created_at) VALUES(?,?,?,?,?,?)", id, newRev, b, by, "", now()); err != nil {
		return 0, nil, err
	}
	ref := fmt.Sprintf("%s@%d", instructions.SegmentRef(id), newRev)
	changed, err := s.txRenderFollowers(ctx, tx, id, instructions.CauseSegment, ref)
	if err != nil {
		return 0, nil, err
	}
	if err := s.auditTx(ctx, tx, by, "segment_update", map[string]any{"segment": id, "rev": newRev, "size": len(b), "followers": len(changed)}); err != nil {
		return 0, nil, err
	}
	return newRev, changed, nil
}

// ArchiveSegment sets archived_at, and refuses while any composition's current
// revision references the segment in any form, managed or not, listing the
// references (D21).
func (s *Store) ArchiveSegment(ctx context.Context, id string, expectedRev int, by string) (MutationResult, error) {
	var out MutationResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	seg, ok, err := s.txSegmentHead(ctx, tx, id)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(id))
	}
	if seg.Archived {
		return out, fmt.Errorf("%w: %s is already archived", instructions.ErrArchived, instructions.SegmentRef(id))
	}
	if seg.Rev != expectedRev {
		return out, &instructions.ConflictError{Segments: map[string]int{id: seg.Rev}, WantSegments: map[string]int{id: expectedRev}}
	}
	comps, err := s.txCurrentComps(ctx, tx)
	if err != nil {
		return out, err
	}
	if refs := anyReferences(comps, id); len(refs) > 0 {
		return out, fmt.Errorf("%w: %s is referenced by %s", instructions.ErrReferenced, instructions.SegmentRef(id), strings.Join(refs, ", "))
	}
	if _, err := tx.ExecContext(ctx, "UPDATE segments SET archived_at=? WHERE id=?", now(), id); err != nil {
		return out, err
	}
	if err := s.auditTx(ctx, tx, by, "segment_archive", map[string]any{"segment": id, "rev": seg.Rev}); err != nil {
		return out, err
	}
	out.SegmentRev = seg.Rev
	return out, tx.Commit()
}

// UnarchiveSegment clears archived_at. Re-archiving follows D21 again.
func (s *Store) UnarchiveSegment(ctx context.Context, id string, expectedRev int, by string) (MutationResult, error) {
	var out MutationResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	seg, ok, err := s.txSegmentHead(ctx, tx, id)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(id))
	}
	if seg.Rev != expectedRev {
		return out, &instructions.ConflictError{Segments: map[string]int{id: seg.Rev}, WantSegments: map[string]int{id: expectedRev}}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE segments SET archived_at=0 WHERE id=?", id); err != nil {
		return out, err
	}
	if err := s.auditTx(ctx, tx, by, "segment_unarchive", map[string]any{"segment": id, "rev": seg.Rev}); err != nil {
		return out, err
	}
	out.SegmentRev = seg.Rev
	return out, tx.Commit()
}
