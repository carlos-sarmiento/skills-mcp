package store

import (
	"context"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Compositions
// ---------------------------------------------------------------------------

// SaveComposition writes a whole new item list as one revision (the browser
// API's PUT). expectedCompRev is the head the caller based its write on; a mismatch
// is a conflict that changes nothing and returns the current head. A
// composition is created here when it does not exist yet, which together with
// Import is the only way one comes into being. kind is human for a
// browser save and agent for an MCP save; the shrink guard applies to the latter.
func (s *Store) SaveComposition(ctx context.Context, agent, doc string, expectedCompRev int, items []instructions.Item, by string, kind instructions.AuthorKind, note string) (MutationResult, error) {
	var out MutationResult
	if !instructions.IsDoc(doc) {
		return out, fmt.Errorf("%w: unknown doc %q", instructions.ErrInvalid, doc)
	}
	items, err := normalizeItems(items)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	comp, exists, err := s.txComposition(ctx, tx, agent, doc)
	if err != nil {
		return out, err
	}
	if !exists && expectedCompRev != 0 {
		return out, &instructions.ConflictError{WantCompRev: expectedCompRev, CompRev: 0, Msg: "this composition does not exist yet"}
	}
	if exists && expectedCompRev == 0 {
		return out, &instructions.ConflictError{WantCompRev: 0, CompRev: comp.CurrentRev, Msg: "this composition already exists"}
	}
	curRev := 0
	if exists {
		curRev = comp.CurrentRev
	} else if items, err = s.txWithGlobals(ctx, tx, doc, items); err != nil {
		// A new AGENTS.md composition starts with every shared rule.
		return out, err
	}
	if err := s.txCheckHeads(ctx, tx, items, nil, expectedCompRev, curRev); err != nil {
		return out, err
	}
	newRev := curRev + 1
	if !exists {
		if _, err := tx.ExecContext(ctx, "INSERT INTO compositions(agent_id,doc,managed,current_rev) VALUES(?,?,0,?)", agent, doc, newRev); err != nil {
			return out, err
		}
	}
	p, err := s.txApplyComposition(ctx, tx, agent, doc, newRev, items, by, kind, note, instructions.CauseComposition, compRef(agent, doc, newRev), kind.CreatedReviewed())
	if err != nil {
		return out, err
	}
	out.CompRev = newRev
	if err := s.txFinish(ctx, tx, &out, p); err != nil {
		return out, err
	}
	action := "composition_save"
	if !exists {
		action = "composition_create"
	}
	if err := s.auditTx(ctx, tx, by, action, map[string]any{"agent": agent, "doc": doc, "rev": newRev, "kind": string(kind), "items": len(items), "size": p.size, "render": out.Render}); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	return out, nil
}

// ImportComposition creates a composition from one existing file (the
// import_agent_instructions tool and the browser API's import route). It is allowed only while
// the agent has no composition for doc, so a second import can never silently
// replace curated content. managed stays off: enabling it goes through
// SetManaged, which checks the render again.
//
// fromAgent is true for the MCP tool, whose import revision is unreviewed; a
// browser import is created reviewed.
func (s *Store) ImportComposition(ctx context.Context, agent, doc, text, by string, fromAgent bool) (MutationResult, error) {
	var out MutationResult
	if !instructions.IsDoc(doc) {
		return out, fmt.Errorf("%w: unknown doc %q", instructions.ErrInvalid, doc)
	}
	items, err := instructions.Import(text, nil)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, exists, err := s.txComposition(ctx, tx, agent, doc); err != nil {
		return out, err
	} else if exists {
		return out, fmt.Errorf("%w: %s/%s already has a composition, so it cannot be imported over", instructions.ErrInvalid, agent, doc)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO compositions(agent_id,doc,managed,current_rev) VALUES(?,?,0,1)", agent, doc); err != nil {
		return out, err
	}
	// An imported AGENTS.md also gets every shared rule, after its own blocks.
	if items, err = s.txWithGlobals(ctx, tx, doc, items); err != nil {
		return out, err
	}
	kind := instructions.AuthorImport
	reviewed := !fromAgent
	p, err := s.txApplyComposition(ctx, tx, agent, doc, 1, items, by, kind, "import", instructions.CauseComposition, compRef(agent, doc, 1), reviewed)
	if err != nil {
		return out, err
	}
	out.CompRev = 1
	if err := s.txFinish(ctx, tx, &out, p); err != nil {
		return out, err
	}
	if err := s.auditTx(ctx, tx, by, "composition_import", map[string]any{"agent": agent, "doc": doc, "rev": 1, "items": len(items), "size": p.size, "render": out.Render, "by_agent": fromAgent}); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	return out, nil
}

// SetManaged turns managed on or off. managed=true is rejected with
// empty_composition unless the composition has at least one revision and its
// current render passes every size limit, which is why an import and a first save are the
// only ways to get a deliverable composition. managed=false always works: an
// agent that stops being served must not be trapped by its own content.
func (s *Store) SetManaged(ctx context.Context, agent, doc string, managed bool, expectedCompRev int, by string) (MutationResult, error) {
	var out MutationResult
	if !instructions.IsDoc(doc) {
		return out, fmt.Errorf("%w: unknown doc %q", instructions.ErrInvalid, doc)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	comp, exists, err := s.txComposition(ctx, tx, agent, doc)
	if err != nil {
		return out, err
	}
	if !exists {
		return out, fmt.Errorf("%w: %s/%s has no composition, so it cannot be managed", instructions.ErrEmptyComposition, agent, doc)
	}
	if err := s.txCheckHeads(ctx, tx, nil, nil, expectedCompRev, comp.CurrentRev); err != nil {
		return out, err
	}
	if managed {
		row, ok, err := s.txCurrentRender(ctx, tx, agent, doc)
		if err != nil {
			return out, err
		}
		if !ok {
			return out, fmt.Errorf("%w: %s/%s has no render to deliver", instructions.ErrEmptyComposition, agent, doc)
		}
		bodySize := instructions.Size(doc, instructions.Body(row.Text))
		total, err := s.txPersonaTotal(ctx, tx, agent, doc, row.Size)
		if err != nil {
			return out, err
		}
		if vs := instructions.CheckRender(agent, doc, row.Size, bodySize, total); len(vs) > 0 {
			return out, fmt.Errorf("%w: %v", instructions.ErrEmptyComposition, limitErr(vs))
		}
	}
	m := 0
	if managed {
		m = 1
	}
	if _, err := tx.ExecContext(ctx, "UPDATE compositions SET managed=? WHERE agent_id=? AND doc=?", m, agent, doc); err != nil {
		return out, err
	}
	if err := s.auditTx(ctx, tx, by, "composition_managed", map[string]any{"agent": agent, "doc": doc, "managed": managed, "rev": comp.CurrentRev}); err != nil {
		return out, err
	}
	out.CompRev = comp.CurrentRev
	if row, ok, err := s.txCurrentRender(ctx, tx, agent, doc); err != nil {
		return out, err
	} else if ok {
		out.Render, out.Size, out.Digest = row.Seq, row.Size, row.Digest
	}
	return out, tx.Commit()
}
