package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSourceCommitSkillLifecycle(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	src := Source{ID: "ext", Kind: "github", URL: "https://github.com/a/b.git", Branch: "main", TokenSealed: []byte{1, 2}}
	if err := s.AddSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSource(ctx, src); err == nil {
		t.Fatal("duplicate source accepted")
	}
	got, err := s.GetSource(ctx, "ext")
	if err != nil || !got.HasToken() || got.Branch != "main" {
		t.Fatalf("get = %+v %v", got, err)
	}
	sk := []Skill{{Name: "a", Description: "A", Dir: "a", Tags: []string{"docs", "office"}, Files: []File{{Path: "SKILL.md", Size: 3, SHA256: "x"}}}}
	if err := s.RecordCommit(ctx, "ext", "c1", "pending", time.Unix(1700000000, 0), sk, nil); err != nil {
		t.Fatal(err)
	}
	// Re-sync of the same commit keeps its scan state and skills.
	if err := s.SetScanResult(ctx, "ext", "c1", "flagged", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCommit(ctx, "ext", "c1", "pending", time.Time{}, sk, nil); err != nil {
		t.Fatal(err)
	}
	c, err := s.GetCommit(ctx, "ext", "c1")
	if err != nil || c.ScanState != "flagged" || c.ScanAttempts != 1 || c.CommittedAt.Unix() != 1700000000 {
		t.Fatalf("commit = %+v %v", c, err)
	}
	if tags, _ := s.Skills(ctx, "ext", "c1"); len(tags) != 1 || strings.Join(tags[0].Tags, ",") != "docs,office" {
		t.Fatalf("tags = %+v", tags)
	}
	skills, err := s.Skills(ctx, "ext", "c1")
	if err != nil || len(skills) != 1 || skills[0].Files[0].Path != "SKILL.md" {
		t.Fatalf("skills = %+v %v", skills, err)
	}
	// Re-sync under newer validation rules: the commit's skills and invalid
	// list follow the latest discovery, scan state stays.
	inv := []InvalidSkill{{Dir: "a", Name: "a", Problems: []string{"front matter updated is a YAML date; quote it"}}}
	if err := s.RecordCommit(ctx, "ext", "c1", "pending", time.Time{}, nil, inv); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCommit(ctx, "ext", "c1"); c.ScanState != "flagged" || len(c.InvalidSkills) != 1 || c.InvalidSkills[0].Dir != "a" {
		t.Fatalf("revalidated commit = %+v", c)
	}
	if left, _ := s.Skills(ctx, "ext", "c1"); len(left) != 0 {
		t.Fatalf("invalid skill still stored: %+v", left)
	}
	if err := s.RecordCommit(ctx, "ext", "c1", "pending", time.Time{}, sk, nil); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCommit(ctx, "ext", "c1"); len(c.InvalidSkills) != 0 {
		t.Fatalf("fixed commit still invalid: %+v", c.InvalidSkills)
	}
	st, _ := s.GetState(ctx, "ext")
	if st.HeadSHA != "c1" {
		t.Fatalf("head = %q", st.HeadSHA)
	}
	if err := s.Approve(ctx, "ext", "c1", "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCommit(ctx, "ext", "c1"); !c.Approved() {
		t.Fatal("not approved")
	}
	if err := s.Approve(ctx, "ext", "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approve missing = %v", err)
	}
	if err := s.Assign(ctx, "felix", "human:carlos", [][2]string{{"ext", "a"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveSource(ctx, "ext"); err != nil {
		t.Fatal(err)
	}
	if as, _ := s.Assignments(ctx, ""); len(as) != 0 {
		t.Fatalf("assignments survived source removal: %+v", as)
	}
	if sk, _ := s.Skills(ctx, "ext", "c1"); len(sk) != 0 {
		t.Fatal("skills survived source removal")
	}
}

// A database from the first release gains the new columns on open, and its
// rows read back with empty defaults.
func TestOpenMigratesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// schema is still the first release's; later columns come from migrate.
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	db.Exec("INSERT INTO sources(id,kind,url,branch,created_at,updated_at) VALUES('k','internal','u','main',1,1)")
	db.Exec("INSERT INTO commits(source_id,sha,fetched_at,scan_state) VALUES('k','c','1','not_needed')")
	db.Exec("INSERT INTO skills(source_id,sha,name,description,dir,files) VALUES('k','c','a','A','a','[]')")
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	c, err := s.GetCommit(ctx, "k", "c")
	if err != nil || !c.CommittedAt.IsZero() {
		t.Fatalf("commit = %+v %v", c, err)
	}
	if err := s.SetCommittedAt(ctx, "k", "c", time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCommit(ctx, "k", "c"); c.CommittedAt.Unix() != 1700000000 {
		t.Fatalf("backfill = %v", c.CommittedAt)
	}
	sk, err := s.Skills(ctx, "k", "c")
	if err != nil || len(sk) != 1 || len(sk[0].Tags) != 0 {
		t.Fatalf("skills = %+v %v", sk, err)
	}
	// Opening again is a no-op.
	s.Close()
	if s2, err := Open(path); err != nil {
		t.Fatal(err)
	} else {
		s2.Close()
	}
}

func TestAssignmentsAgentsOutbox(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if err := s.AddSource(ctx, Source{ID: "int", Kind: "internal", URL: "u", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	pairs := [][2]string{{"int", "a"}, {"int", "b"}}
	if err := s.Assign(ctx, "oli", "human:carlos", pairs); err != nil {
		t.Fatal(err)
	}
	if err := s.Assign(ctx, "oli", "human:carlos", pairs[:1]); err != nil {
		t.Fatal(err)
	}
	if as, _ := s.Assignments(ctx, "oli"); len(as) != 2 {
		t.Fatalf("assignments = %d", len(as))
	}
	if err := s.Unassign(ctx, "oli", pairs[1:]); err != nil {
		t.Fatal(err)
	}
	if as, _ := s.Assignments(ctx, "oli"); len(as) != 1 || as[0].SkillName != "a" {
		t.Fatalf("after unassign = %+v", as)
	}
	if err := s.SeeAgent(ctx, "felix"); err != nil {
		t.Fatal(err)
	}
	ag, _ := s.ListAgents(ctx)
	if len(ag) != 2 || ag[0].ID != "felix" || ag[0].FirstSeenAt.IsZero() {
		t.Fatalf("agents = %+v", ag)
	}
	if err := s.Enqueue(ctx, "e1", "{}"); err != nil {
		t.Fatal(err)
	}
	s.Enqueue(ctx, "e1", "{}")
	due, _ := s.DueOutbox(ctx)
	if len(due) != 1 {
		t.Fatalf("due = %d", len(due))
	}
	s.OutboxSent(ctx, "e1")
	if due, _ := s.DueOutbox(ctx); len(due) != 0 {
		t.Fatal("sent event still due")
	}
	if err := s.Audit(ctx, "human:carlos", "assign", map[string]string{"agent": "oli"}); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.RecentAudit(ctx, 10); len(a) != 1 || a[0].Action != "assign" {
		t.Fatalf("audit = %+v", a)
	}
}

func TestQueryAuditPagesAndFilters(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		s.Audit(ctx, "agent:felix", "assign", map[string]any{"agent": "oli", "n": i})
	}
	s.Audit(ctx, "human:carlos", "sync", map[string]string{"source": "kit_50%"})
	s.Audit(ctx, "human:carlos", "sync", map[string]string{"source": "kitX50y"})

	page1, err := s.QueryAudit(ctx, AuditQuery{Limit: 3})
	if err != nil || len(page1) != 3 || page1[0].ID <= page1[2].ID {
		t.Fatalf("page1 = %+v, %v", page1, err)
	}
	page2, _ := s.QueryAudit(ctx, AuditQuery{Limit: 3, Before: page1[2].ID})
	if len(page2) != 3 || page2[0].ID >= page1[2].ID {
		t.Fatalf("page2 = %+v", page2)
	}
	rest, _ := s.QueryAudit(ctx, AuditQuery{Limit: 3, Before: page2[2].ID})
	if len(rest) != 1 {
		t.Fatalf("last page = %d records", len(rest))
	}

	if a, _ := s.QueryAudit(ctx, AuditQuery{Limit: 50, Action: "sync"}); len(a) != 2 {
		t.Fatalf("action filter = %d", len(a))
	}
	if a, _ := s.QueryAudit(ctx, AuditQuery{Limit: 50, Principal: "agent:felix", Action: "assign"}); len(a) != 5 {
		t.Fatalf("principal filter = %d", len(a))
	}
	// % and _ in the search text are literal, not wildcards.
	if a, _ := s.QueryAudit(ctx, AuditQuery{Limit: 50, Text: "kit_50%"}); len(a) != 1 {
		t.Fatalf("literal text = %d, want 1", len(a))
	}
	if a, _ := s.QueryAudit(ctx, AuditQuery{Limit: 50, Text: "oli"}); len(a) != 5 {
		t.Fatalf("text in detail = %d", len(a))
	}
}
