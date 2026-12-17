package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Agent ops (the update_agent_instructions MCP tool)
// ---------------------------------------------------------------------------

// ApplyAgentOps applies an agent's ordered ops to one composition as a single
// agent-authored revision, or nothing at all: every op is validated and
// applied in memory first, and the one write path every item mutation shares
// (txSaveItems) then re-checks the size limits, the shrink guard and the
// expected head inside the same transaction. kind is always agent here, so the
// shrink guard always applies; a large cut is the operator's to make in the browser.
//
// Agents may add, edit, remove and move blocks, and edit or restore segments.
// They may never add or remove a segment reference: that is the override rule, and
// the ops list has no operation that could.
func (s *Store) ApplyAgentOps(ctx context.Context, agent, doc string, expectedCompRev int, ops []instructions.Op, by, note string) (MutationResult, error) {
	var out MutationResult
	if !instructions.IsDoc(doc) {
		return out, fmt.Errorf("%w: unknown doc %q", instructions.ErrInvalid, doc)
	}
	if err := instructions.ValidateOps(ops); err != nil {
		return out, err
	}
	if err := instructions.ValidateNote(note, true); err != nil {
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
	next, err := applyOps(items, ops, func(id string) (instructions.SegmentRev, bool, error) {
		return s.txSegmentHead(ctx, tx, id)
	})
	if err != nil {
		return out, err
	}
	return s.txSaveItems(ctx, tx, agent, doc, comp, next, by, instructions.AuthorAgent, note,
		instructions.CauseComposition, "composition_agent_ops", map[string]any{"ops": len(ops)})
}

// segHead loads one segment's current title, body, rev and archived flag.
type segHead func(id string) (instructions.SegmentRev, bool, error)

// applyOps returns the item list the ops produce, or the first error, without
// touching the database. The caller passes the loaded composition's items and
// a segment head loader, so the same function answers a preview later on.
func applyOps(items []instructions.Item, ops []instructions.Op, head segHead) ([]instructions.Item, error) {
	next := make([]instructions.Item, len(items))
	copy(next, items)
	for n, op := range ops {
		var err error
		switch op.Kind {
		case instructions.OpAddBlock:
			err = opAddBlock(&next, op)
		case instructions.OpEditBlock:
			err = opEditBlock(&next, op)
		case instructions.OpRemoveBlock:
			err = opRemoveBlock(&next, op)
		case instructions.OpMoveItem:
			err = opMoveItem(&next, op)
		case instructions.OpEditSegment:
			err = opEditSegment(&next, op, head)
		case instructions.OpRestoreSegment:
			err = opRestoreSegment(&next, op)
		}
		if err != nil {
			return nil, fmt.Errorf("ops[%d] (%s): %w", n, op.Kind, err)
		}
	}
	return next, nil
}

// opPos returns the index just after the item ref names, or 0 for the top. An
// unknown ref is ErrInvalid: an agent may not insert next to an item that is
// not there.
func opPos(items []instructions.Item, ref *string) (int, error) {
	if ref == nil || *ref == "" {
		return 0, nil
	}
	kind, id, err := instructions.ParseItemRef(*ref)
	if err != nil {
		return 0, err
	}
	i := -1
	if kind == instructions.KindBlock {
		i = blockIndex(items, id)
	} else {
		i = itemIndex(items, id)
	}
	if i < 0 {
		return 0, fmt.Errorf("%w: %s is not in this composition", instructions.ErrInvalid, *ref)
	}
	return i + 1, nil
}

func opAddBlock(items *[]instructions.Item, op instructions.Op) error {
	id, err := instructions.NewBlockID()
	if err != nil {
		return err
	}
	pos, err := opPos(*items, op.After)
	if err != nil {
		return err
	}
	it := instructions.Item{Kind: instructions.KindBlock, ID: id, Title: *op.Title, Body: *op.Body}
	*items = insertAt(*items, pos, it)
	return nil
}

func opEditBlock(items *[]instructions.Item, op instructions.Op) error {
	i := blockIndex(*items, op.ID)
	if i < 0 {
		return fmt.Errorf("%w: block:%s is not in this composition", instructions.ErrInvalid, op.ID)
	}
	it := (*items)[i]
	if op.Title != nil {
		it.Title = *op.Title
	}
	if op.Body != nil {
		it.Body = *op.Body
	}
	(*items)[i] = it
	return nil
}

func opRemoveBlock(items *[]instructions.Item, op instructions.Op) error {
	i := blockIndex(*items, op.ID)
	if i < 0 {
		return fmt.Errorf("%w: block:%s is not in this composition", instructions.ErrInvalid, op.ID)
	}
	*items = removeAt(*items, i)
	return nil
}

func opMoveItem(items *[]instructions.Item, op instructions.Op) error {
	kind, id, err := instructions.ParseItemRef(op.ID)
	if err != nil {
		return err
	}
	from := -1
	if kind == instructions.KindBlock {
		from = blockIndex(*items, id)
	} else {
		from = itemIndex(*items, id)
	}
	if from < 0 {
		return fmt.Errorf("%w: %s is not in this composition", instructions.ErrInvalid, op.ID)
	}
	moved := (*items)[from]
	// "Move it after itself" means leave it where it is; computing the target
	// first would otherwise be off by the one slot the removal shifts.
	if op.After != nil && *op.After == op.ID {
		return nil
	}
	rest := removeAt(*items, from)
	pos, err := opPos(rest, op.After)
	if err != nil {
		return err
	}
	*items = insertAt(rest, pos, moved)
	return nil
}

func opEditSegment(items *[]instructions.Item, op instructions.Op, head segHead) error {
	i := itemIndex(*items, op.Segment)
	if i < 0 {
		return &instructions.ConflictError{Msg: instructions.SegmentRef(op.Segment) + " is not in this composition"}
	}
	seg, ok, err := head(op.Segment)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(op.Segment))
	}
	if seg.Archived {
		return fmt.Errorf("%w: %s is archived", instructions.ErrArchived, instructions.SegmentRef(op.Segment))
	}
	cur := (*items)[i]
	if cur.Kind == instructions.KindSegment {
		// A plain reference forks from the revision the agent saw, so an
		// agent that read rev 4 cannot fork from it after it moved to 5.
		if op.SharedRev != seg.Rev {
			return &instructions.ConflictError{
				WantSegments: map[string]int{op.Segment: op.SharedRev},
				Segments:     map[string]int{op.Segment: seg.Rev},
			}
		}
		(*items)[i] = instructions.Item{Kind: instructions.KindOverride, Segment: op.Segment, ForkRev: seg.Rev, Body: *op.Body}
		return nil
	}
	// An existing override keeps its fork_rev, so drift against the shared body
	// keeps growing, and its shared_rev is not checked.
	(*items)[i] = instructions.Item{Kind: instructions.KindOverride, Segment: op.Segment, ForkRev: cur.ForkRev, Body: *op.Body}
	return nil
}

func opRestoreSegment(items *[]instructions.Item, op instructions.Op) error {
	i := itemIndex(*items, op.Segment)
	if i < 0 {
		return &instructions.ConflictError{Msg: instructions.SegmentRef(op.Segment) + " is not in this composition"}
	}
	if (*items)[i].Kind != instructions.KindOverride {
		return fmt.Errorf("%w: %s is a plain reference, so there is nothing to restore", instructions.ErrInvalid, instructions.SegmentRef(op.Segment))
	}
	(*items)[i] = instructions.Item{Kind: instructions.KindSegment, Segment: op.Segment}
	return nil
}

func insertAt(items []instructions.Item, at int, it instructions.Item) []instructions.Item {
	if at < 0 {
		at = 0
	}
	if at > len(items) {
		at = len(items)
	}
	out := make([]instructions.Item, 0, len(items)+1)
	out = append(out, items[:at]...)
	out = append(out, it)
	return append(out, items[at:]...)
}

func removeAt(items []instructions.Item, at int) []instructions.Item {
	out := make([]instructions.Item, 0, len(items)-1)
	out = append(out, items[:at]...)
	return append(out, items[at+1:]...)
}

// RenderPreview renders one composition revision's items without writing
// anything, for a caller that must show size against the limits before saving.
// It is read-only and shares Render, so it cannot disagree with the save.
func (s *Store) RenderPreview(ctx context.Context, agent, doc string, items []instructions.Item) (instructions.RenderRow, error) {
	var row instructions.RenderRow
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return row, err
	}
	defer tx.Rollback()
	segs, err := s.checkSegmentRefs(ctx, tx, items)
	if err != nil {
		return row, err
	}
	cur, err := s.txMaxSeq(ctx, tx, agent, doc)
	if err != nil {
		return row, err
	}
	text, digest, size, err := instructions.Render(agent, doc, cur+1, items, segs)
	if err != nil {
		return row, err
	}
	row.AgentID, row.Doc, row.Text, row.Digest, row.Size = agent, doc, text, digest, size
	return row, nil
}
