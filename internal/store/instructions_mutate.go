package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Shared helpers for the instruction mutations (the design to 5.3).
// ---------------------------------------------------------------------------

// normalizeItems applies D27 to every body in an item list, so a saved
// composition never holds CRLF or a lone CR, and applies D15 per-body limit,
// so one oversized block is rejected before anything is written.
func normalizeItems(items []instructions.Item) ([]instructions.Item, error) {
	out := make([]instructions.Item, len(items))
	copy(out, items)
	for i := range out {
		if out[i].Body == "" {
			continue
		}
		n, err := instructions.Normalize(out[i].Body)
		if err != nil {
			return nil, fmt.Errorf("items[%d]: %w", i, err)
		}
		out[i].Body = n
		ref := "block:" + out[i].ID
		if out[i].Kind != instructions.KindBlock {
			ref = instructions.SegmentRef(out[i].Segment)
		}
		if vs := instructions.CheckBody(ref, n); len(vs) > 0 {
			return nil, limitErr(vs)
		}
	}
	return out, nil
}

// txSegmentHead loads one segment's current title, body, rev and archived flag.
func (s *Store) txSegmentHead(ctx context.Context, tx *sql.Tx, id string) (instructions.SegmentRev, bool, error) {
	segs, err := s.txSegmentRevs(ctx, tx, []string{id})
	if err != nil {
		return instructions.SegmentRev{}, false, err
	}
	seg, ok := segs[id]
	return seg, ok, nil
}

// sortedSegmentIDs orders a head map for a deterministic conflict message.
func sortedSegmentIDs(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// txCheckHeads compares the heads a caller based its write on against the
// database (D18). A stale composition rev, a stale segment rev, or a segment
// the caller named that the composition does not reference is a conflict that
// carries the current heads and changes nothing.
func (s *Store) txCheckHeads(ctx context.Context, tx *sql.Tx, items []instructions.Item, wantSegments map[string]int, wantCompRev, curCompRev int) error {
	if wantCompRev >= 0 && wantCompRev != curCompRev {
		return &instructions.ConflictError{WantCompRev: wantCompRev, CompRev: curCompRev, WantSegments: wantSegments, Segments: map[string]int{}}
	}
	if len(wantSegments) == 0 {
		return nil
	}
	cur, err := s.txSegmentRevs(ctx, tx, segmentRefs(items))
	if err != nil {
		return err
	}
	now := map[string]int{}
	for id, seg := range cur {
		now[id] = seg.Rev
	}
	for _, id := range sortedSegmentIDs(wantSegments) {
		got, ok := now[id]
		if !ok {
			return &instructions.ConflictError{WantCompRev: wantCompRev, CompRev: curCompRev, WantSegments: wantSegments, Segments: now, Msg: instructions.SegmentRef(id) + " is not referenced by this composition"}
		}
		if got != wantSegments[id] {
			return &instructions.ConflictError{WantCompRev: wantCompRev, CompRev: curCompRev, WantSegments: wantSegments, Segments: now}
		}
	}
	return nil
}

// checkShrink enforces D17: an agent-authored revision may not shrink the
// rendered body by more than half in one revision. A human, import, revert or
// promote save is exempt, which keeps a large cut available to the owner and
// keeps a revert always possible.
func checkShrink(kind instructions.AuthorKind, prevExists bool, prevBodySize, newBodySize int, agent, doc string) error {
	if kind != instructions.AuthorAgent || !prevExists || newBodySize*2 >= prevBodySize {
		return nil
	}
	return fmt.Errorf("%w: %s/%s would go from %d to %d %s, more than half; a human must save that",
		instructions.ErrShrink, agent, doc, prevBodySize, newBodySize, instructions.Unit(doc))
}

// compRef names a composition revision in an audit row or a cause_ref.
func compRef(agent, doc string, rev int) string {
	return fmt.Sprintf("%s/%s@%d", agent, doc, rev)
}

// txApplyComposition is the one path every composition change takes: validate,
// render, check every limit, keep D17, then append the revision and, only when
// the text changed, the render row (D10). reviewed decides the reviewed columns;
// pass kind.CreatedReviewed() unless the caller knows better, which it does for
// an import made by the agent tool: a browser import is reviewed, an agent one
// is not.
func (s *Store) txApplyComposition(ctx context.Context, tx *sql.Tx, agent, doc string, newRev int, items []instructions.Item, author string, kind instructions.AuthorKind, note, cause, causeRef string, reviewed bool) (*renderPlan, error) {
	if err := instructions.ValidateNote(note, kind == instructions.AuthorAgent); err != nil {
		return nil, err
	}
	if _, err := s.checkSegmentRefs(ctx, tx, items); err != nil {
		return nil, err
	}
	prev, prevOK, err := s.txCurrentRender(ctx, tx, agent, doc)
	if err != nil {
		return nil, err
	}
	segs, err := s.txSegmentRevs(ctx, tx, segmentRefs(items))
	if err != nil {
		return nil, err
	}
	p, vs, err := s.planRender(ctx, tx, agent, doc, newRev, items, cause, causeRef, segs)
	if err != nil {
		return nil, err
	}
	if err := limitErr(vs); err != nil {
		return nil, err
	}
	if p.changed {
		prevBody := instructions.Size(doc, instructions.Body(prev.Text))
		if err := checkShrink(kind, prevOK, prevBody, p.bodySize, agent, doc); err != nil {
			return nil, err
		}
	}
	if err := s.appendRevision(ctx, tx, agent, doc, newRev, items, author, kind, note, reviewed); err != nil {
		return nil, err
	}
	if err := s.appendRenderRow(ctx, tx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// txFinish records what a render pass produced into out.
func (s *Store) txFinish(ctx context.Context, tx *sql.Tx, out *MutationResult, p *renderPlan) error {
	if p.changed {
		out.RenderAdded = true
		out.Render, out.Size, out.Digest = p.seq, p.size, p.digest
		out.Changed = append(out.Changed, ChangedDoc{AgentID: p.agent, Doc: p.doc, Seq: p.seq, Size: p.size})
		return nil
	}
	cur, ok, err := s.txCurrentRender(ctx, tx, p.agent, p.doc)
	if err != nil {
		return err
	}
	if ok {
		out.Render, out.Size, out.Digest = cur.Seq, cur.Size, cur.Digest
	}
	return nil
}

// txPlannedPersonaTotals checks D15's combined persona cap for every agent with
// a planned persona render, counting each doc at its planned size when it has
// one and at its current render otherwise. It returns one violation per
// planned persona doc of an agent over the cap, as CheckRender would.
func (s *Store) txPlannedPersonaTotals(ctx context.Context, tx *sql.Tx, plans []*renderPlan) ([]instructions.LimitViolation, error) {
	planned := map[string]map[string]int{}
	var agents []string
	for _, p := range plans {
		if p.doc == instructions.DocAgents {
			continue
		}
		if planned[p.agent] == nil {
			planned[p.agent] = map[string]int{}
			agents = append(agents, p.agent)
		}
		planned[p.agent][p.doc] = p.size
	}
	var out []instructions.LimitViolation
	for _, agent := range agents {
		total := 0
		for _, d := range instructions.PersonaDocs() {
			if size, ok := planned[agent][d]; ok {
				total += size
				continue
			}
			row, ok, err := s.txCurrentRender(ctx, tx, agent, d)
			if err != nil {
				return nil, err
			}
			if ok {
				total += row.Size
			}
		}
		if total <= instructions.PersonaTotalMax {
			continue
		}
		for _, d := range instructions.PersonaDocs() {
			if _, ok := planned[agent][d]; ok {
				out = append(out, instructions.LimitViolation{Agent: agent, Doc: d, Size: total, Limit: instructions.PersonaTotalMax, Kind: instructions.KindTotal, UnitName: instructions.Unit(d)})
			}
		}
	}
	return out, nil
}

// txRenderFollowers re-renders every composition that references segment as a
// plain reference and checks every result against D15 (D16). Nothing is
// written when any one render breaks a limit, because the caller rolls the
// whole transaction back. An override holder is not a follower (D19).
func (s *Store) txRenderFollowers(ctx context.Context, tx *sql.Tx, segment, cause, causeRef string) ([]ChangedDoc, error) {
	comps, err := s.txCurrentComps(ctx, tx)
	if err != nil {
		return nil, err
	}
	followers := plainFollowers(comps, segment)
	if len(followers) == 0 {
		return nil, nil
	}
	segs, err := s.txSegmentRevs(ctx, tx, []string{segment})
	if err != nil {
		return nil, err
	}
	plans := make([]*renderPlan, 0, len(followers))
	var vs []instructions.LimitViolation
	for _, f := range followers {
		p, fv, err := s.planRender(ctx, tx, f.agent, f.doc, f.rev, f.items, cause, causeRef, segs)
		if err != nil {
			return nil, err
		}
		// planRender measures the persona total against the siblings' current
		// renders. Several persona docs of one agent can follow the same segment,
		// so the total is checked again below over every planned size together.
		for _, v := range fv {
			if v.Kind != instructions.KindTotal {
				vs = append(vs, v)
			}
		}
		plans = append(plans, p)
	}
	totals, err := s.txPlannedPersonaTotals(ctx, tx, plans)
	if err != nil {
		return nil, err
	}
	vs = append(vs, totals...)
	if err := limitErr(vs); err != nil {
		return nil, err
	}
	var changed []ChangedDoc
	for _, p := range plans {
		if err := s.appendRenderRow(ctx, tx, p); err != nil {
			return nil, err
		}
		if p.changed {
			changed = append(changed, ChangedDoc{AgentID: p.agent, Doc: p.doc, Seq: p.seq, Size: p.size})
		}
	}
	return changed, nil
}
