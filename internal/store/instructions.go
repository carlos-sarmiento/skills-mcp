package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// auditTx appends an audit record inside tx, so the record commits with the
// change it describes and vanishes when that change is rolled back (plan
// the design). The plain Audit stays for events that are not part of a
// larger write. detail must be JSON-marshalable and must never hold a body
// or a token: instruction audits carry ids, revisions, causes and sizes.
func (s *Store) auditTx(ctx context.Context, tx *sql.Tx, principal, action string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO audit(at,principal,action,detail) VALUES(?,?,?,?)", now(), principal, action, string(b))
	return err
}

// ---------------------------------------------------------------------------
// Composed agent instructions (the design to 5.3).
//
// Every mutation is one transaction that validates, renders, writes the
// segment and composition rows and appends its own audit row, so nothing is
// ever half-applied. A render row is appended only when the rendered text
// changed (D10), and a limit breach anywhere rejects the whole write (D16).
// Notifying agents is the caller's job after the commit: Changed lists
// exactly which (agent, doc) pairs moved.
// ---------------------------------------------------------------------------

// ChangedDoc names one (agent, doc) whose current render moved.
type ChangedDoc struct {
	AgentID, Doc string
	Seq          int
	Size         int
}

// MutationResult is what every instruction mutation returns.
type MutationResult struct {
	CompRev     int    // composition revision now current, 0 when none was added
	SegmentRev  int    // segment revision now current, 0 when no segment was touched
	Render      int    // current render seq
	Size        int    // current render size, in the doc's unit (D15)
	Digest      string // current render digest
	RenderAdded bool   // a render row was appended (D10)
	Changed     []ChangedDoc
	Violations  []instructions.LimitViolation
}

// limitErr turns a batch of violations into the D16 rejection, or nil.
func limitErr(vs []instructions.LimitViolation) error {
	if len(vs) == 0 {
		return nil
	}
	instructions.SortViolations(vs)
	return &instructions.LimitError{Violations: vs}
}

// txSegmentRevs loads the current title, body, rev and archived flag of the
// given segments. A missing id is absent from the map, so the caller can
// tell a missing segment from an archived one.
func (s *Store) txSegmentRevs(ctx context.Context, tx *sql.Tx, ids []string) (map[string]instructions.SegmentRev, error) {
	out := map[string]instructions.SegmentRev{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	q := "SELECT s.id, s.title, s.current_rev, s.archived_at, r.body FROM segments s"
	q += " JOIN segment_revisions r ON r.segment_id=s.id AND r.rev=s.current_rev"
	q += " WHERE s.id IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, body string
		var rev, arch int64
		if err := rows.Scan(&id, &title, &rev, &arch, &body); err != nil {
			return nil, err
		}
		out[id] = instructions.SegmentRev{Title: title, Body: body, Rev: int(rev), Archived: arch != 0}
	}
	return out, rows.Err()
}

// txComposition loads one composition row. The bool is false when it does
// not exist.
func (s *Store) txComposition(ctx context.Context, tx *sql.Tx, agent, doc string) (instructions.Composition, bool, error) {
	var managed, rev int64
	err := tx.QueryRowContext(ctx, "SELECT managed, current_rev FROM compositions WHERE agent_id=? AND doc=?", agent, doc).Scan(&managed, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return instructions.Composition{}, false, nil
	}
	if err != nil {
		return instructions.Composition{}, false, err
	}
	return instructions.Composition{AgentID: agent, Doc: doc, Managed: managed != 0, CurrentRev: int(rev)}, true, nil
}

// txItems loads the item list of one composition revision.
func (s *Store) txItems(ctx context.Context, tx *sql.Tx, agent, doc string, rev int) ([]instructions.Item, error) {
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT items FROM composition_revisions WHERE agent_id=? AND doc=? AND rev=?", agent, doc, rev).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, instructions.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return instructions.UnmarshalItems([]byte(raw))
}

// txCurrentRender loads the highest render row of one (agent, doc).
func (s *Store) txCurrentRender(ctx context.Context, tx *sql.Tx, agent, doc string) (instructions.RenderRow, bool, error) {
	var r instructions.RenderRow
	var seq, compRev, size, created int64
	q := "SELECT seq, comp_rev, cause, cause_ref, text, digest, size, created_at FROM renders"
	q += " WHERE agent_id=? AND doc=? ORDER BY seq DESC LIMIT 1"
	err := tx.QueryRowContext(ctx, q, agent, doc).Scan(&seq, &compRev, &r.Cause, &r.CauseRef, &r.Text, &r.Digest, &size, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return instructions.RenderRow{}, false, nil
	}
	if err != nil {
		return instructions.RenderRow{}, false, err
	}
	r.AgentID, r.Doc = agent, doc
	r.Seq, r.CompRev, r.Size = int(seq), int(compRev), int(size)
	r.CreatedAt = t(created)
	return r, true, nil
}

// txMaxSeq returns the highest render seq of one (agent, doc).
func (s *Store) txMaxSeq(ctx context.Context, tx *sql.Tx, agent, doc string) (int, error) {
	var seq sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT MAX(seq) FROM renders WHERE agent_id=? AND doc=?", agent, doc).Scan(&seq); err != nil {
		return 0, err
	}
	return int(seq.Int64), nil
}

// txPersonaTotal is the sum of the three persona docs of one agent after a
// mutation: the two unchanged current renders plus newSize for doc.
func (s *Store) txPersonaTotal(ctx context.Context, tx *sql.Tx, agent, doc string, newSize int) (int, error) {
	if doc == instructions.DocAgents {
		return 0, nil
	}
	total := newSize
	for _, d := range instructions.PersonaDocs() {
		if d == doc {
			continue
		}
		row, ok, err := s.txCurrentRender(ctx, tx, agent, d)
		if err != nil {
			return 0, err
		}
		if ok {
			total += row.Size
		}
	}
	return total, nil
}

// currentComp is one composition's current revision, as loaded for the
// follower and archive passes.
type currentComp struct {
	agent, doc string
	rev        int
	items      []instructions.Item
}

// txCurrentComps loads every composition's current item list. SQLite cannot
// match a segment reference inside JSON, so the lists are decoded in Go;
// there are at most a few dozen compositions.
func (s *Store) txCurrentComps(ctx context.Context, tx *sql.Tx) ([]currentComp, error) {
	q := "SELECT c.agent_id, c.doc, c.current_rev, r.items FROM compositions c"
	q += " JOIN composition_revisions r ON r.agent_id=c.agent_id AND r.doc=c.doc AND r.rev=c.current_rev"
	q += " ORDER BY c.agent_id, c.doc"
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []currentComp
	for rows.Next() {
		var c currentComp
		var raw string
		var rev int64
		if err := rows.Scan(&c.agent, &c.doc, &rev, &raw); err != nil {
			return nil, err
		}
		c.rev = int(rev)
		c.items, err = instructions.UnmarshalItems([]byte(raw))
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// plainFollowers returns the compositions that reference segment as a plain
// reference, so their render moves when the segment changes (D16). An
// override holder is not a follower: its render does not move (D19).
func plainFollowers(comps []currentComp, segment string) []currentComp {
	var out []currentComp
	for _, c := range comps {
		for _, it := range c.items {
			if it.Kind == instructions.KindSegment && it.Segment == segment {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// anyReferences returns "agent/doc" for every composition whose current
// revision references segment in any form, plain or override (D21).
func anyReferences(comps []currentComp, segment string) []string {
	var out []string
	for _, c := range comps {
		for _, it := range c.items {
			if (it.Kind == instructions.KindSegment || it.Kind == instructions.KindOverride) && it.Segment == segment {
				out = append(out, c.agent+"/"+c.doc)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// segmentRefs returns the ids of every segment an item list references.
func segmentRefs(items []instructions.Item) []string {
	var out []string
	for _, it := range items {
		if it.Kind == instructions.KindSegment || it.Kind == instructions.KindOverride {
			out = append(out, it.Segment)
		}
	}
	return out
}

// checkSegmentRefs validates an item list and requires that every segment it
// references exists and is not archived (D21, D22).
func (s *Store) checkSegmentRefs(ctx context.Context, tx *sql.Tx, items []instructions.Item) (map[string]instructions.SegmentRev, error) {
	if err := instructions.ValidateItems(items); err != nil {
		return nil, err
	}
	ids := segmentRefs(items)
	segs, err := s.txSegmentRevs(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		seg, ok := segs[id]
		if !ok {
			return nil, fmt.Errorf("%w: %s", instructions.ErrNotFound, instructions.SegmentRef(id))
		}
		if seg.Archived {
			return nil, fmt.Errorf("%w: cannot reference %s", instructions.ErrArchived, instructions.SegmentRef(id))
		}
	}
	return segs, nil
}

// renderPlan is one render a mutation would append, or the current one when
// the text does not change.
type renderPlan struct {
	agent, doc string
	seq        int // 0 when the text is unchanged, so no row is appended
	compRev    int
	cause      string
	causeRef   string
	text       string
	digest     string
	size       int
	bodySize   int
	changed    bool
}

// planRender renders items for (agent, doc) and applies D15 to the result,
// including the three persona docs together. seq is the caller's current max
// plus one and is dropped again when the body equals the current render's
// body (D10).
func (s *Store) planRender(ctx context.Context, tx *sql.Tx, agent, doc string, compRev int, items []instructions.Item, cause, causeRef string, segs map[string]instructions.SegmentRev) (*renderPlan, []instructions.LimitViolation, error) {
	curSeq, err := s.txMaxSeq(ctx, tx, agent, doc)
	if err != nil {
		return nil, nil, err
	}
	text, digest, size, err := instructions.Render(agent, doc, curSeq+1, items, segs)
	if err != nil {
		return nil, nil, err
	}
	bodySize := instructions.Size(doc, instructions.Body(text))
	p := &renderPlan{agent: agent, doc: doc, seq: curSeq + 1, compRev: compRev, cause: cause, causeRef: causeRef,
		text: text, digest: digest, size: size, bodySize: bodySize, changed: true}
	prev, ok, err := s.txCurrentRender(ctx, tx, agent, doc)
	if err != nil {
		return nil, nil, err
	}
	if ok && prev.Digest == digest {
		p.seq, p.changed = 0, false
		p.text, p.size = prev.Text, prev.Size
	}
	total, err := s.txPersonaTotal(ctx, tx, agent, doc, size)
	if err != nil {
		return nil, nil, err
	}
	return p, instructions.CheckRender(agent, doc, size, bodySize, total), nil
}

// appendRenderRow writes one planned render, and does nothing when the text
// did not change (D10).
func (s *Store) appendRenderRow(ctx context.Context, tx *sql.Tx, p *renderPlan) error {
	if p.seq == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO renders(agent_id,doc,seq,comp_rev,cause,cause_ref,text,digest,size,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		p.agent, p.doc, p.seq, p.compRev, p.cause, p.causeRef, p.text, p.digest, p.size, now())
	return err
}

// appendRevision adds one composition revision row and moves current_rev to
// it. reviewed follows the author kind; a caller that knows better passes it
// explicitly.
func (s *Store) appendRevision(ctx context.Context, tx *sql.Tx, agent, doc string, rev int, items []instructions.Item, author string, kind instructions.AuthorKind, note string, reviewed bool) error {
	itemsJSON, err := instructions.MarshalItems(items)
	if err != nil {
		return err
	}
	reviewedBy, reviewedAt := "", int64(0)
	if reviewed {
		reviewedBy, reviewedAt = author, now()
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO composition_revisions(agent_id,doc,rev,items,author,author_kind,note,reviewed_by,reviewed_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		agent, doc, rev, itemsJSON, author, string(kind), note, reviewedBy, reviewedAt, now()); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "UPDATE compositions SET current_rev=? WHERE agent_id=? AND doc=?", rev, agent, doc)
	if err != nil {
		return err
	}
	return affected(res)
}
