package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Block to segment, revert, review, reads (D10, D22, D23)
// ---------------------------------------------------------------------------

// BlockToSegment turns one block of an agent's composition into a shared
// segment and replaces the block with a plain reference to it (D22). The new
// segment starts unarchived at revision 1. expectedCompRev is required (D18);
// blockID is matched against the item list, so a stale dialog cannot turn the
// wrong block into a shared segment.
func (s *Store) BlockToSegment(ctx context.Context, agent, doc string, expectedCompRev int, blockID, segmentID, title, by string) (MutationResult, error) {
	var out MutationResult
	if err := instructions.ValidateSegmentID(segmentID); err != nil {
		return out, err
	}
	if err := instructions.ValidateTitle(title); err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	comp, items, err := s.txLoadComposition(ctx, tx, agent, doc, expectedCompRev)
	if err != nil {
		return out, err
	}
	idx := blockIndex(items, blockID)
	if idx < 0 {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, Msg: "block:" + blockID + " is not in this composition"}
	}
	if _, exists, err := s.txSegmentHead(ctx, tx, segmentID); err != nil {
		return out, err
	} else if exists {
		return out, fmt.Errorf("%w: %s already exists; pick another id or edit it instead", instructions.ErrInvalid, instructions.SegmentRef(segmentID))
	}
	body := items[idx].Body
	if err := instructions.ValidateBody(body); err != nil {
		return out, err
	}
	if vs := instructions.CheckBody(instructions.SegmentRef(segmentID), body); len(vs) > 0 {
		return out, limitErr(vs)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO segments(id,title,current_rev,archived_at,created_at) VALUES(?,?,?,0,?)", segmentID, title, 1, now()); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO segment_revisions(segment_id,rev,body,author,promoted_from,created_at) VALUES(?,?,?,?,?,?)", segmentID, 1, body, by, "", now()); err != nil {
		return out, err
	}
	next := make([]instructions.Item, len(items))
	copy(next, items)
	next[idx] = instructions.Item{Kind: instructions.KindSegment, Segment: segmentID}
	out.SegmentRev = 1
	note := "block " + blockID + " became " + instructions.SegmentRef(segmentID)
	res, err := s.txSaveItems(ctx, tx, agent, doc, comp, next, by, instructions.AuthorHuman, note, instructions.CauseComposition, "block_to_segment", map[string]any{"segment": segmentID, "block": blockID})
	if err != nil {
		return res, err
	}
	res.SegmentRev = 1
	return res, nil
}

// RevertComposition creates a new head revision whose item list is an older
// revision's (D22). It never moves the head backwards: revs only grow, the
// author kind is revert, and it is created reviewed, so the audit trail shows
// who rolled the composition back and when. Because D17 exempts a revert, a
// rollback stays available to the owner even when it drops most of a file.
func (s *Store) RevertComposition(ctx context.Context, agent, doc string, expectedCompRev, toRev int, note, by string) (MutationResult, error) {
	var out MutationResult
	if toRev < 1 {
		return out, fmt.Errorf("%w: to_rev must name a revision", instructions.ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	comp, _, err := s.txLoadComposition(ctx, tx, agent, doc, expectedCompRev)
	if err != nil {
		return out, err
	}
	if toRev >= comp.CurrentRev {
		return out, fmt.Errorf("%w: %s/%s is at revision %d, so revision %d is not in the past", instructions.ErrInvalid, agent, doc, comp.CurrentRev, toRev)
	}
	items, err := s.txItems(ctx, tx, agent, doc, toRev)
	if err != nil {
		return out, err
	}
	if note == "" {
		note = "revert to revision " + fmt.Sprintf("%d", toRev)
	}
	return s.txSaveItems(ctx, tx, agent, doc, comp, items, by, instructions.AuthorRevert, note, instructions.CauseRevert, "composition_revert", map[string]any{"to_rev": toRev})
}

// MarkReviewed records that the owner read and accepted one composition
// revision. It is the only update any instruction row ever receives, and it
// refuses a revision already reviewed by someone else, so a second click
// cannot quietly change who signed off.
func (s *Store) MarkReviewed(ctx context.Context, agent, doc string, rev int, by string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var reviewer string
	err = tx.QueryRowContext(ctx, "SELECT reviewed_by FROM composition_revisions WHERE agent_id=? AND doc=? AND rev=?", agent, doc, rev).Scan(&reviewer)
	if err != nil {
		return fmt.Errorf("%w: %s/%s revision %d: %v", instructions.ErrNotFound, agent, doc, rev, err)
	}
	if reviewer != "" && reviewer != by {
		return fmt.Errorf("%w: %s/%s revision %d was reviewed by %s", instructions.ErrInvalid, agent, doc, rev, reviewer)
	}
	if reviewer == "" {
		if _, err := tx.ExecContext(ctx, "UPDATE composition_revisions SET reviewed_by=?, reviewed_at=? WHERE agent_id=? AND doc=? AND rev=?", by, now(), agent, doc, rev); err != nil {
			return err
		}
	}
	if err := s.auditTx(ctx, tx, by, "composition_review", map[string]any{"agent": agent, "doc": doc, "rev": rev}); err != nil {
		return err
	}
	return tx.Commit()
}

// CompositionWithItems loads one composition, the items of one revision and
// the current render. rev 0 means the current revision. This is what the
// browser API and the MCP tools read (the design get_agent_instructions).
func (s *Store) CompositionWithItems(ctx context.Context, agent, doc string, rev int) (instructions.Composition, []instructions.Item, instructions.RenderRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return instructions.Composition{}, nil, instructions.RenderRow{}, err
	}
	defer tx.Rollback()
	comp, exists, err := s.txComposition(ctx, tx, agent, doc)
	if err != nil {
		return comp, nil, instructions.RenderRow{}, err
	}
	if !exists {
		return comp, nil, instructions.RenderRow{}, fmt.Errorf("%w: %s/%s has no composition", instructions.ErrNotFound, agent, doc)
	}
	if rev == 0 {
		rev = comp.CurrentRev
	}
	items, err := s.txItems(ctx, tx, agent, doc, rev)
	if err != nil {
		return comp, nil, instructions.RenderRow{}, err
	}
	row, _, err := s.txCurrentRender(ctx, tx, agent, doc)
	if err != nil {
		return comp, nil, instructions.RenderRow{}, err
	}
	return comp, items, row, nil
}
