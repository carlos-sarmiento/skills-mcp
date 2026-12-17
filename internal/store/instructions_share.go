package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Shared rules for every agent (share_instruction)
//
// An agent holding the finite skills-mcp.instructions.share grant can add a
// rule to every agent's AGENTS.md. The rule is a global segment: creating it
// appends a plain reference to every existing agents composition, and every
// agents composition created later (import or first save) gets it too. Each
// composition the rule is added to gains an agent-authored, unreviewed
// revision, so the addition shows in the operator's Review queue. Editing the rule
// later is a normal segment update: every plain follower re-renders, and the
// segment revision names the agent as its author.
// ---------------------------------------------------------------------------

// ShareResult is what ShareSegment did.
type ShareResult struct {
	MutationResult
	// Created is true when the segment was new.
	Created bool
	// AddedTo lists the agents whose AGENTS.md composition gained the rule.
	AddedTo []string
}

// ShareSegment creates (expectedRev 0) or updates (expectedRev = current
// revision) a shared rule. A new segment is marked global and referenced from
// every agents composition; an update re-renders every plain follower. Any
// limit breach in any affected render rejects the whole write (D16), and a
// stale expectedRev is a conflict that changes nothing (D18).
func (s *Store) ShareSegment(ctx context.Context, id, title, body string, expectedRev int, by, note string) (ShareResult, error) {
	var out ShareResult
	b, err := checkSegmentInput(id, title, body)
	if err != nil {
		return out, err
	}
	if err := instructions.ValidateNote(note, true); err != nil {
		return out, err
	}
	if expectedRev < 0 {
		return out, fmt.Errorf("%w: shared_rev must be 0 for a new rule or the current revision of an existing one", instructions.ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if expectedRev > 0 {
		global, err := s.txSegmentGlobal(ctx, tx, id)
		if err != nil {
			return out, err
		}
		if !global {
			return out, fmt.Errorf("%w: %s is not a shared rule; only the owner edits other segments", instructions.ErrInvalid, instructions.SegmentRef(id))
		}
		newRev, changed, err := s.txUpdateSegment(ctx, tx, id, expectedRev, title, b, by)
		if err != nil {
			return out, err
		}
		if err := s.auditTx(ctx, tx, by, "instruction_share", map[string]any{"segment": id, "rev": newRev, "created": false, "followers": len(changed)}); err != nil {
			return out, err
		}
		out.SegmentRev, out.Changed = newRev, changed
		return out, tx.Commit()
	}
	if err := s.txCreateSegment(ctx, tx, id, title, b, by, true); err != nil {
		return out, err
	}
	comps, err := s.txCurrentComps(ctx, tx)
	if err != nil {
		return out, err
	}
	for _, c := range comps {
		if c.doc != instructions.DocAgents {
			continue
		}
		next := append(append([]instructions.Item{}, c.items...), instructions.Item{Kind: instructions.KindSegment, Segment: id})
		newRev := c.rev + 1
		p, err := s.txApplyComposition(ctx, tx, c.agent, c.doc, newRev, next, by, instructions.AuthorAgent, note,
			instructions.CauseComposition, compRef(c.agent, c.doc, newRev), false)
		if err != nil {
			return out, fmt.Errorf("adding %s to %s/%s: %w", instructions.SegmentRef(id), c.agent, c.doc, err)
		}
		if p.changed {
			out.Changed = append(out.Changed, ChangedDoc{AgentID: p.agent, Doc: p.doc, Seq: p.seq, Size: p.size})
		}
		out.AddedTo = append(out.AddedTo, c.agent)
	}
	if err := s.auditTx(ctx, tx, by, "instruction_share", map[string]any{"segment": id, "rev": 1, "created": true, "added_to": len(out.AddedTo)}); err != nil {
		return out, err
	}
	out.SegmentRev, out.Created = 1, true
	return out, tx.Commit()
}

// txSegmentGlobal reports whether a segment is a shared rule, or not-found.
func (s *Store) txSegmentGlobal(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var g int
	err := tx.QueryRowContext(ctx, "SELECT global FROM segments WHERE id=?", id).Scan(&g)
	if err == sql.ErrNoRows {
		return false, fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(id))
	}
	return g != 0, err
}

// txWithGlobals appends a plain reference to every global, unarchived segment
// an agents item list does not reference yet, oldest first. It is how a
// composition created after a rule was shared still receives it. Other docs
// are returned unchanged.
func (s *Store) txWithGlobals(ctx context.Context, tx *sql.Tx, doc string, items []instructions.Item) ([]instructions.Item, error) {
	if doc != instructions.DocAgents {
		return items, nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT id FROM segments WHERE global=1 AND archived_at=0 ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for _, id := range segmentRefs(items) {
		have[id] = true
	}
	out := append([]instructions.Item{}, items...)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if !have[id] {
			out = append(out, instructions.Item{Kind: instructions.KindSegment, Segment: id})
		}
	}
	return out, rows.Err()
}
