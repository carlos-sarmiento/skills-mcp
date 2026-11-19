package gitsync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func repo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	os.MkdirAll(filepath.Join(dir, "s"), 0o755)
	os.WriteFile(filepath.Join(dir, "s", "SKILL.md"), []byte("---\nname: s\ndescription: d\n---\n"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(dir, "s", "leak"))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "one")
	return dir, "file://" + dir
}

func TestHeadFetchSnapshotPrune(t *testing.T) {
	ctx := context.Background()
	src, url := repo(t)
	g, err := New(t.TempDir(), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	head, err := g.Head(ctx, url, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := g.Fetch(ctx, "int", url, "main", "")
	if err != nil || sha != head {
		t.Fatalf("fetch = %s %v, head %s", sha, err, head)
	}
	if at, err := g.CommitTime(ctx, "int", sha); err != nil || at.IsZero() || time.Since(at) > time.Hour {
		t.Fatalf("commit time = %v %v", at, err)
	}
	dir, err := g.Snapshot(ctx, "int", sha)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "s", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "s", "leak")); !os.IsNotExist(err) {
		t.Fatal("symlink extracted")
	}
	if again, err := g.Snapshot(ctx, "int", sha); err != nil || again != dir {
		t.Fatal("snapshot not idempotent")
	}
	os.WriteFile(filepath.Join(src, "s", "SKILL.md"), []byte("---\nname: s\ndescription: d2\n---\n"), 0o644)
	git(t, src, "commit", "-qam", "two")
	sha2, err := g.Fetch(ctx, "int", url, "main", "")
	if err != nil || sha2 == sha {
		t.Fatalf("second fetch = %s %v", sha2, err)
	}
	if _, err := g.Snapshot(ctx, "int", sha2); err != nil {
		t.Fatal(err)
	}
	if n := len(g.Snapshots("int")); n != 2 {
		t.Fatalf("snapshots = %d", n)
	}
	if err := g.Prune("int", []string{sha2}, false); err != nil {
		t.Fatal(err)
	}
	if s := g.Snapshots("int"); len(s) != 1 || s[0] != sha2 {
		t.Fatalf("after prune = %v", s)
	}
	if _, err := g.Head(ctx, url, "nope", ""); err == nil {
		t.Fatal("missing branch accepted")
	}
	if _, err := g.Fetch(ctx, "../x", url, "main", ""); err == nil {
		t.Fatal("bad id accepted")
	}
	if err := g.Prune("int", nil, true); err != nil {
		t.Fatal(err)
	}
	if len(g.Snapshots("int")) != 0 {
		t.Fatal("remove left snapshots")
	}
}

func TestTokenNeverInError(t *testing.T) {
	g, _ := New(t.TempDir(), 10*time.Second)
	_, err := g.Head(context.Background(), "file:///nonexistent/secret-tok", "main", "secret-tok")
	if err == nil {
		t.Fatal("expected error")
	}
	if contains(err.Error(), "secret-tok") {
		t.Fatalf("token leaked: %v", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
