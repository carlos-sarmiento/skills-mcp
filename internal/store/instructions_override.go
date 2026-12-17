package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Overrides, promote, blocks and reverts
// ---------------------------------------------------------------------------

// txLoadComposition loads a composition and its current items, or a not-found
// error. expectedCompRev, when at least 0, is checked against the head.
func (s *Store) txLoadComposition(ctx context.Context, tx *sql.Tx, agent, doc string, expectedCompRev int) (instructions.Composition, []instructions.Item, error) {
	comp, exists, err := s.txComposition(ctx, tx, agent, doc)
	if err != nil {
		return comp, nil, err
	}
	if !exists {
		return comp, nil, fmt.Errorf("%w: %s/%s has no composition", instructions.ErrNotFound, agent, doc)
	}
	items, err := s.txItems(ctx, tx, agent, doc, comp.CurrentRev)
	if err != nil {
		return comp, nil, err
	}
	if err := s.txCheckHeads(ctx, tx, items, nil, expectedCompRev, comp.CurrentRev); err != nil {
		return comp, nil, err
	}
	return comp, items, nil
}

// itemIndex returns the position of the item referencing segment, or -1.
func itemIndex(items []instructions.Item, segment string) int {
	for i, it := range items {
		if (it.Kind == instructions.KindSegment || it.Kind == instructions.KindOverride) && it.Segment == segment {
			return i
		}
	}
	return -1
}

// blockIndex returns the position of a block by id, or -1.
func blockIndex(items []instructions.Item, id string) int {
	for i, it := range items {
		if it.Kind == instructions.KindBlock && it.ID == id {
			return i
		}
	}
	return -1
}

// txSaveItems is the shared tail of every item-level mutation: append one
// revision with the new item list, render it, audit, and commit.
func (s *Store) txSaveItems(ctx context.Context, tx *sql.Tx, agent, doc string, comp instructions.Composition, items []instructions.Item, by string, kind instructions.AuthorKind, note, cause string, action string, extra map[string]any) (MutationResult, error) {
	var out MutationResult
	items, err := normalizeItems(items)
	if err != nil {
		return out, err
	}
	newRev := comp.CurrentRev + 1
	if cause == "" {
		cause = instructions.CauseComposition
	}
	p, err := s.txApplyComposition(ctx, tx, agent, doc, newRev, items, by, kind, note, cause, compRef(agent, doc, newRev), kind.CreatedReviewed())
	if err != nil {
		return out, err
	}
	out.CompRev = newRev
	if err := s.txFinish(ctx, tx, &out, p); err != nil {
		return out, err
	}
	detail := map[string]any{"agent": agent, "doc": doc, "rev": newRev, "kind": string(kind), "size": p.size, "render": out.Render}
	for k, v := range extra {
		detail[k] = v
	}
	if err := s.auditTx(ctx, tx, by, action, detail); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

// EditSegmentOverride is an agent's edit of a segment (the
// edit_segment op). On a plain reference it creates an override whose fork_rev
// is the shared revision the agent observed; sharedRev must equal the current
// revision, or the write is a conflict. On an existing override it replaces
// the body and leaves fork_rev alone, so drift keeps growing. kind is
// agent for the MCP tool and human for a browser edit; the shrink guard applies to agent.
func (s *Store) EditSegmentOverride(ctx context.Context, agent, doc string, expectedCompRev int, segment string, sharedRev int, body, by string, kind instructions.AuthorKind, note string) (MutationResult, error) {
	var out MutationResult
	b, err := instructions.Normalize(body)
	if err != nil {
		return out, err
	}
	if err := instructions.ValidateBody(b); err != nil {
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
	idx := itemIndex(items, segment)
	if idx < 0 {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, Msg: instructions.SegmentRef(segment) + " is not in this composition"}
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
	next := make([]instructions.Item, len(items))
	copy(next, items)
	if items[idx].Kind == instructions.KindSegment {
		if sharedRev != seg.Rev {
			return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, WantSegments: map[string]int{segment: sharedRev}, Segments: map[string]int{segment: seg.Rev}}
		}
		next[idx] = instructions.Item{Kind: instructions.KindOverride, Segment: segment, ForkRev: seg.Rev, Body: b}
	} else {
		next[idx] = instructions.Item{Kind: instructions.KindOverride, Segment: segment, ForkRev: items[idx].ForkRev, Body: b}
	}
	return s.txSaveItems(ctx, tx, agent, doc, comp, next, by, kind, note, instructions.CauseComposition, "override_edit", map[string]any{"segment": segment, "fork_rev": next[idx].ForkRev, "shared_rev": seg.Rev})
}

// DiscardOverride turns an override back into a plain reference, so the
// composition renders the segment's current revision again (the
// restore_segment agent op and the browser's discard-override route). kind is agent for the agent tool
// and human for the browser.
func (s *Store) DiscardOverride(ctx context.Context, agent, doc string, expectedCompRev int, segment, by string, kind instructions.AuthorKind, note string) (MutationResult, error) {
	var out MutationResult
	if note == "" {
		note = "discard override of " + instructions.SegmentRef(segment)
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
	idx := itemIndex(items, segment)
	if idx < 0 {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: comp.CurrentRev, Msg: instructions.SegmentRef(segment) + " is not in this composition"}
	}
	if items[idx].Kind != instructions.KindOverride {
		return out, fmt.Errorf("%w: %s is a plain reference in %s/%s, so there is nothing to discard", instructions.ErrInvalid, instructions.SegmentRef(segment), agent, doc)
	}
	next := make([]instructions.Item, len(items))
	copy(next, items)
	next[idx] = instructions.Item{Kind: instructions.KindSegment, Segment: segment}
	return s.txSaveItems(ctx, tx, agent, doc, comp, next, by, kind, note, instructions.CauseComposition, "override_discard", map[string]any{"segment": segment})
}
