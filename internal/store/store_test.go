package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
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
	sk := []Skill{{Name: "a", Description: "A", Dir: "a", Files: []File{{Path: "SKILL.md", Size: 3, SHA256: "x"}}}}
	if err := s.RecordCommit(ctx, "ext", "c1", "pending", sk); err != nil {
		t.Fatal(err)
	}
	// Re-sync of the same commit keeps its scan state and skills.
	if err := s.SetScanResult(ctx, "ext", "c1", "flagged", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCommit(ctx, "ext", "c1", "pending", nil); err != nil {
		t.Fatal(err)
	}
	c, err := s.GetCommit(ctx, "ext", "c1")
	if err != nil || c.ScanState != "flagged" || c.ScanAttempts != 1 {
		t.Fatalf("commit = %+v %v", c, err)
	}
	skills, err := s.Skills(ctx, "ext", "c1")
	if err != nil || len(skills) != 1 || skills[0].Files[0].Path != "SKILL.md" {
		t.Fatalf("skills = %+v %v", skills, err)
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

func TestAssignmentsHiddenAgentsOutbox(t *testing.T) {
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
	if err := s.SetHidden(ctx, "int", "a", true); err != nil {
		t.Fatal(err)
	}
	h, _ := s.Hidden(ctx)
	if !h["int"]["a"] {
		t.Fatal("not hidden")
	}
	s.SetHidden(ctx, "int", "a", false)
	if h, _ := s.Hidden(ctx); h["int"]["a"] {
		t.Fatal("still hidden")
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
