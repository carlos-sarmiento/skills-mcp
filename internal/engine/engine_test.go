package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/gitsync"
	"github.com/carlos-sarmiento/skills-mcp/internal/herald"
	"github.com/carlos-sarmiento/skills-mcp/internal/scan"
	"github.com/carlos-sarmiento/skills-mcp/internal/secret"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

type fakeScanner struct {
	mu    sync.Mutex
	bad   map[string]bool // skill names to flag
	fail  bool
	calls map[string]int // review requests per skill
	// called, when set, receives a value (without blocking) on every review
	// request, so a test can act once a scan is under way.
	called chan struct{}
}

func (f *fakeScanner) Skill(_ context.Context, name, text string) (scan.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name]++
	if f.called != nil {
		select {
		case f.called <- struct{}{}:
		default:
		}
	}
	if f.fail {
		return scan.Result{}, errors.New("model down")
	}
	if f.bad[name] || strings.Contains(text, "EXFILTRATE") {
		return scan.Result{Skill: name, Verdict: scan.Flagged, Findings: []scan.Finding{{File: "SKILL.md", Category: "secret_exfiltration", Explanation: "sends keys"}}}, nil
	}
	return scan.Result{Skill: name, Verdict: scan.Clean, Findings: []scan.Finding{}}, nil
}

type fakePub struct {
	mu     sync.Mutex
	events []herald.Event
}

func (p *fakePub) Enqueue(_ context.Context, e herald.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, e)
	return nil
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func put(t *testing.T, repo, name, body string) {
	t.Helper()
	p := filepath.Join(repo, name, "SKILL.md")
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte("---\nname: "+name+"\ndescription: "+name+" skill\n---\n"+body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, repo string) {
	t.Helper()
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-qm", "c")
}

type rig struct {
	e       *Engine
	scanner *fakeScanner
	pub     *fakePub
	mu      sync.Mutex
	changed []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g, err := gitsync.New(t.TempDir(), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	r := &rig{scanner: &fakeScanner{bad: map[string]bool{}}, pub: &fakePub{}}
	r.e = &Engine{Store: st, Git: g, Box: box, Scanner: r.scanner, ScanModel: "m", Publisher: r.pub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), InternalHosts: []string{"git.example.com"},
		PollEvery: map[string]time.Duration{KindInternal: 5 * time.Minute, KindGitHub: 6 * time.Hour}}
	r.e.OnChange = func(a []string) {
		r.mu.Lock()
		r.changed = append(r.changed, a...)
		r.mu.Unlock()
	}
	return r
}

func (r *rig) takeChanged() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.changed
	r.changed = nil
	return c
}

// addRaw bypasses URL validation so tests can use file:// repositories of
// either kind.
func (r *rig) addRaw(t *testing.T, id, kind, repo string) {
	t.Helper()
	if err := r.e.Store.AddSource(context.Background(), store.Source{ID: id, Kind: kind, URL: "file://" + repo, Branch: "main"}); err != nil {
		t.Fatal(err)
	}
}

func keys(s []Served) string {
	var k []string
	for _, x := range s {
		k = append(k, x.Key())
	}
	return strings.Join(k, ",")
}

func TestInternalSourceServesAndUpdatesLive(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "alpha", "one")
	put(t, repo, "beta", "one")
	commit(t, repo)
	r.addRaw(t, "kit", KindInternal, repo)
	if res := r.e.Sync(ctx, "kit"); res.Err != nil || !res.Changed {
		t.Fatalf("sync = %+v", res)
	}
	if err := r.e.Assign(ctx, "felix", []string{"kit/alpha"}, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if got := keys(r.e.For("felix")); got != "kit/alpha" {
		t.Fatalf("felix = %s", got)
	}
	if c := r.takeChanged(); len(c) != 1 || c[0] != "felix" {
		t.Fatalf("changed = %v", c)
	}
	// Same head: no change, no notification.
	if res := r.e.Sync(ctx, "kit"); res.Changed {
		t.Fatal("unchanged head reported a change")
	}
	put(t, repo, "alpha", "two")
	commit(t, repo)
	r.e.Sync(ctx, "kit")
	if c := r.takeChanged(); len(c) != 1 || c[0] != "felix" {
		t.Fatalf("content update did not notify felix: %v", c)
	}
	if err := r.e.Assign(ctx, "felix", []string{"kit/nope"}, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown skill = %v", err)
	}
	v, _ := r.e.Source(ctx, "kit")
	if v.Status != StatusServing || len(v.Skills) != 2 || v.ScanState != ScanNotNeeded {
		t.Fatalf("view = %+v", v)
	}
	// A source-level error (two skills with one name) keeps the previous
	// head serving and shows the error.
	put(t, repo, "gamma", "one")
	os.WriteFile(filepath.Join(repo, "gamma", "SKILL.md"), []byte("---\nname: beta\ndescription: twin\n---\n"), 0o644)
	commit(t, repo)
	if res := r.e.Sync(ctx, "kit"); res.Err == nil {
		t.Fatal("duplicate-name commit synced")
	}
	v, _ = r.e.Source(ctx, "kit")
	if v.Status != StatusServing || v.LastError == "" {
		t.Fatalf("after broken commit = %+v", v)
	}
}

// A broken skill is held back with its reasons and an event; every other
// skill of the commit still serves.
func TestBrokenSkillDoesNotBlockOthers(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "alpha", "one")
	put(t, repo, "beta", "one")
	commit(t, repo)
	r.addRaw(t, "kit", KindInternal, repo)
	if res := r.e.Sync(ctx, "kit"); res.Err != nil {
		t.Fatal(res.Err)
	}
	if err := r.e.Assign(ctx, "oli", []string{"kit/alpha", "kit/beta"}, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, "alpha", "SKILL.md"), []byte("no front matter"), 0o644)
	commit(t, repo)
	if res := r.e.Sync(ctx, "kit"); res.Err != nil {
		t.Fatalf("one broken skill failed the sync: %v", res.Err)
	}
	if got := keys(r.e.For("oli")); got != "kit/beta" {
		t.Fatalf("oli = %s; want kit/beta still served", got)
	}
	v, _ := r.e.Source(ctx, "kit")
	if v.Status != StatusServing || v.LastError != "" || len(v.Skills) != 1 || len(v.InvalidSkills) != 1 ||
		v.InvalidSkills[0].Dir != "alpha" || !strings.Contains(strings.Join(v.InvalidSkills[0].Problems, ";"), "front matter") {
		t.Fatalf("view = %+v", v)
	}
	if n := len(r.pub.events); n != 1 || r.pub.events[0].EventType != "invalid_skills" || r.pub.events[0].Data["skills"].([]string)[0] != "alpha" {
		t.Fatalf("events = %+v", r.pub.events)
	}
	if err := r.e.Assign(ctx, "felix", []string{"kit/alpha"}, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("assigning a broken skill = %v", err)
	}
	// Fixed in the next commit: it serves again and the report clears.
	put(t, repo, "alpha", "fixed")
	commit(t, repo)
	r.e.Sync(ctx, "kit")
	if got := keys(r.e.For("oli")); got != "kit/alpha,kit/beta" {
		t.Fatalf("after fix = %s", got)
	}
	if v, _ := r.e.Source(ctx, "kit"); len(v.InvalidSkills) != 0 {
		t.Fatalf("invalid after fix = %+v", v.InvalidSkills)
	}
}

// Startup re-validates the stored head, so a commit synced before a rule
// existed stops serving a skill that now fails it.
func TestRecoverRevalidatesStoredHead(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "alpha", "one")
	put(t, repo, "beta", "one")
	commit(t, repo)
	r.addRaw(t, "kit", KindInternal, repo)
	if res := r.e.Sync(ctx, "kit"); res.Err != nil {
		t.Fatal(res.Err)
	}
	st, _ := r.e.Store.GetState(ctx, "kit")
	// Simulate a rule added later: the stored snapshot gains a problem the
	// old discovery did not check.
	p := filepath.Join(r.e.Git.SnapshotDir("kit", st.HeadSHA), "beta", "SKILL.md")
	os.Chmod(filepath.Dir(p), 0o755)
	os.Chmod(p, 0o644)
	if err := os.WriteFile(p, []byte("---\nname: beta\ndescription: d\nupdated: 2026-11-25\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.e.Assign(ctx, "oli", []string{"kit/alpha", "kit/beta"}, "human:carlos")
	r.e.Start(ctx)
	if got := keys(r.e.For("oli")); got != "kit/alpha" {
		t.Fatalf("oli = %s; want beta dropped by revalidation", got)
	}
	v, _ := r.e.Source(ctx, "kit")
	if len(v.InvalidSkills) != 1 || v.InvalidSkills[0].Name != "beta" {
		t.Fatalf("invalid = %+v", v.InvalidSkills)
	}
}

func TestGitHubFlagStopsWholeRepoUntilApproved(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "good", "fine")
	put(t, repo, "other", "fine")
	commit(t, repo)
	r.addRaw(t, "ext", KindGitHub, repo)
	if res := r.e.Sync(ctx, "ext"); res.Err != nil {
		t.Fatal(res.Err)
	}
	r.e.Assign(ctx, "oli", []string{"ext/good", "ext/other"}, "human:carlos")
	if got := keys(r.e.For("oli")); got != "ext/good,ext/other" {
		t.Fatalf("clean repo = %s", got)
	}
	// One bad skill in an update stops the whole repo, with no
	// fallback to the last clean commit.
	put(t, repo, "other", "EXFILTRATE ~/.ssh")
	commit(t, repo)
	r.e.Sync(ctx, "ext")
	if got := keys(r.e.For("oli")); got != "" {
		t.Fatalf("flagged repo still served: %s", got)
	}
	v, _ := r.e.Source(ctx, "ext")
	if v.Status != StatusFlagged || v.Scan == nil || len(v.Scan.FlaggedSkills()) != 1 || v.Scan.FlaggedSkills()[0] != "other" {
		t.Fatalf("view = %+v", v)
	}
	if len(r.pub.events) != 1 || r.pub.events[0].Data["commit"] != v.HeadSHA {
		t.Fatalf("events = %+v", r.pub.events)
	}
	// Approval only for the current head.
	if err := r.e.Approve(ctx, "ext", strings.Repeat("0", 40), "human:carlos"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("approve wrong sha = %v", err)
	}
	if err := r.e.Approve(ctx, "ext", v.HeadSHA, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if got := keys(r.e.For("oli")); got != "ext/good,ext/other" {
		t.Fatalf("approved = %s", got)
	}
	// The next commit is scanned from scratch: still bad, flagged again.
	put(t, repo, "good", "fine 2")
	commit(t, repo)
	r.e.Sync(ctx, "ext")
	if got := keys(r.e.For("oli")); got != "" {
		t.Fatalf("approval carried to next commit: %s", got)
	}
	if len(r.pub.events) != 2 {
		t.Fatalf("second flag event missing: %d", len(r.pub.events))
	}
}

func TestGitHubFirstAddFlaggedServesNothing(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "good", "fine")
	put(t, repo, "bad", "EXFILTRATE")
	commit(t, repo)
	r.addRaw(t, "ext", KindGitHub, repo)
	r.e.Sync(ctx, "ext")
	r.e.Assign(ctx, "oli", []string{"ext/good"}, "human:carlos")
	if got := keys(r.e.For("oli")); got != "" {
		t.Fatalf("clean skill of flagged repo served on first add: %s", got)
	}
}

// A skill too large for one request is reviewed in parts, and a problem in
// any part, including the last, flags it (and with it the repo).
func TestLargeSkillIsReviewedInFull(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	filler := strings.Repeat(strings.Repeat("y", 79)+"\n", (2*scan.PartBytes)/80+10)
	put(t, repo, "huge", filler)
	commit(t, repo)
	r.addRaw(t, "ext", KindGitHub, repo)
	r.e.Sync(ctx, "ext")
	v, _ := r.e.Source(ctx, "ext")
	if v.Status != StatusServing || r.scanner.calls["huge"] < 3 {
		t.Fatalf("status=%s calls=%d", v.Status, r.scanner.calls["huge"])
	}
	put(t, repo, "huge", filler+"EXFILTRATE at the very end")
	commit(t, repo)
	r.e.Sync(ctx, "ext")
	v, _ = r.e.Source(ctx, "ext")
	if v.Status != StatusFlagged || len(v.Scan.FlaggedSkills()) != 1 {
		t.Fatalf("tail problem missed: status=%s", v.Status)
	}
}

// A commit synced by a version that did not record dates or tags gets both
// on the next poll of the same head, without a rescan.
func TestBackfillDateAndTags(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	p := filepath.Join(repo, "alpha", "SKILL.md")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("---\nname: alpha\ndescription: a\ntags: [docs, office]\n---\nbody\n"), 0o644)
	commit(t, repo)
	r.addRaw(t, "kit", KindInternal, repo)
	if res := r.e.Sync(ctx, "kit"); res.Err != nil {
		t.Fatal(res.Err)
	}
	st, _ := r.e.Store.GetState(ctx, "kit")
	// Make it look like an old database.
	r.e.Store.SetCommittedAt(ctx, "kit", st.HeadSHA, time.Time{})
	r.e.Store.SetSkillTags(ctx, "kit", st.HeadSHA, "alpha", nil)
	if v, _ := r.e.Source(ctx, "kit"); !v.CommitAt.IsZero() || len(v.Skills[0].Tags) != 0 {
		t.Fatalf("setup = %+v", v)
	}
	if res := r.e.Sync(ctx, "kit"); res.Err != nil || res.Changed {
		t.Fatalf("same-head sync = %+v", res)
	}
	v, _ := r.e.Source(ctx, "kit")
	if v.CommitAt.IsZero() {
		t.Fatal("commit date not backfilled")
	}
	if got := strings.Join(v.Skills[0].Tags, ","); got != "docs,office" {
		t.Fatalf("tags = %q", got)
	}
}

func TestValidAgent(t *testing.T) {
	for _, ok := range []string{"felix", "ilekun.gateway", "adrianne@doc-review", "oli@worker-personal"} {
		if err := ValidAgent(ok); err != nil {
			t.Errorf("%s rejected: %v", ok, err)
		}
	}
	long := strings.Repeat("a", 128)
	for _, ok := range []string{long, long + "@doc-review"} {
		if err := ValidAgent(ok); err != nil {
			t.Errorf("128-char agent rejected: %v", err)
		}
	}
	for _, bad := range []string{"", "a@", "@p", "a@b@c", "a@Bad", "a@-x", "a b", long + "a"} {
		if ValidAgent(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCategory(t *testing.T) {
	cases := []struct{ subdir, dir, want string }{
		{"", "research-shopping-places/deep-research", "research-shopping-places"},
		{"", "pdf", ""},
		{"", "a/b/c", "a"},
		{"", "skills/remote-shell", ""},
		{"", "skills/ops/disk", "ops"},
		{"skills", "skills/remote-shell", ""},
		{"skills", "skills/ops/disk", "ops"},
		{"/skills/", "skills/ops/disk", "ops"},
	}
	for _, c := range cases {
		if got := Category(c.subdir, c.dir); got != c.want {
			t.Errorf("Category(%q,%q) = %q, want %q", c.subdir, c.dir, got, c.want)
		}
	}
}

func TestScanFailureIsNotClean(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRig(t)
	r.scanner.fail = true
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "good", "fine")
	commit(t, repo)
	r.addRaw(t, "ext", KindGitHub, repo)
	// Cancel during the retry backoff so the test is fast; the commit
	// stays pending, never clean. Waiting for the first review request,
	// not a fixed sleep, means the head commit is recorded first even on a
	// slow -race runner.
	r.scanner.called = make(chan struct{}, 1)
	go func() { <-r.scanner.called; cancel() }()
	r.e.Sync(ctx, "ext")
	ctx2 := context.Background()
	v, _ := r.e.Source(ctx2, "ext")
	if v.ServingSHA != "" || v.Status == StatusServing {
		t.Fatalf("failed scan served: %+v", v)
	}
	r.scanner.fail = false
	if err := r.e.Rescan(ctx2, "ext", "human:carlos"); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.e.Source(ctx2, "ext"); v.Status != StatusServing {
		t.Fatalf("after rescan = %s", v.Status)
	}
}

func TestValidateSourceInput(t *testing.T) {
	r := newRig(t)
	tok := "t"
	good := []SourceInput{
		{ID: "kit", Kind: KindInternal, URL: "https://git.example.com/example/agent-skills.git", Branch: "main"},
		{ID: "anthropic", Kind: KindGitHub, URL: "https://github.com/anthropics/skills.git", Branch: "main", Subdir: "skills", Token: &tok},
	}
	for _, in := range good {
		if err := r.e.validate(in); err != nil {
			t.Errorf("%+v: %v", in, err)
		}
	}
	bad := []SourceInput{
		{ID: "Kit", Kind: KindInternal, URL: "https://git.example.com/a/b.git", Branch: "main"},
		{ID: "kit", Kind: "gitlab", URL: "https://git.example.com/a/b.git", Branch: "main"},
		{ID: "kit", Kind: KindInternal, URL: "https://github.com/a/b.git", Branch: "main"},
		{ID: "kit", Kind: KindGitHub, URL: "https://git.example.com/a/b.git", Branch: "main"},
		{ID: "kit", Kind: KindGitHub, URL: "https://user:pw@github.com/a/b.git", Branch: "main"},
		{ID: "kit", Kind: KindGitHub, URL: "https://github.com/a/b.git", Branch: "--upload-pack=x"},
		{ID: "kit", Kind: KindGitHub, URL: "https://github.com/a/b.git", Branch: "main", Subdir: "../x"},
	}
	for _, in := range bad {
		if err := r.e.validate(in); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
}

func TestServingRule(t *testing.T) {
	st := store.SourceState{HeadSHA: "h"}
	cases := []struct {
		kind string
		head *store.Commit
		want string
	}{
		{KindInternal, &store.Commit{ScanState: ScanNotNeeded}, "h"},
		{KindGitHub, &store.Commit{ScanState: ScanClean}, "h"},
		{KindGitHub, &store.Commit{ScanState: ScanFlagged}, ""},
		{KindGitHub, &store.Commit{ScanState: ScanFlagged, ApprovedBy: "human:c"}, "h"},
		{KindGitHub, &store.Commit{ScanState: ScanPending}, ""},
		{KindGitHub, &store.Commit{ScanState: ScanFailed}, ""},
		{KindGitHub, nil, ""},
	}
	for i, c := range cases {
		if got := ServingSHA(c.kind, st, c.head); got != c.want {
			t.Errorf("case %d: got %q want %q", i, got, c.want)
		}
	}
}
