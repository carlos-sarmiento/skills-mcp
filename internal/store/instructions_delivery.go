package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// ---------------------------------------------------------------------------
// Reads the delivery endpoint needs
// ---------------------------------------------------------------------------

// ManagedRenders returns the docs of one agent that are managed and have a
// render to deliver, as their manifest entries (D24). An unmanaged doc, or one
// with no render row, is absent: that absence is what tells the client bridge to
// stop delivering the file (D13).
func (s *Store) ManagedRenders(ctx context.Context, agent string) (map[string]instructions.RenderRef, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT doc FROM compositions WHERE agent_id=? AND managed=1", agent)
	if err != nil {
		return nil, err
	}
	var docs []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return nil, err
		}
		docs = append(docs, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]instructions.RenderRef{}
	for _, doc := range docs {
		row, ok, err := s.txCurrentRender(ctx, tx, agent, doc)
		if err != nil {
			return nil, err
		}
		if ok {
			out[doc] = instructions.RenderRef{Render: row.Seq, Digest: row.Digest}
		}
	}
	return out, nil
}

// renderReadUpsert records that an agent read one render of one doc. The row
// only ever moves forward, because it answers "has this agent seen the current
// render yet" for the browser's stale flag.
const renderReadUpsert = "INSERT INTO render_reads(agent_id,doc,seq,read_at) VALUES(?,?,?,?)" +
	" ON CONFLICT(agent_id,doc) DO UPDATE SET seq=excluded.seq, read_at=excluded.read_at WHERE excluded.seq >= render_reads.seq"

// ReadRender returns the exact stored text of one render whose digest is
// wantDigest, and records that the agent read it, in one transaction. Renders
// are append-only (D10), so a seq that is no longer current still answers with
// its own text for as long as anyone holds its URI.
//
// The digest is part of the lookup rather than a check the caller makes
// afterwards, for two reasons: a render URI addresses exactly one text, so a
// seq paired with a digest that is not that render's is simply not this row;
// and recording is the answer to "has this agent seen the current render",
// which a refused read must never advance.
//
// A mismatch returns the digest that row does hold, so a caller can say which
// digest the URI disagreed with, and records nothing.
func (s *Store) ReadRender(ctx context.Context, agent, doc string, seq int, wantDigest string) (text, digest string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, "SELECT text, digest FROM renders WHERE agent_id=? AND doc=? AND seq=?", agent, doc, seq).Scan(&text, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", instructions.ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if digest != wantDigest {
		return "", digest, fmt.Errorf("%w: render %d of %s/%s is %s, not %s", instructions.ErrNotFound, seq, agent, doc, digest, wantDigest)
	}
	if _, err := tx.ExecContext(ctx, renderReadUpsert, agent, doc, seq, now()); err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return text, digest, nil
}

// LastRenderRead returns the seq an agent last read for one doc, or 0 when it
// never read one. The browser API's stale flag reads it.
func (s *Store) LastRenderRead(ctx context.Context, agent, doc string) (int, error) {
	var seq sql.NullInt64
	err := s.db.QueryRowContext(ctx, "SELECT seq FROM render_reads WHERE agent_id=? AND doc=?", agent, doc).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return int(seq.Int64), nil
}

// SegmentHeads returns the current title, body, revision and archived flag of
// several segments in one query, keyed by id; an id that does not exist is
// absent from the map. The delivery tools use it to show an agent the shared
// text behind a plain reference and behind its own override, which is how it
// can see how far its fork has drifted (D19), and to report the shared_rev
// that edit_segment must be given.
func (s *Store) SegmentHeads(ctx context.Context, ids []string) (map[string]instructions.SegmentRev, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return s.txSegmentRevs(ctx, tx, ids)
}
