package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Reads for the browser API. Everything here is read-only;
// the mutations live in the sibling instruction files. Lists page with
// ?limit=&cursor= and fetch one row past the page to answer "is there more".
// ---------------------------------------------------------------------------

// Page is one page of a list. NextCursor is "" at the end.
type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// pageArgs normalizes ?limit=&cursor= for a list; def and max bound the page.
func pageArgs(limit, cursor string, def, max int) (int, int64, error) {
	n := def
	if limit != "" {
		if _, err := fmt.Sscanf(limit, "%d", &n); err != nil || n < 1 {
			return 0, 0, fmt.Errorf("%w: limit must be a positive integer", instructions.ErrInvalid)
		}
	}
	if n > max {
		n = max
	}
	var off int64
	if cursor != "" {
		var c int64
		if _, err := fmt.Sscanf(cursor, "%d", &c); err != nil || c < 0 {
			return 0, 0, fmt.Errorf("%w: cursor is not a page cursor", instructions.ErrInvalid)
		}
		off = c
	}
	return n, off, nil
}

// nextCursor answers a page read: the offset of the next page when the page
// was full, "" when it was not.
func nextCursor(off int64, n, got int, full bool) string {
	if !full || got < n {
		return ""
	}
	return fmt.Sprintf("%d", off+int64(got))
}

// SegmentRow is one row of GET /api/segments: the segment plus who uses it.
// References counts plain references and Overrides counts overrides, so the
// list can show "used by N - M overrides" without a second round trip.
type SegmentRow struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Rev        int       `json:"rev"`
	Archived   bool      `json:"archived"`
	References int       `json:"references"`
	Overrides  int       `json:"overrides"`
	Size       int       `json:"size"`
	CreatedAt  time.Time `json:"created_at"`
	// Global is true for a shared rule (share_instruction): it is added to
	// every agent's AGENTS.md, including agents added later.
	Global bool `json:"global"`
}

// Segments lists every segment with its usage counts.
// Segments are a few dozen at most, so the whole table is read and the page
// is sliced from it: one cursor rule for every list in the browser API.
func (s *Store) Segments(ctx context.Context, limit, cursor string) (Page[SegmentRow], error) {
	var out Page[SegmentRow]
	n, off, err := pageArgs(limit, cursor, 50, 200)
	if err != nil {
		return out, err
	}
	all, err := s.allSegments(ctx)
	if err != nil {
		return out, err
	}
	out.Items, out.NextCursor = slicePage(all, n, off)
	return out, nil
}

// slicePage takes one page out of a full slice and answers whether more
// follows.
func slicePage[T any](all []T, n int, off int64) ([]T, string) {
	if off > int64(len(all)) {
		off = int64(len(all))
	}
	end := int(off) + n
	if end > len(all) {
		end = len(all)
	}
	items := all[off:end]
	var next string
	if end < len(all) {
		next = fmt.Sprintf("%d", end)
	}
	if items == nil {
		items = []T{}
	}
	return items, next
}

func (s *Store) allSegments(ctx context.Context) ([]SegmentRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT s.id, s.title, s.current_rev, s.archived_at, s.created_at, s.global, r.body"+
		" FROM segments s JOIN segment_revisions r ON r.segment_id=s.id AND r.rev=s.current_rev ORDER BY s.id")
	if err != nil {
		return nil, err
	}
	var out []SegmentRow
	byID := map[string]int{}
	for rows.Next() {
		var id, title, body string
		var rev, arch, created, global int64
		if err := rows.Scan(&id, &title, &rev, &arch, &created, &global, &body); err != nil {
			rows.Close()
			return nil, err
		}
		byID[id] = len(out)
		out = append(out, SegmentRow{ID: id, Title: title, Rev: int(rev), Archived: arch != 0, Size: len(body), CreatedAt: t(created), Global: global != 0})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	comps, err := s.txCurrentComps(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, c := range comps {
		for _, it := range c.items {
			i, ok := byID[it.Segment]
			if !ok {
				continue
			}
			switch it.Kind {
			case instructions.KindSegment:
				out[i].References++
			case instructions.KindOverride:
				out[i].Overrides++
			}
		}
	}
	if out == nil {
		out = []SegmentRow{}
	}
	return out, nil
}

// SegmentOverride is one agent's override of a segment with its drift.
type SegmentOverride struct {
	Agent   string `json:"agent"`
	Doc     string `json:"doc"`
	CompRev int    `json:"comp_rev"`
	ForkRev int    `json:"fork_rev"`
	Drift   int    `json:"drift"`
	Size    int    `json:"size"`
	Body    string `json:"body"`
	Managed bool   `json:"managed"`
}

// CompRef names one composition and its head revision.
type CompRef struct {
	Agent   string `json:"agent"`
	Doc     string `json:"doc"`
	CompRev int    `json:"comp_rev"`
	Managed bool   `json:"managed"`
}

// SegmentDetail is GET /api/segments/{id}: current body, revisions, and every
// override with its drift.
type SegmentDetail struct {
	ID         string                         `json:"id"`
	Title      string                         `json:"title"`
	Rev        int                            `json:"rev"`
	Archived   bool                           `json:"archived"`
	References int                            `json:"references"`
	OverrideN  int                            `json:"override_count"`
	Size       int                            `json:"size"`
	Body       string                         `json:"body"`
	Revisions  []instructions.SegmentRevision `json:"revisions"`
	Overrides  []SegmentOverride              `json:"overrides"`
	Followers  []CompRef                      `json:"followers"`
	Global     bool                           `json:"global"`
}

// Segment reads one segment in detail.
func (s *Store) Segment(ctx context.Context, id string) (SegmentDetail, error) {
	var out SegmentDetail
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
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
	var archived, created, global int64
	if err := tx.QueryRowContext(ctx, "SELECT archived_at, created_at, global FROM segments WHERE id=?", id).Scan(&archived, &created, &global); err != nil {
		return out, err
	}
	out.ID, out.Title, out.Rev, out.Archived, out.Global = id, seg.Title, seg.Rev, archived != 0, global != 0
	out.Size = len(seg.Body)
	out.Body = seg.Body
	revs, err := tx.QueryContext(ctx, "SELECT rev, body, author, promoted_from, created_at FROM segment_revisions WHERE segment_id=? ORDER BY rev DESC", id)
	if err != nil {
		return out, err
	}
	for revs.Next() {
		var r instructions.SegmentRevision
		var at int64
		if err := revs.Scan(&r.Rev, &r.Body, &r.Author, &r.PromotedFrom, &at); err != nil {
			revs.Close()
			return out, err
		}
		r.SegmentID, r.CreatedAt = id, t(at)
		out.Revisions = append(out.Revisions, r)
	}
	if err := revs.Err(); err != nil {
		revs.Close()
		return out, err
	}
	revs.Close()
	comps, err := s.txCurrentComps(ctx, tx)
	if err != nil {
		return out, err
	}
	managed, err := s.txManagedSet(ctx, tx)
	if err != nil {
		return out, err
	}
	for _, c := range comps {
		for _, it := range c.items {
			if it.Segment != id {
				continue
			}
			ref := CompRef{Agent: c.agent, Doc: c.doc, CompRev: c.rev, Managed: managed[compKey(c.agent, c.doc)]}
			switch it.Kind {
			case instructions.KindOverride:
				out.Overrides = append(out.Overrides, SegmentOverride{Agent: c.agent, Doc: c.doc, CompRev: c.rev,
					ForkRev: it.ForkRev, Drift: seg.Rev - it.ForkRev, Size: len(it.Body), Body: it.Body, Managed: ref.Managed})
				out.OverrideN++
			case instructions.KindSegment:
				out.Followers = append(out.Followers, ref)
				out.References++
			}
		}
	}
	if out.Revisions == nil {
		out.Revisions = []instructions.SegmentRevision{}
	}
	if out.Overrides == nil {
		out.Overrides = []SegmentOverride{}
	}
	if out.Followers == nil {
		out.Followers = []CompRef{}
	}
	return out, nil
}

// SegmentBody reads one stored revision of a segment.
func (s *Store) SegmentBody(ctx context.Context, id string, rev int) (instructions.SegmentRevision, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return instructions.SegmentRevision{}, err
	}
	defer tx.Rollback()
	var r instructions.SegmentRevision
	var at int64
	err = tx.QueryRowContext(ctx, "SELECT rev, body, author, promoted_from, created_at FROM segment_revisions WHERE segment_id=? AND rev=?", id, rev).
		Scan(&r.Rev, &r.Body, &r.Author, &r.PromotedFrom, &at)
	if err != nil {
		return r, fmt.Errorf("%w: %s@%d: %v", instructions.ErrNotFound, instructions.SegmentRef(id), rev, err)
	}
	r.SegmentID, r.CreatedAt = id, t(at)
	return r, nil
}

// compKey is the map key of one (agent, doc).
func compKey(agent, doc string) string { return agent + "/" + doc }

// txManagedSet loads which compositions are managed.
func (s *Store) txManagedSet(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT agent_id, doc, managed FROM compositions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var agent, doc string
		var m int
		if err := rows.Scan(&agent, &doc, &m); err != nil {
			return nil, err
		}
		out[compKey(agent, doc)] = m != 0
	}
	return out, rows.Err()
}

// RevisionRow is one row of GET .../revisions: who wrote it, why, whether it
// was reviewed, and which render it produced (0 when it changed no text, D10).
type RevisionRow struct {
	Rev        int                     `json:"rev"`
	Author     string                  `json:"author"`
	AuthorKind instructions.AuthorKind `json:"author_kind"`
	Note       string                  `json:"note"`
	ReviewedBy string                  `json:"reviewed_by"`
	ReviewedAt time.Time               `json:"reviewed_at"`
	CreatedAt  time.Time               `json:"created_at"`
	RenderSeq  int                     `json:"render_seq"`
	Items      int                     `json:"items"`
}

// CompositionRevisions pages one composition's revisions, newest first.
func (s *Store) CompositionRevisions(ctx context.Context, agent, doc, limit, cursor string) (Page[RevisionRow], error) {
	var out Page[RevisionRow]
	n, off, err := pageArgs(limit, cursor, 50, 200)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT r.rev, r.author, r.author_kind, r.note, r.reviewed_by, r.reviewed_at, r.created_at, r.items,"+
		" (SELECT seq FROM renders x WHERE x.agent_id=r.agent_id AND x.doc=r.doc AND x.comp_rev=r.rev ORDER BY x.seq DESC LIMIT 1)"+
		" FROM composition_revisions r WHERE r.agent_id=? AND r.doc=? ORDER BY r.rev DESC LIMIT ? OFFSET ?", agent, doc, n+1, off)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var row RevisionRow
		var kind, items string
		var rat, cat int64
		var seq sql.NullInt64
		if err := rows.Scan(&row.Rev, &row.Author, &kind, &row.Note, &row.ReviewedBy, &rat, &cat, &items, &seq); err != nil {
			return out, err
		}
		row.AuthorKind = instructions.AuthorKind(kind)
		if rat > 0 {
			row.ReviewedAt = t(rat)
		}
		row.CreatedAt = t(cat)
		row.RenderSeq = int(seq.Int64)
		if its, err := instructions.UnmarshalItems([]byte(items)); err == nil {
			row.Items = len(its)
		}
		out.Items = append(out.Items, row)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	full := len(out.Items) > n
	if full {
		out.Items = out.Items[:n]
	}
	if out.Items == nil {
		out.Items = []RevisionRow{}
	}
	out.NextCursor = nextCursor(off, n, len(out.Items), full)
	return out, nil
}

// RenderHead is one row of GET .../renders: a render without its text.
type RenderHead struct {
	Seq       int       `json:"seq"`
	CompRev   int       `json:"comp_rev"`
	Cause     string    `json:"cause"`
	CauseRef  string    `json:"cause_ref"`
	Size      int       `json:"size"`
	Digest    string    `json:"digest"`
	CreatedAt time.Time `json:"created_at"`
}

// CompositionRenders pages one composition's renders, newest first.
func (s *Store) CompositionRenders(ctx context.Context, agent, doc, limit, cursor string) (Page[RenderHead], error) {
	var out Page[RenderHead]
	n, off, err := pageArgs(limit, cursor, 50, 200)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT seq, comp_rev, cause, cause_ref, size, digest, created_at FROM renders"+
		" WHERE agent_id=? AND doc=? ORDER BY seq DESC LIMIT ? OFFSET ?", agent, doc, n+1, off)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r RenderHead
		var at int64
		if err := rows.Scan(&r.Seq, &r.CompRev, &r.Cause, &r.CauseRef, &r.Size, &r.Digest, &at); err != nil {
			return out, err
		}
		r.CreatedAt = t(at)
		out.Items = append(out.Items, r)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	full := len(out.Items) > n
	if full {
		out.Items = out.Items[:n]
	}
	if out.Items == nil {
		out.Items = []RenderHead{}
	}
	out.NextCursor = nextCursor(off, n, len(out.Items), full)
	return out, nil
}

// RenderText reads one stored render including its text.
func (s *Store) RenderText(ctx context.Context, agent, doc string, seq int) (instructions.RenderRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return instructions.RenderRow{}, err
	}
	defer tx.Rollback()
	return s.txRenderAt(ctx, tx, agent, doc, seq)
}

func (s *Store) txRenderAt(ctx context.Context, tx *sql.Tx, agent, doc string, seq int) (instructions.RenderRow, error) {
	var r instructions.RenderRow
	var cseq, compRev, size, at int64
	err := tx.QueryRowContext(ctx, "SELECT seq, comp_rev, cause, cause_ref, text, digest, size, created_at FROM renders"+
		" WHERE agent_id=? AND doc=? AND seq=?", agent, doc, seq).
		Scan(&cseq, &compRev, &r.Cause, &r.CauseRef, &r.Text, &r.Digest, &size, &at)
	if err != nil {
		return r, fmt.Errorf("%w: %s/%s has no render %d", instructions.ErrNotFound, agent, doc, seq)
	}
	r.AgentID, r.Doc = agent, doc
	r.Seq, r.CompRev, r.Size = int(cseq), int(compRev), int(size)
	r.CreatedAt = t(at)
	return r, nil
}

// RenderDiff answers GET .../diff?from=&to=. Both rows come back too, so the
// caller can show either side whole as well as the diff.
func (s *Store) RenderDiff(ctx context.Context, agent, doc string, from, to int) (instructions.Diff, instructions.RenderRow, instructions.RenderRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return instructions.Diff{}, instructions.RenderRow{}, instructions.RenderRow{}, err
	}
	defer tx.Rollback()
	a, err := s.txRenderAt(ctx, tx, agent, doc, from)
	if err != nil {
		return instructions.Diff{}, instructions.RenderRow{}, instructions.RenderRow{}, err
	}
	b, err := s.txRenderAt(ctx, tx, agent, doc, to)
	if err != nil {
		return instructions.Diff{}, instructions.RenderRow{}, instructions.RenderRow{}, err
	}
	return instructions.DiffRenders(from, a.Text, to, b.Text), a, b, nil
}

// ReviewEntry is one unreviewed revision with the render diff it caused.
type ReviewEntry struct {
	RevisionRow
	Agent   string            `json:"agent"`
	Doc     string            `json:"doc"`
	Diff    instructions.Diff `json:"diff"`
	Size    int               `json:"size"`
	Managed bool              `json:"managed"`
}

// ReviewQueue lists unreviewed revisions oldest first, each carrying the diff
// between the render it produced and the render before it. A revision that
// changed no text carries an empty diff (D10): it still needs reviewing, but
// there is nothing to read.
func (s *Store) ReviewQueue(ctx context.Context, limit, cursor string) (Page[ReviewEntry], error) {
	var out Page[ReviewEntry]
	n, off, err := pageArgs(limit, cursor, 50, 200)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT agent_id, doc, rev, author, author_kind, note, created_at, items"+
		" FROM composition_revisions WHERE reviewed_by='' ORDER BY created_at ASC, agent_id ASC, doc ASC, rev ASC LIMIT ? OFFSET ?", n+1, off)
	if err != nil {
		return out, err
	}
	var pending []ReviewEntry
	for rows.Next() {
		var e ReviewEntry
		var kind, items string
		var at int64
		if err := rows.Scan(&e.Agent, &e.Doc, &e.Rev, &e.Author, &kind, &e.Note, &at, &items); err != nil {
			rows.Close()
			return out, err
		}
		e.AuthorKind = instructions.AuthorKind(kind)
		e.CreatedAt = t(at)
		if its, err := instructions.UnmarshalItems([]byte(items)); err == nil {
			e.Items = len(its)
		}
		pending = append(pending, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()
	full := len(pending) > n
	if full {
		pending = pending[:n]
	}
	managed, err := s.txManagedSet(ctx, tx)
	if err != nil {
		return out, err
	}
	for _, e := range pending {
		e.Managed = managed[compKey(e.Agent, e.Doc)]
		seq, err := s.txRenderSeqForRev(ctx, tx, e.Agent, e.Doc, e.Rev)
		if err != nil {
			return out, err
		}
		e.RenderSeq = seq
		if seq > 0 {
			cur, prev, err := s.txRenderPair(ctx, tx, e.Agent, e.Doc, seq)
			if err != nil {
				return out, err
			}
			e.Size = cur.Size
			e.Diff = instructions.DiffRenders(prev.Seq, prev.Text, cur.Seq, cur.Text)
		} else {
			// D10: this revision produced no render row, so there is nothing to
			// read. Report an equal empty diff rather than leaving the zero
			// value, which the UI would have to guess at.
			e.Diff = instructions.Diff{Equal: true, Lines: []instructions.DiffLine{}}
		}
		out.Items = append(out.Items, e)
	}
	if out.Items == nil {
		out.Items = []ReviewEntry{}
	}
	out.NextCursor = nextCursor(off, n, len(out.Items), full)
	return out, nil
}

// ReviewCount is the Review tab badge (D5).
func (s *Store) ReviewCount(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM composition_revisions WHERE reviewed_by=''").Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) txRenderSeqForRev(ctx context.Context, tx *sql.Tx, agent, doc string, rev int) (int, error) {
	var seq sql.NullInt64
	err := tx.QueryRowContext(ctx, "SELECT seq FROM renders WHERE agent_id=? AND doc=? AND comp_rev=? ORDER BY seq DESC LIMIT 1", agent, doc, rev).Scan(&seq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return int(seq.Int64), nil
}

// txRenderPair loads one render and the highest render before it. The
// predecessor of seq 1 is an empty row, which reads as "all of this is new".
func (s *Store) txRenderPair(ctx context.Context, tx *sql.Tx, agent, doc string, seq int) (instructions.RenderRow, instructions.RenderRow, error) {
	cur, err := s.txRenderAt(ctx, tx, agent, doc, seq)
	if err != nil {
		return cur, instructions.RenderRow{}, err
	}
	var prev instructions.RenderRow
	var pseq, psize sql.NullInt64
	var ptext sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT seq, text, size FROM renders WHERE agent_id=? AND doc=? AND seq<? ORDER BY seq DESC LIMIT 1", agent, doc, seq).
		Scan(&pseq, &ptext, &psize)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return cur, prev, err
	}
	if err == nil {
		prev = instructions.RenderRow{AgentID: agent, Doc: doc, Seq: int(pseq.Int64), Text: ptext.String, Size: int(psize.Int64)}
	}
	return cur, prev, nil
}

// StatusRow is one row of GET /api/instructions/status: what an agent is
// meant to have against what it last read.
type StatusRow struct {
	Agent      string    `json:"agent"`
	Doc        string    `json:"doc"`
	Managed    bool      `json:"managed"`
	CompRev    int       `json:"comp_rev"`
	Seq        int       `json:"seq"`
	Digest     string    `json:"digest"`
	Size       int       `json:"size"`
	Unit       string    `json:"unit"`
	Limit      int       `json:"limit"`
	Warn       int       `json:"warn"`
	ReadSeq    int       `json:"read_seq"`
	ReadAt     time.Time `json:"read_at"`
	RenderAt   time.Time `json:"render_at"`
	Stale      bool      `json:"stale"`
	Unreviewed int       `json:"unreviewed"`
}

// StaleAfter is how long a managed agent may stay behind its current render
// before the status calls it stale (ten minutes). The clock
// starts when that render became current, which is when the agent's read of an
// older one stopped being enough.
const StaleAfter = 10 * time.Minute

// InstructionStatus reports every composition's current render against what
// the agent last read, one page at a time.
func (s *Store) InstructionStatus(ctx context.Context, limit, cursor string) (Page[StatusRow], error) {
	var out Page[StatusRow]
	n, off, err := pageArgs(limit, cursor, 50, 200)
	if err != nil {
		return out, err
	}
	all, err := s.allInstructionStatus(ctx)
	if err != nil {
		return out, err
	}
	out.Items, out.NextCursor = slicePage(all, n, off)
	return out, nil
}

func (s *Store) allInstructionStatus(ctx context.Context) ([]StatusRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	comps, err := tx.QueryContext(ctx, "SELECT c.agent_id, c.doc, c.managed, c.current_rev FROM compositions c ORDER BY c.agent_id, c.doc")
	if err != nil {
		return nil, err
	}
	type head struct {
		agent, doc string
		managed    bool
		rev        int
	}
	var heads []head
	for comps.Next() {
		var h head
		var m int
		if err := comps.Scan(&h.agent, &h.doc, &m, &h.rev); err != nil {
			comps.Close()
			return nil, err
		}
		h.managed = m != 0
		heads = append(heads, h)
	}
	if err := comps.Err(); err != nil {
		comps.Close()
		return nil, err
	}
	comps.Close()
	reads, err := tx.QueryContext(ctx, "SELECT agent_id, doc, seq, read_at FROM render_reads")
	if err != nil {
		return nil, err
	}
	type read struct {
		seq int
		at  time.Time
	}
	got := map[string]read{}
	for reads.Next() {
		var a, d string
		var seq, at int64
		if err := reads.Scan(&a, &d, &seq, &at); err != nil {
			reads.Close()
			return nil, err
		}
		got[compKey(a, d)] = read{seq: int(seq), at: t(at)}
	}
	if err := reads.Err(); err != nil {
		reads.Close()
		return nil, err
	}
	reads.Close()
	var out []StatusRow
	now := time.Now()
	for _, h := range heads {
		row, ok, err := s.txCurrentRender(ctx, tx, h.agent, h.doc)
		if err != nil {
			return nil, err
		}
		st := StatusRow{Agent: h.agent, Doc: h.doc, Managed: h.managed, CompRev: h.rev,
			Unit: instructions.Unit(h.doc), Limit: instructions.Max(h.doc), Warn: instructions.Warn(h.doc)}
		if ok {
			st.Seq, st.Digest, st.Size, st.RenderAt = row.Seq, row.Digest, row.Size, row.CreatedAt
		}
		if r, ok := got[compKey(h.agent, h.doc)]; ok {
			st.ReadSeq, st.ReadAt = r.seq, r.at
		}
		// Behind for more than StaleAfter: the current render is that old and
		// the agent's last read is of something earlier. A render that just
		// became current does not count yet, so a save does not make every
		// managed agent look broken before its sessions get a chance to
		// refresh.
		st.Stale = st.Managed && st.Seq > 0 && st.ReadSeq < st.Seq &&
			!st.RenderAt.IsZero() && now.Sub(st.RenderAt) > StaleAfter
		n, err := s.txUnreviewed(ctx, tx, h.agent, h.doc)
		if err != nil {
			return nil, err
		}
		st.Unreviewed = n
		out = append(out, st)
	}
	if out == nil {
		out = []StatusRow{}
	}
	return out, nil
}

func (s *Store) txUnreviewed(ctx context.Context, tx *sql.Tx, agent, doc string) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM composition_revisions WHERE agent_id=? AND doc=? AND reviewed_by=''", agent, doc).Scan(&n)
	return n, err
}

// LastRead is what an agent last read for one doc (0 and the zero time when
// it never read one).
func (s *Store) LastRead(ctx context.Context, agent, doc string) (int, time.Time, error) {
	var seq, at sql.NullInt64
	err := s.db.QueryRowContext(ctx, "SELECT seq, read_at FROM render_reads WHERE agent_id=? AND doc=?", agent, doc).Scan(&seq, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, nil
	}
	if err != nil {
		return 0, time.Time{}, err
	}
	return int(seq.Int64), t(at.Int64), nil
}

// CandidateHit is one agent's block inside a candidate group.
type CandidateHit struct {
	Agent   string `json:"agent"`
	Doc     string `json:"doc"`
	BlockID string `json:"block_id"`
	Title   string `json:"title"`
	Size    int    `json:"size"`
}

// Candidate is one group of blocks across agents that look like the same
// content, so they are worth turning into one shared segment.
type Candidate struct {
	Reason string         `json:"reason"` // "body" or "title"
	Title  string         `json:"title"`
	Size   int            `json:"size"`
	Agents int            `json:"agents"`
	Items  []CandidateHit `json:"items"`
}

// Candidates finds blocks of one doc that appear in more than one agent's
// current composition with an equal normalized body or an equal title.
func (s *Store) Candidates(ctx context.Context, doc, limit, cursor string) (Page[Candidate], error) {
	var out Page[Candidate]
	n, off, err := pageArgs(limit, cursor, 50, 200)
	if err != nil {
		return out, err
	}
	all, err := s.allCandidates(ctx, doc)
	if err != nil {
		return out, err
	}
	out.Items, out.NextCursor = slicePage(all, n, off)
	return out, nil
}

func (s *Store) allCandidates(ctx context.Context, doc string) ([]Candidate, error) {
	if !instructions.IsDoc(doc) {
		return nil, fmt.Errorf("%w: unknown doc %q", instructions.ErrInvalid, doc)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	comps, err := s.txCurrentComps(ctx, tx)
	if err != nil {
		return nil, err
	}
	groups := map[candKey][]CandidateHit{}
	var order []candKey
	add := func(k candKey, h CandidateHit) {
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], h)
	}
	for _, c := range comps {
		if c.doc != doc {
			continue
		}
		for _, it := range c.items {
			if it.Kind != instructions.KindBlock {
				continue
			}
			body := strings.TrimSpace(it.Body)
			if body == "" {
				continue
			}
			h := CandidateHit{Agent: c.agent, Doc: c.doc, BlockID: it.ID, Title: it.Title, Size: len(it.Body)}
			add(candKey{"body", body}, h)
			add(candKey{"title", strings.ToLower(strings.TrimSpace(it.Title))}, h)
		}
	}
	var out []Candidate
	for _, k := range order {
		hits := groups[k]
		agents := map[string]bool{}
		for _, h := range hits {
			agents[h.Agent] = true
		}
		if len(agents) < 2 {
			continue
		}
		// A title group is weaker evidence than a body group: when every block
		// in it is already grouped by body, the title group adds nothing.
		if k.what == "title" && allGroupedByBody(groups, hits) {
			continue
		}
		out = append(out, Candidate{Reason: k.what, Title: hits[0].Title, Size: hits[0].Size, Agents: len(agents), Items: hits})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Agents != out[j].Agents {
			return out[i].Agents > out[j].Agents
		}
		if out[i].Size != out[j].Size {
			return out[i].Size > out[j].Size
		}
		return out[i].Title < out[j].Title
	})
	if out == nil {
		out = []Candidate{}
	}
	return out, nil
}

// PreviewResult is POST /api/instructions/preview: what the item list would
// render to, without writing anything.
type PreviewResult struct {
	Text       string                        `json:"text"`
	Digest     string                        `json:"digest"`
	Size       int                           `json:"size"`
	Unit       string                        `json:"unit"`
	Limit      int                           `json:"limit"`
	Warn       int                           `json:"warn"`
	Seq        int                           `json:"seq"`
	Changed    bool                          `json:"changed"`
	Violations []instructions.LimitViolation `json:"violations"`
	Errors     []string                      `json:"errors"`
}

// Preview renders one item list for (agent, doc) exactly as a save would,
// checks it against D15 including the three persona docs together, and
// changes nothing. The seq reported is the one the next render would take.
func (s *Store) Preview(ctx context.Context, agent, doc string, items []instructions.Item) (PreviewResult, error) {
	var out PreviewResult
	if !instructions.IsDoc(doc) {
		return out, fmt.Errorf("%w: unknown doc %q", instructions.ErrInvalid, doc)
	}
	out.Unit, out.Limit, out.Warn = instructions.Unit(doc), instructions.Max(doc), instructions.Warn(doc)
	items, err := normalizeItems(items)
	if err != nil {
		// A caller error is reported in errors so the UI can show every
		// problem at once rather than failing the request.
		out.Errors = []string{err.Error()}
		return out, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err := s.checkSegmentRefs(ctx, tx, items); err != nil {
		out.Errors = []string{err.Error()}
		return out, nil
	}
	segs, err := s.txSegmentRevs(ctx, tx, segmentRefs(items))
	if err != nil {
		return out, err
	}
	curSeq, err := s.txMaxSeq(ctx, tx, agent, doc)
	if err != nil {
		return out, err
	}
	text, digest, size, err := instructions.Render(agent, doc, curSeq+1, items, segs)
	if err != nil {
		out.Errors = []string{err.Error()}
		return out, nil
	}
	out.Text, out.Digest, out.Size = text, digest, size
	out.Seq = curSeq + 1
	cur, ok, err := s.txCurrentRender(ctx, tx, agent, doc)
	if err != nil {
		return out, err
	}
	out.Changed = !ok || cur.Digest != digest
	total, err := s.txPersonaTotal(ctx, tx, agent, doc, size)
	if err != nil {
		return out, err
	}
	out.Violations = instructions.CheckRender(agent, doc, size, instructions.Size(doc, instructions.Body(text)), total)
	if out.Violations == nil {
		out.Violations = []instructions.LimitViolation{}
	}
	return out, nil
}

// candKey is one candidate group: either a body or a normalized title.
type candKey struct{ what, value string }

// allGroupedByBody reports whether every hit of a title group also sits in a
// body group, which makes the title group redundant.
func allGroupedByBody(groups map[candKey][]CandidateHit, hits []CandidateHit) bool {
	for _, h := range hits {
		if _, ok := groups[candKey{"body", strings.TrimSpace(h.Title)}]; !ok {
			return false
		}
	}
	return true
}
