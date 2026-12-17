// Package store is skills-mcp's SQLite database: sources, commits, skills,
// assignments, agents, audit and the Herald outbox. One connection, so
// writes are serialized.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps the database.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS sources (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('internal','github')),
  url TEXT NOT NULL,
  branch TEXT NOT NULL,
  subdir TEXT NOT NULL DEFAULT '',
  token_sealed BLOB,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS source_state (
  source_id TEXT PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
  head_sha TEXT NOT NULL DEFAULT '',
  last_poll_at INTEGER NOT NULL DEFAULT 0,
  last_sync_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS commits (
  source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
  sha TEXT NOT NULL,
  fetched_at INTEGER NOT NULL,
  scan_state TEXT NOT NULL CHECK (scan_state IN ('not_needed','pending','clean','flagged','failed')),
  scan_report TEXT NOT NULL DEFAULT '',
  scan_attempts INTEGER NOT NULL DEFAULT 0,
  scanned_at INTEGER NOT NULL DEFAULT 0,
  approved_by TEXT NOT NULL DEFAULT '',
  approved_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (source_id, sha)
);
CREATE TABLE IF NOT EXISTS skills (
  source_id TEXT NOT NULL,
  sha TEXT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  dir TEXT NOT NULL,
  files TEXT NOT NULL,
  PRIMARY KEY (source_id, sha, name),
  FOREIGN KEY (source_id, sha) REFERENCES commits(source_id, sha) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agents (
  id TEXT PRIMARY KEY,
  added_by TEXT NOT NULL DEFAULT '',
  first_seen_at INTEGER NOT NULL DEFAULT 0,
  last_seen_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS assignments (
  agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
  skill_name TEXT NOT NULL,
  assigned_by TEXT NOT NULL,
  assigned_at INTEGER NOT NULL,
  PRIMARY KEY (agent_id, source_id, skill_name)
);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  principal TEXT NOT NULL,
  action TEXT NOT NULL,
  detail TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS principal_names (
  principal TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  seen_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS herald_outbox (
  event_id TEXT PRIMARY KEY,
  body TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL,
  sent_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
-- Composed agent instructions. Revisions and renders are
-- append-only; the only update is setting reviewed_* on a composition
-- revision. Compositions reference agents with no cascade, so an agent with
-- instruction history cannot be deleted (D23).
CREATE TABLE IF NOT EXISTS segments (
  id TEXT PRIMARY KEY,                   -- ^[a-z0-9][a-z0-9-]{1,47}$
  title TEXT NOT NULL,                   -- 1..80 code points
  current_rev INTEGER NOT NULL CHECK (current_rev >= 1),
  archived_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS segment_revisions (
  segment_id TEXT NOT NULL REFERENCES segments(id),
  rev INTEGER NOT NULL,
  body TEXT NOT NULL,
  author TEXT NOT NULL,
  promoted_from TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (segment_id, rev)
);
CREATE TABLE IF NOT EXISTS compositions (
  agent_id TEXT NOT NULL REFERENCES agents(id),   -- no cascade (D23)
  doc TEXT NOT NULL CHECK (doc IN ('agents','soul','identity','user')),
  managed INTEGER NOT NULL DEFAULT 0,
  current_rev INTEGER NOT NULL CHECK (current_rev >= 1),
  PRIMARY KEY (agent_id, doc)
);
CREATE TABLE IF NOT EXISTS composition_revisions (
  agent_id TEXT NOT NULL, doc TEXT NOT NULL, rev INTEGER NOT NULL,
  items TEXT NOT NULL,
  author TEXT NOT NULL,
  author_kind TEXT NOT NULL CHECK (author_kind IN ('human','agent','import','revert','promote')),
  note TEXT NOT NULL DEFAULT '',          -- <= 200 code points
  reviewed_by TEXT NOT NULL DEFAULT '', reviewed_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (agent_id, doc, rev),
  FOREIGN KEY (agent_id, doc) REFERENCES compositions(agent_id, doc)
);
CREATE TABLE IF NOT EXISTS renders (
  agent_id TEXT NOT NULL, doc TEXT NOT NULL, seq INTEGER NOT NULL,
  comp_rev INTEGER NOT NULL,
  cause TEXT NOT NULL CHECK (cause IN ('composition','segment','promote','revert')),
  cause_ref TEXT NOT NULL,               -- e.g. "segment:red-lines@7"
  text TEXT NOT NULL, digest TEXT NOT NULL, size INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (agent_id, doc, seq),
  FOREIGN KEY (agent_id, doc) REFERENCES compositions(agent_id, doc)
);
CREATE TABLE IF NOT EXISTS render_reads (
  agent_id TEXT NOT NULL, doc TEXT NOT NULL,
  seq INTEGER NOT NULL, read_at INTEGER NOT NULL,
  PRIMARY KEY (agent_id, doc)
);
`

// Open opens (creating if needed) the database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// addedColumns were added after the first release; each is added once.
var addedColumns = []struct{ table, column, decl string }{
	{"commits", "committed_at", "INTEGER NOT NULL DEFAULT 0"},
	{"skills", "tags", "TEXT NOT NULL DEFAULT '[]'"},
	{"commits", "invalid_skills", "TEXT NOT NULL DEFAULT '[]'"},
	// A global segment is a rule for every agent: it is added to every
	// AGENTS.md composition, including ones created later (share_instruction).
	{"segments", "global", "INTEGER NOT NULL DEFAULT 0"},
}

func migrate(db *sql.DB) error {
	// The global "hidden" switch was removed: unticking
	// a skill for every agent does the same.
	if _, err := db.Exec("DROP TABLE IF EXISTS skill_settings"); err != nil {
		return err
	}
	for _, c := range addedColumns {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?", c.table, c.column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec("ALTER TABLE " + c.table + " ADD COLUMN " + c.column + " " + c.decl); err != nil {
				return err
			}
		}
	}
	return nil
}

func unixOf(x time.Time) int64 {
	if x.IsZero() {
		return 0
	}
	return x.Unix()
}

func tagsJSON(tags []string) string {
	if tags == nil {
		tags = []string{}
	}
	b, _ := json.Marshal(tags)
	return string(b)
}

// SetCommittedAt fills in a commit's date (for commits synced before dates
// were recorded).
func (s *Store) SetCommittedAt(ctx context.Context, sourceID, sha string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE commits SET committed_at=? WHERE source_id=? AND sha=?", unixOf(at), sourceID, sha)
	return err
}

// SetValidation records a re-validation of a stored commit: the current
// invalid list replaces the old one, and skills that no longer pass are
// removed from the commit's servable skills (revalidating commits synced
// before a check existed). Valid skills already stored are kept as they are.
func (s *Store) SetValidation(ctx context.Context, sourceID, sha string, valid []string, invalid []InvalidSkill) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE commits SET invalid_skills=? WHERE source_id=? AND sha=?", invalidJSON(invalid), sourceID, sha); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, n := range valid {
		keep[n] = true
	}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM skills WHERE source_id=? AND sha=?", sourceID, sha)
	if err != nil {
		return err
	}
	var drop []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		if !keep[n] {
			drop = append(drop, n)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range drop {
		if _, err := tx.ExecContext(ctx, "DELETE FROM skills WHERE source_id=? AND sha=? AND name=?", sourceID, sha, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetSkillTags records the tags of one skill at one commit.
func (s *Store) SetSkillTags(ctx context.Context, sourceID, sha, name string, tags []string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE skills SET tags=? WHERE source_id=? AND sha=? AND name=?", tagsJSON(tags), sourceID, sha, name)
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func now() int64 { return time.Now().Unix() }

// Source is a tracked repository. TokenSealed is never returned to callers
// outside the engine.
type Source struct {
	ID, Kind, URL, Branch, Subdir string
	TokenSealed                   []byte
	CreatedAt, UpdatedAt          time.Time
}

// HasToken reports whether a token is set.
func (s Source) HasToken() bool { return len(s.TokenSealed) > 0 }

// SourceState is the sync state of a source.
type SourceState struct {
	HeadSHA                string
	LastPollAt, LastSyncAt time.Time
	LastError              string
}

// Commit is a fetched commit and its scan.
type Commit struct {
	SourceID, SHA         string
	FetchedAt             time.Time
	CommittedAt           time.Time // the commit's own committer date
	ScanState, ScanReport string
	ScanAttempts          int
	ScannedAt             time.Time
	ApprovedBy            string
	ApprovedAt            time.Time
	// InvalidSkills are skill directories of this commit that failed
	// validation and are never served, each with its reasons.
	InvalidSkills []InvalidSkill
}

// InvalidSkill is a skill directory that cannot be served.
type InvalidSkill struct {
	Dir      string   `json:"dir"`
	Name     string   `json:"name,omitempty"`
	Problems []string `json:"problems"`
}

func invalidJSON(v []InvalidSkill) string {
	if v == nil {
		v = []InvalidSkill{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Approved reports whether the owner approved this flagged commit.
func (c Commit) Approved() bool { return c.ApprovedBy != "" }

// File is one file of a skill.
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Skill is a skill found in one commit.
type Skill struct {
	SourceID, SHA, Name, Description, Dir string
	Tags                                  []string // from SKILL.md front matter
	Files                                 []File
}

// Assignment is one agent's access to one skill.
type Assignment struct {
	AgentID, SourceID, SkillName, AssignedBy string
	AssignedAt                               time.Time
}

// Agent is a known agent.
type Agent struct {
	ID, AddedBy             string
	FirstSeenAt, LastSeenAt time.Time
}

func t(u int64) time.Time {
	if u == 0 {
		return time.Time{}
	}
	return time.Unix(u, 0).UTC()
}

// AddSource inserts a new source and its empty state.
func (s *Store) AddSource(ctx context.Context, src Source) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO sources(id,kind,url,branch,subdir,token_sealed,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
		src.ID, src.Kind, src.URL, src.Branch, src.Subdir, src.TokenSealed, n, n); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO source_state(source_id) VALUES(?)`, src.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateSource replaces url/branch/subdir and, when setToken is true, the token.
func (s *Store) UpdateSource(ctx context.Context, src Source, setToken bool) error {
	q := `UPDATE sources SET url=?, branch=?, subdir=?, updated_at=? WHERE id=?`
	args := []any{src.URL, src.Branch, src.Subdir, now(), src.ID}
	if setToken {
		q = `UPDATE sources SET url=?, branch=?, subdir=?, updated_at=?, token_sealed=? WHERE id=?`
		args = []any{src.URL, src.Branch, src.Subdir, now(), src.TokenSealed, src.ID}
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	return affected(res)
}

// RemoveSource deletes a source and everything that depends on it.
func (s *Store) RemoveSource(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE id=?`, id)
	if err != nil {
		return err
	}
	return affected(res)
}

func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

const sourceCols = `id,kind,url,branch,subdir,token_sealed,created_at,updated_at`

func scanSource(r interface{ Scan(...any) error }) (Source, error) {
	var src Source
	var c, u int64
	err := r.Scan(&src.ID, &src.Kind, &src.URL, &src.Branch, &src.Subdir, &src.TokenSealed, &c, &u)
	src.CreatedAt, src.UpdatedAt = t(c), t(u)
	return src, err
}

// GetSource returns one source.
func (s *Store) GetSource(ctx context.Context, id string) (Source, error) {
	src, err := scanSource(s.db.QueryRowContext(ctx, `SELECT `+sourceCols+` FROM sources WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	return src, err
}

// ListSources returns every source ordered by ID.
func (s *Store) ListSources(ctx context.Context) ([]Source, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sourceCols+` FROM sources ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// GetState returns a source's sync state.
func (s *Store) GetState(ctx context.Context, id string) (SourceState, error) {
	var st SourceState
	var p, y int64
	err := s.db.QueryRowContext(ctx, `SELECT head_sha,last_poll_at,last_sync_at,last_error FROM source_state WHERE source_id=?`, id).Scan(&st.HeadSHA, &p, &y, &st.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	st.LastPollAt, st.LastSyncAt = t(p), t(y)
	return st, err
}

// ClearHead forgets a source's head so the next sync starts over. Commit
// rows (with scans and approvals) are kept.
func (s *Store) ClearHead(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE source_state SET head_sha='' WHERE source_id=?`, id)
	return err
}

// MarkPolled records a poll and its error ("" for success).
func (s *Store) MarkPolled(ctx context.Context, id, errText string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE source_state SET last_poll_at=?, last_error=? WHERE source_id=?`, now(), errText, id)
	return err
}

// RecordCommit stores a newly synced commit with its skills and moves the
// source head to it, in one transaction. An existing commit row is kept
// (its scan and approval survive a re-sync).
func (s *Store) RecordCommit(ctx context.Context, sourceID, sha, scanState string, committedAt time.Time, skills []Skill, invalid []InvalidSkill) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n := now()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO commits(source_id,sha,fetched_at,scan_state,committed_at,invalid_skills) VALUES(?,?,?,?,?,?)`, sourceID, sha, n, scanState, unixOf(committedAt), invalidJSON(invalid))
	if err != nil {
		return err
	}
	if added, _ := res.RowsAffected(); added == 0 {
		// The commit is already known (a revert to it, or a re-sync after
		// the cache was lost). Its bytes are the same, but the validation
		// rules may not be: apply this discovery's result so a skill that
		// now fails stops serving and one that now passes serves again.
		// Scan state and approval stay on the commit row.
		if _, err := tx.ExecContext(ctx, "UPDATE commits SET invalid_skills=? WHERE source_id=? AND sha=?", invalidJSON(invalid), sourceID, sha); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM skills WHERE source_id=? AND sha=?", sourceID, sha); err != nil {
			return err
		}
	}
	for _, sk := range skills {
		files, err := json.Marshal(sk.Files)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO skills(source_id,sha,name,description,dir,files,tags) VALUES(?,?,?,?,?,?,?)`,
			sourceID, sha, sk.Name, sk.Description, sk.Dir, string(files), tagsJSON(sk.Tags)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE source_state SET head_sha=?, last_sync_at=?, last_poll_at=?, last_error='' WHERE source_id=?`, sha, n, n, sourceID); err != nil {
		return err
	}
	return tx.Commit()
}

const commitCols = `source_id,sha,fetched_at,scan_state,scan_report,scan_attempts,scanned_at,approved_by,approved_at,committed_at,invalid_skills`

func scanCommit(r interface{ Scan(...any) error }) (Commit, error) {
	var c Commit
	var f, sc, a, ca int64
	var inv string
	err := r.Scan(&c.SourceID, &c.SHA, &f, &c.ScanState, &c.ScanReport, &c.ScanAttempts, &sc, &c.ApprovedBy, &a, &ca, &inv)
	c.FetchedAt, c.ScannedAt, c.ApprovedAt, c.CommittedAt = t(f), t(sc), t(a), t(ca)
	if err == nil {
		if jerr := json.Unmarshal([]byte(inv), &c.InvalidSkills); jerr != nil {
			c.InvalidSkills = nil
		}
	}
	return c, err
}

// GetCommit returns one commit.
func (s *Store) GetCommit(ctx context.Context, sourceID, sha string) (Commit, error) {
	c, err := scanCommit(s.db.QueryRowContext(ctx, `SELECT `+commitCols+` FROM commits WHERE source_id=? AND sha=?`, sourceID, sha))
	if errors.Is(err, sql.ErrNoRows) {
		return Commit{}, ErrNotFound
	}
	return c, err
}

// CommitsByState returns commits in one scan state, oldest first.
func (s *Store) CommitsByState(ctx context.Context, state string) ([]Commit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+commitCols+` FROM commits WHERE scan_state=? ORDER BY fetched_at`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Commit
	for rows.Next() {
		c, err := scanCommit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetScanResult stores a finished scan (clean, flagged or failed).
func (s *Store) SetScanResult(ctx context.Context, sourceID, sha, state, report string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE commits SET scan_state=?, scan_report=?, scanned_at=?, scan_attempts=scan_attempts+1 WHERE source_id=? AND sha=?`,
		state, report, now(), sourceID, sha)
	if err != nil {
		return err
	}
	return affected(res)
}

// Approve records the operator's approval of a flagged commit.
func (s *Store) Approve(ctx context.Context, sourceID, sha, by string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE commits SET approved_by=?, approved_at=? WHERE source_id=? AND sha=? AND scan_state='flagged'`, by, now(), sourceID, sha)
	if err != nil {
		return err
	}
	return affected(res)
}

// Skills returns the skills of one commit ordered by name.
func (s *Store) Skills(ctx context.Context, sourceID, sha string) ([]Skill, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source_id,sha,name,description,dir,files,tags FROM skills WHERE source_id=? AND sha=? ORDER BY name`, sourceID, sha)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Skill
	for rows.Next() {
		var sk Skill
		var files, tags string
		if err := rows.Scan(&sk.SourceID, &sk.SHA, &sk.Name, &sk.Description, &sk.Dir, &files, &tags); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tags), &sk.Tags); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(files), &sk.Files); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

// PruneCommits deletes commits of a source other than keep.
func (s *Store) PruneCommits(ctx context.Context, sourceID string, keep []string) error {
	q := `DELETE FROM commits WHERE source_id=?`
	args := []any{sourceID}
	for _, k := range keep {
		q += ` AND sha<>?`
		args = append(args, k)
	}
	_, err := s.db.ExecContext(ctx, q, args...)
	return err
}

// SeeAgent records that an agent called /mcp.
func (s *Store) SeeAgent(ctx context.Context, id string) error {
	n := now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO agents(id,first_seen_at,last_seen_at) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET last_seen_at=excluded.last_seen_at, first_seen_at=CASE WHEN agents.first_seen_at=0 THEN excluded.first_seen_at ELSE agents.first_seen_at END`, id, n, n)
	return err
}

// AddAgent records an agent added by hand.
func (s *Store) AddAgent(ctx context.Context, id, by string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agents(id,added_by) VALUES(?,?) ON CONFLICT(id) DO NOTHING`, id, by)
	return err
}

// RemoveAgent deletes an agent and its assignments. An agent with any
// composed instruction history cannot be deleted (D23): its compositions,
// revisions and renders are kept, and deleting the agent would leave rows
// whose agent no longer exists or silently drop an audit trail the owner curated.
// webapi maps this to 409 instruction_history.
func (s *Store) RemoveAgent(ctx context.Context, id string) error {
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM compositions WHERE agent_id=?", id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: %s has %d composed instruction%s", instructions.ErrInstructionHistory, id, n, plural(n))
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM agents WHERE id=?`, id)
	if err != nil {
		return err
	}
	return affected(res)
}

// plural is the small helper audit and error text uses.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ListAgents returns every agent ordered by ID.
func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,added_by,first_seen_at,last_seen_at FROM agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		var a Agent
		var f, l int64
		if err := rows.Scan(&a.ID, &a.AddedBy, &f, &l); err != nil {
			return nil, err
		}
		a.FirstSeenAt, a.LastSeenAt = t(f), t(l)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Assign gives agent the skills (source, name); it creates the agent row if
// needed. Existing assignments are kept.
func (s *Store) Assign(ctx context.Context, agentID, by string, skills [][2]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO agents(id,added_by) VALUES(?,?) ON CONFLICT(id) DO NOTHING`, agentID, by); err != nil {
		return err
	}
	n := now()
	for _, sk := range skills {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO assignments(agent_id,source_id,skill_name,assigned_by,assigned_at) VALUES(?,?,?,?,?)`, agentID, sk[0], sk[1], by, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Unassign removes the skills from agent.
func (s *Store) Unassign(ctx context.Context, agentID string, skills [][2]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, sk := range skills {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE agent_id=? AND source_id=? AND skill_name=?`, agentID, sk[0], sk[1]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Assignments returns every assignment, or one agent's when agentID != "".
func (s *Store) Assignments(ctx context.Context, agentID string) ([]Assignment, error) {
	q := `SELECT agent_id,source_id,skill_name,assigned_by,assigned_at FROM assignments`
	var args []any
	if agentID != "" {
		q += ` WHERE agent_id=?`
		args = append(args, agentID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY agent_id,source_id,skill_name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Assignment
	for rows.Next() {
		var a Assignment
		var at int64
		if err := rows.Scan(&a.AgentID, &a.SourceID, &a.SkillName, &a.AssignedBy, &at); err != nil {
			return nil, err
		}
		a.AssignedAt = t(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Audit appends an audit record. detail must be JSON-marshalable and must
// never contain a token.
func (s *Store) Audit(ctx context.Context, principal, action string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO audit(at,principal,action,detail) VALUES(?,?,?,?)`, now(), principal, action, string(b))
	return err
}

// RememberName records the display name the gateway gave a principal, so
// the activity log can show names instead of subject IDs.
func (s *Store) RememberName(ctx context.Context, principal, name string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO principal_names(principal,name,seen_at) VALUES(?,?,?)
ON CONFLICT(principal) DO UPDATE SET name=excluded.name, seen_at=excluded.seen_at`, principal, name, now())
	return err
}

// Names returns the last known display name of each given principal that
// has one.
func (s *Store) Names(ctx context.Context, principals []string) (map[string]string, error) {
	out := map[string]string{}
	if len(principals) == 0 {
		return out, nil
	}
	args := make([]any, len(principals))
	for i, p := range principals {
		args[i] = p
	}
	rows, err := s.db.QueryContext(ctx, `SELECT principal, name FROM principal_names WHERE principal IN (?`+strings.Repeat(",?", len(principals)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p, n string
		if err := rows.Scan(&p, &n); err != nil {
			return nil, err
		}
		out[p] = n
	}
	return out, rows.Err()
}

// AuditEntry is one audit record.
type AuditEntry struct {
	ID                        int64
	At                        time.Time
	Principal, Action, Detail string
}

// AuditQuery selects audit records, newest first. Before, when set, returns
// only records older than that ID (keyset paging). Action and Principal match
// exactly; Text matches anywhere in the action, principal or detail.
type AuditQuery struct {
	Limit     int
	Before    int64
	Action    string
	Principal string
	Text      string
}

// RecentAudit returns the newest limit records.
func (s *Store) RecentAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	return s.QueryAudit(ctx, AuditQuery{Limit: limit})
}

// QueryAudit returns the records q selects, newest first.
func (s *Store) QueryAudit(ctx context.Context, q AuditQuery) ([]AuditEntry, error) {
	where := []string{"1=1"}
	var args []any
	if q.Before > 0 {
		where = append(where, "id < ?")
		args = append(args, q.Before)
	}
	if q.Action != "" {
		where = append(where, "action = ?")
		args = append(args, q.Action)
	}
	if q.Principal != "" {
		where = append(where, "principal = ?")
		args = append(args, q.Principal)
	}
	if q.Text != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q.Text) + "%"
		where = append(where, `(action LIKE ? ESCAPE '\' OR principal LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	args = append(args, q.Limit)
	rows, err := s.db.QueryContext(ctx, `SELECT id,at,principal,action,detail FROM audit WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Principal, &e.Action, &e.Detail); err != nil {
			return nil, err
		}
		e.At = t(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// OutboxItem is a pending Herald event.
type OutboxItem struct {
	EventID, Body string
	Attempts      int
}

// Enqueue stores an event for delivery; a repeated event ID is ignored.
func (s *Store) Enqueue(ctx context.Context, eventID, body string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO herald_outbox(event_id,body,next_attempt_at) VALUES(?,?,?)`, eventID, body, now())
	return err
}

// DueOutbox returns unsent events whose next attempt is due.
func (s *Store) DueOutbox(ctx context.Context) ([]OutboxItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT event_id,body,attempts FROM herald_outbox WHERE sent_at=0 AND next_attempt_at<=? ORDER BY next_attempt_at LIMIT 50`, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		var o OutboxItem
		if err := rows.Scan(&o.EventID, &o.Body, &o.Attempts); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OutboxSent marks an event delivered.
func (s *Store) OutboxSent(ctx context.Context, eventID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE herald_outbox SET sent_at=?, last_error='' WHERE event_id=?`, now(), eventID)
	return err
}

// OutboxRetry records a failed attempt and schedules the next one.
func (s *Store) OutboxRetry(ctx context.Context, eventID, errText string, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE herald_outbox SET attempts=attempts+1, last_error=?, next_attempt_at=? WHERE event_id=?`, errText, next.Unix(), eventID)
	return err
}
