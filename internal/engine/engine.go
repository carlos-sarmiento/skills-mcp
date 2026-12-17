// Package engine owns sources: syncing, scanning, the serving rule, and
// each agent's effective skill set. Every change that can alter what an
// agent sees ends in Changed(), which recomputes sets and notifies the
// agents whose set changed.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/discover"
	"github.com/carlos-sarmiento/skills-mcp/internal/gitsync"
	"github.com/carlos-sarmiento/skills-mcp/internal/herald"
	"github.com/carlos-sarmiento/skills-mcp/internal/scan"
	"github.com/carlos-sarmiento/skills-mcp/internal/secret"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Source kinds.
const (
	KindInternal = "internal"
	KindGitHub   = "github"
)

// Scan states.
const (
	ScanNotNeeded = "not_needed"
	ScanPending   = "pending"
	ScanClean     = "clean"
	ScanFlagged   = "flagged"
	ScanFailed    = "failed"
)

// Status values shown for a source.
const (
	StatusServing     = "serving"
	StatusNeverSynced = "never_synced"
	StatusScanPending = "scan_pending"
	StatusScanFailed  = "scan_failed"
	StatusFlagged     = "flagged"
)

// ErrInvalid wraps caller errors (bad input).
var ErrInvalid = errors.New("invalid request")

var (
	idRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	branchRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	agentRe  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}(@[a-z0-9][a-z0-9-]{0,31})?$`)
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Scanner is the model client (scan.Client in production).
type Scanner interface {
	Skill(ctx context.Context, name, text string) (scan.Result, error)
}

// Publisher queues Herald events (herald.Client in production).
type Publisher interface {
	Enqueue(ctx context.Context, e herald.Event) error
}

// Engine is the single owner of source state.
type Engine struct {
	Store         *store.Store
	Git           *gitsync.Git
	Box           *secret.Box
	Scanner       Scanner
	ScanModel     string
	Publisher     Publisher
	Log           *slog.Logger
	PollEvery     map[string]time.Duration // by kind
	InternalHosts []string                 // hosts allowed for internal sources

	// OnChange is called with the agents whose effective set changed.
	OnChange func(agents []string)

	locks sync.Map // source ID -> *sync.Mutex
	mu    sync.Mutex
	sets  map[string]map[string]Served // agent -> key -> served skill
	idx   map[string]indexed           // skill key -> search text
	wake  chan string
}

// Served is one skill as served to agents.
type Served struct {
	SourceID string
	SHA      string
	Skill    store.Skill
	Dir      string // absolute snapshot dir of the skill
}

// Key is the stable skill key "<source>/<name>".
func (s Served) Key() string { return s.SourceID + "/" + s.Skill.Name }

func (e *Engine) lock(id string) *sync.Mutex {
	m, _ := e.locks.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// ServingSHA picks the commit a source serves, after the safety scan. Internal
// sources serve their latest synced head. GitHub sources serve their head
// only when it is clean or flagged-and-approved at that exact commit;
// otherwise nothing — never an older commit.
func ServingSHA(kind string, st store.SourceState, head *store.Commit) string {
	if st.HeadSHA == "" || head == nil {
		return ""
	}
	if kind == KindInternal {
		return st.HeadSHA
	}
	switch head.ScanState {
	case ScanClean:
		return st.HeadSHA
	case ScanFlagged:
		if head.Approved() {
			return st.HeadSHA
		}
	}
	return ""
}

// Status describes a source for people.
func Status(kind string, st store.SourceState, head *store.Commit) string {
	switch {
	case st.HeadSHA == "" || head == nil:
		return StatusNeverSynced
	case kind == KindInternal:
		return StatusServing
	case head.ScanState == ScanClean:
		return StatusServing
	case head.ScanState == ScanFlagged && head.Approved():
		return StatusServing
	case head.ScanState == ScanFlagged:
		return StatusFlagged
	case head.ScanState == ScanFailed:
		return StatusScanFailed
	default:
		return StatusScanPending
	}
}

// SourceInput is an add/update request. Token nil leaves it unchanged on
// update; a pointer to "" clears it.
type SourceInput struct {
	ID, Kind, URL, Branch, Subdir string
	Token                         *string
}

func (e *Engine) validate(in SourceInput) error {
	if !idRe.MatchString(in.ID) {
		return invalid("id must be lowercase letters, digits and dashes (max 48)")
	}
	if in.Kind != KindInternal && in.Kind != KindGitHub {
		return invalid("kind must be internal or github")
	}
	if !branchRe.MatchString(in.Branch) || strings.Contains(in.Branch, "..") || strings.HasPrefix(in.Branch, "-") {
		return invalid("branch %q is not a valid branch name", in.Branch)
	}
	if strings.Contains(in.Subdir, "..") || strings.HasPrefix(in.Subdir, "-") {
		return invalid("subdir must stay inside the repository")
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return invalid("url must be a plain https clone URL without credentials")
	}
	switch in.Kind {
	case KindGitHub:
		if u.Scheme != "https" || u.Host != "github.com" || len(strings.Split(strings.Trim(u.Path, "/"), "/")) != 2 {
			return invalid("github url must look like https://github.com/OWNER/REPO.git")
		}
	case KindInternal:
		ok := false
		for _, h := range e.InternalHosts {
			if u.Host == h {
				ok = true
			}
		}
		if (u.Scheme != "https" && u.Scheme != "file") || !ok {
			return invalid("internal url must be https on %s", strings.Join(e.InternalHosts, ", "))
		}
	}
	return nil
}

// AddSource validates, stores and syncs a new source in the background.
func (e *Engine) AddSource(ctx context.Context, in SourceInput, by string) error {
	if err := e.validate(in); err != nil {
		return err
	}
	src := store.Source{ID: in.ID, Kind: in.Kind, URL: in.URL, Branch: in.Branch, Subdir: in.Subdir}
	if in.Token != nil {
		sealed, err := e.Box.Seal(*in.Token, in.ID)
		if err != nil {
			return err
		}
		src.TokenSealed = sealed
	}
	if err := e.Store.AddSource(ctx, src); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return invalid("source %q already exists", in.ID)
		}
		return err
	}
	e.Store.Audit(ctx, by, "add_source", map[string]any{"id": in.ID, "kind": in.Kind, "url": in.URL, "branch": in.Branch, "subdir": in.Subdir, "token": in.Token != nil && *in.Token != ""})
	e.Refresh(in.ID)
	return nil
}

// UpdateSource changes a source; kind cannot change.
func (e *Engine) UpdateSource(ctx context.Context, in SourceInput, by string) error {
	cur, err := e.Store.GetSource(ctx, in.ID)
	if err != nil {
		return err
	}
	in.Kind = cur.Kind
	if err := e.validate(in); err != nil {
		return err
	}
	src := store.Source{ID: in.ID, URL: in.URL, Branch: in.Branch, Subdir: in.Subdir}
	if in.Token != nil {
		if src.TokenSealed, err = e.Box.Seal(*in.Token, in.ID); err != nil {
			return err
		}
	}
	if err := e.Store.UpdateSource(ctx, src, in.Token != nil); err != nil {
		return err
	}
	e.Store.Audit(ctx, by, "update_source", map[string]any{"id": in.ID, "url": in.URL, "branch": in.Branch, "subdir": in.Subdir, "token_changed": in.Token != nil})
	e.Refresh(in.ID)
	return nil
}

// RemoveSource deletes a source, its assignments and its files.
func (e *Engine) RemoveSource(ctx context.Context, id, by string) error {
	l := e.lock(id)
	l.Lock()
	defer l.Unlock()
	if err := e.Store.RemoveSource(ctx, id); err != nil {
		return err
	}
	e.Store.Audit(ctx, by, "remove_source", map[string]any{"id": id})
	if err := e.Git.Prune(id, nil, true); err != nil {
		e.Log.Warn("remove source files", "source", id, "err", err)
	}
	e.Changed(ctx)
	return nil
}

// Refresh asks the scheduler to sync a source now. It does not wait.
func (e *Engine) Refresh(id string) {
	select {
	case e.wake <- id:
	default:
		go func() { e.wake <- id }()
	}
}

// Start recovers snapshots, computes every agent's set, and runs the
// scheduler until ctx ends.
func (e *Engine) Start(ctx context.Context) {
	e.wake = make(chan string, 64)
	e.recover(ctx)
	e.Changed(ctx)
	go e.loop(ctx)
}

// recover re-extracts head snapshots lost from the cache (it is not
// backed up). When the mirror is gone too, the head is cleared so the next
// sync fetches and, for GitHub, scans again; approvals stay on the commit
// row and apply again if the same commit returns.
func (e *Engine) recover(ctx context.Context) {
	srcs, err := e.Store.ListSources(ctx)
	if err != nil {
		e.Log.Error("recover: list sources", "err", err)
		return
	}
	for _, s := range srcs {
		st, err := e.Store.GetState(ctx, s.ID)
		if err != nil || st.HeadSHA == "" {
			continue
		}
		if _, err := os.Stat(e.Git.SnapshotDir(s.ID, st.HeadSHA)); err == nil {
			e.revalidate(ctx, s, st.HeadSHA)
			continue
		}
		if _, err := e.Git.Snapshot(ctx, s.ID, st.HeadSHA); err == nil {
			e.revalidate(ctx, s, st.HeadSHA)
			continue
		}
		e.Log.Warn("recover: snapshot missing; source will re-sync", "source", s.ID, "commit", st.HeadSHA)
		if err := e.Store.ClearHead(ctx, s.ID); err != nil {
			e.Log.Error("recover: clear head", "source", s.ID, "err", err)
		}
	}
}

func (e *Engine) loop(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	next := map[string]time.Time{}
	due := func() {
		srcs, err := e.Store.ListSources(ctx)
		if err != nil {
			e.Log.Error("list sources", "err", err)
			return
		}
		now := time.Now()
		for _, s := range srcs {
			n, ok := next[s.ID]
			if !ok {
				st, _ := e.Store.GetState(ctx, s.ID)
				n = st.LastPollAt.Add(e.jitter(s.Kind))
			}
			if !now.Before(n) {
				next[s.ID] = now.Add(e.jitter(s.Kind))
				go e.Sync(ctx, s.ID)
			} else {
				next[s.ID] = n
			}
		}
		// Retry failed scans on every tick: they are cheap to skip.
		e.retryScans(ctx)
	}
	due()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-e.wake:
			go e.Sync(ctx, id)
		case <-tick.C:
			due()
		}
	}
}

func (e *Engine) jitter(kind string) time.Duration {
	d := e.PollEvery[kind]
	return d - d/10 + time.Duration(rand.Int64N(int64(d/5)+1))
}

// SyncResult reports one sync.
type SyncResult struct {
	HeadSHA string
	Changed bool
	Err     error
}

// Sync polls and, on a new head, fetches, discovers and (for GitHub)
// scans one source. Concurrent calls for one source run one at a time.
func (e *Engine) Sync(ctx context.Context, id string) SyncResult {
	l := e.lock(id)
	l.Lock()
	defer l.Unlock()
	src, err := e.Store.GetSource(ctx, id)
	if err != nil {
		return SyncResult{Err: err}
	}
	res := e.sync(ctx, src)
	if res.Err != nil {
		e.Log.Warn("source sync failed", "source", id, "err", res.Err)
		e.Store.MarkPolled(ctx, id, res.Err.Error())
		return res
	}
	if res.Changed {
		e.Changed(ctx)
	}
	return res
}

func (e *Engine) sync(ctx context.Context, src store.Source) SyncResult {
	token, err := e.Box.Open(src.TokenSealed, src.ID)
	if err != nil {
		return SyncResult{Err: err}
	}
	head, err := e.Git.Head(ctx, src.URL, src.Branch, token)
	if err != nil {
		return SyncResult{Err: err}
	}
	st, err := e.Store.GetState(ctx, src.ID)
	if err != nil {
		return SyncResult{Err: err}
	}
	if head == st.HeadSHA {
		// Same head; a scan may still be pending from a restart.
		e.Store.MarkPolled(ctx, src.ID, "")
		c, err := e.Store.GetCommit(ctx, src.ID, head)
		if err == nil && c.CommittedAt.IsZero() {
			// Synced before commit dates and tags were recorded.
			e.backfill(ctx, src, head)
		}
		if err == nil && c.ScanState == ScanPending {
			return SyncResult{HeadSHA: head, Changed: e.scanCommit(ctx, src, head)}
		}
		return SyncResult{HeadSHA: head}
	}
	sha, err := e.Git.Fetch(ctx, src.ID, src.URL, src.Branch, token)
	if err != nil {
		return SyncResult{Err: err}
	}
	dir, err := e.Git.Snapshot(ctx, src.ID, sha)
	if err != nil {
		return SyncResult{Err: err}
	}
	found, err := discover.Scan(dir, src.Subdir)
	if err != nil {
		// The previous head keeps its state; the error is shown on the source.
		return SyncResult{Err: fmt.Errorf("discover %s: %w", short(sha), err)}
	}
	skills, invalid := found.Skills, toStore(found.Invalid)
	state := ScanNotNeeded
	if src.Kind == KindGitHub {
		state = ScanPending
	}
	committedAt, err := e.Git.CommitTime(ctx, src.ID, sha)
	if err != nil {
		e.Log.Warn("commit date", "source", src.ID, "commit", sha, "err", err)
	}
	if err := e.Store.RecordCommit(ctx, src.ID, sha, state, committedAt, skills, invalid); err != nil {
		return SyncResult{Err: err}
	}
	e.Store.Audit(ctx, "system", "sync", map[string]any{"source": src.ID, "commit": sha, "skills": len(skills), "invalid": len(invalid)})
	e.reportInvalid(ctx, src, sha, invalid)
	if src.Kind == KindGitHub {
		e.scanCommit(ctx, src, sha)
	}
	keep := []string{sha}
	if err := e.Store.PruneCommits(ctx, src.ID, keep); err != nil {
		e.Log.Warn("prune commits", "source", src.ID, "err", err)
	}
	if err := e.Git.Prune(src.ID, keep, false); err != nil {
		e.Log.Warn("prune snapshots", "source", src.ID, "err", err)
	}
	return SyncResult{HeadSHA: sha, Changed: true}
}

func toStore(in []discover.Invalid) []store.InvalidSkill {
	out := make([]store.InvalidSkill, 0, len(in))
	for _, i := range in {
		out = append(out, store.InvalidSkill{Dir: i.Dir, Name: i.Name, Problems: i.Problems})
	}
	return out
}

// reportInvalid logs invalid skills and publishes one Herald event per
// source commit that has any (the outbox dedupes by event ID).
func (e *Engine) reportInvalid(ctx context.Context, src store.Source, sha string, invalid []store.InvalidSkill) {
	if len(invalid) == 0 {
		return
	}
	for _, i := range invalid {
		e.Log.Warn("invalid skill not served", "source", src.ID, "commit", short(sha), "dir", i.Dir, "problems", strings.Join(i.Problems, "; "))
	}
	if e.Publisher == nil {
		return
	}
	if err := e.Publisher.Enqueue(ctx, herald.Invalid(src.ID, src.URL, sha, invalid, time.Now())); err != nil {
		e.Log.Error("queue invalid-skills event", "source", src.ID, "err", err)
	}
}

// revalidate re-runs discovery on a source's head so commits synced before
// a validation rule existed are checked by it too. Skills that now fail
// stop serving; their reasons are recorded and published.
func (e *Engine) revalidate(ctx context.Context, src store.Source, sha string) {
	dir := e.Git.SnapshotDir(src.ID, sha)
	found, err := discover.Scan(dir, src.Subdir)
	if err != nil {
		e.Log.Warn("revalidate", "source", src.ID, "commit", short(sha), "err", err)
		return
	}
	valid := make([]string, 0, len(found.Skills))
	for _, s := range found.Skills {
		valid = append(valid, s.Name)
	}
	invalid := toStore(found.Invalid)
	if err := e.Store.SetValidation(ctx, src.ID, sha, valid, invalid); err != nil {
		e.Log.Error("revalidate: store", "source", src.ID, "err", err)
		return
	}
	e.reportInvalid(ctx, src, sha, invalid)
}

// backfill records what commits synced by an older version lack: the commit
// date and each skill's tags, re-read from the snapshot. The skills
// themselves are unchanged, so nothing is rescanned.
func (e *Engine) backfill(ctx context.Context, src store.Source, sha string) {
	at, err := e.Git.CommitTime(ctx, src.ID, sha)
	if err != nil {
		e.Log.Warn("backfill commit date", "source", src.ID, "commit", sha, "err", err)
		return
	}
	dir, err := e.Git.Snapshot(ctx, src.ID, sha)
	if err != nil {
		e.Log.Warn("backfill snapshot", "source", src.ID, "commit", sha, "err", err)
		return
	}
	found, err := discover.Find(dir, src.Subdir)
	if err != nil {
		e.Log.Warn("backfill discover", "source", src.ID, "commit", sha, "err", err)
		return
	}
	for _, sk := range found {
		if err := e.Store.SetSkillTags(ctx, src.ID, sha, sk.Name, sk.Tags); err != nil {
			e.Log.Warn("backfill tags", "source", src.ID, "skill", sk.Name, "err", err)
			return
		}
	}
	// Last, so a failure above is retried on the next poll.
	if err := e.Store.SetCommittedAt(ctx, src.ID, sha, at); err != nil {
		e.Log.Warn("backfill commit date", "source", src.ID, "commit", sha, "err", err)
	}
}

// scanCommit scans every skill of a GitHub commit and records the result.
// It reports whether the commit's state changed. Callers hold the source lock.
func (e *Engine) scanCommit(ctx context.Context, src store.Source, sha string) bool {
	skills, err := e.Store.Skills(ctx, src.ID, sha)
	if err != nil {
		e.Log.Error("scan: load skills", "source", src.ID, "err", err)
		return false
	}
	dir := e.Git.SnapshotDir(src.ID, sha)
	report := scan.Report{Model: e.ScanModel}
	var failure error
	for _, sk := range skills {
		parts, tooLarge, err := scan.Review(dir, sk)
		if err != nil {
			failure = err
			break
		}
		if tooLarge {
			report.Results = append(report.Results, scan.TooLarge(sk.Name))
			continue
		}
		var results []scan.Result
		for i, text := range parts {
			var r scan.Result
			for attempt := 0; attempt < 3; attempt++ {
				r, err = e.Scanner.Skill(ctx, sk.Name, text)
				if err == nil {
					break
				}
				select {
				case <-ctx.Done():
					return false
				case <-time.After(time.Duration(attempt+1) * 5 * time.Second):
				}
			}
			if err != nil {
				failure = fmt.Errorf("skill %s part %d of %d: %w", sk.Name, i+1, len(parts), err)
				break
			}
			results = append(results, r)
		}
		if failure != nil {
			break
		}
		report.Results = append(report.Results, scan.Merge(sk.Name, results))
	}
	if failure != nil {
		rep, _ := json.Marshal(map[string]string{"error": failure.Error()})
		e.Store.SetScanResult(ctx, src.ID, sha, ScanFailed, string(rep))
		e.Log.Warn("scan failed", "source", src.ID, "commit", sha, "err", failure)
		return true
	}
	rep, _ := json.Marshal(report)
	state := ScanClean
	if report.Flagged() {
		state = ScanFlagged
	}
	if err := e.Store.SetScanResult(ctx, src.ID, sha, state, string(rep)); err != nil {
		e.Log.Error("scan: store result", "err", err)
		return false
	}
	e.Store.Audit(ctx, "system", "scan", map[string]any{"source": src.ID, "commit": sha, "verdict": state, "flagged": report.FlaggedSkills()})
	if state == ScanFlagged {
		reasons := map[string][]string{}
		for _, r := range report.Results {
			for _, f := range r.Findings {
				reasons[r.Skill] = append(reasons[r.Skill], strings.TrimSpace(f.Category+": "+f.Explanation))
			}
		}
		if err := e.Publisher.Enqueue(ctx, herald.Flagged(src.ID, src.URL, sha, report.FlaggedSkills(), reasons, time.Now())); err != nil {
			e.Log.Error("queue flag event", "source", src.ID, "err", err)
		}
	}
	return true
}

// retryScans rescans head commits whose scan failed or never ran.
func (e *Engine) retryScans(ctx context.Context) {
	for _, state := range []string{ScanFailed, ScanPending} {
		cs, err := e.Store.CommitsByState(ctx, state)
		if err != nil {
			return
		}
		for _, c := range cs {
			if state == ScanFailed && time.Since(c.ScannedAt) < time.Duration(1<<min(c.ScanAttempts, 6))*time.Minute {
				continue
			}
			l := e.lock(c.SourceID)
			if !l.TryLock() {
				continue
			}
			go func(c store.Commit) {
				defer l.Unlock()
				src, err := e.Store.GetSource(ctx, c.SourceID)
				if err != nil {
					return
				}
				st, _ := e.Store.GetState(ctx, c.SourceID)
				if st.HeadSHA != c.SHA {
					return
				}
				if e.scanCommit(ctx, src, c.SHA) {
					e.Changed(ctx)
				}
			}(c)
		}
	}
}

// Approve lets a flagged commit serve (exact commit only).
func (e *Engine) Approve(ctx context.Context, sourceID, sha, by string) error {
	l := e.lock(sourceID)
	l.Lock()
	defer l.Unlock()
	st, err := e.Store.GetState(ctx, sourceID)
	if err != nil {
		return err
	}
	if st.HeadSHA != sha {
		return invalid("commit %s is not the current head of %s; only the current head can be approved", short(sha), sourceID)
	}
	if err := e.Store.Approve(ctx, sourceID, sha, by); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return invalid("commit %s of %s is not flagged", short(sha), sourceID)
		}
		return err
	}
	e.Store.Audit(ctx, by, "approve_commit", map[string]any{"source": sourceID, "commit": sha})
	e.Changed(ctx)
	return nil
}

// Rescan forces a new scan of a GitHub source's head.
func (e *Engine) Rescan(ctx context.Context, sourceID, by string) error {
	l := e.lock(sourceID)
	l.Lock()
	defer l.Unlock()
	src, err := e.Store.GetSource(ctx, sourceID)
	if err != nil {
		return err
	}
	if src.Kind != KindGitHub {
		return invalid("only github sources are scanned")
	}
	st, err := e.Store.GetState(ctx, sourceID)
	if err != nil || st.HeadSHA == "" {
		return invalid("source has not been synced yet")
	}
	e.Store.Audit(ctx, by, "rescan", map[string]any{"source": sourceID, "commit": st.HeadSHA})
	if e.scanCommit(ctx, src, st.HeadSHA) {
		e.Changed(ctx)
	}
	return nil
}

// SourceView is a source as shown to admins (never the token).
type SourceView struct {
	ID         string      `json:"id"`
	Kind       string      `json:"kind"`
	URL        string      `json:"url"`
	Branch     string      `json:"branch"`
	Subdir     string      `json:"subdir"`
	HasToken   bool        `json:"has_token"`
	Status     string      `json:"status"`
	HeadSHA    string      `json:"head_sha"`
	ServingSHA string      `json:"serving_sha"`
	ScanState  string      `json:"scan_state"`
	ApprovedBy string      `json:"approved_by,omitempty"`
	LastPollAt time.Time   `json:"last_poll_at"`
	LastSyncAt time.Time   `json:"last_sync_at"`
	CommitAt   time.Time   `json:"commit_at"`
	PollEvery  int64       `json:"poll_every_seconds"`
	LastError  string      `json:"last_error"`
	Skills     []SkillView `json:"skills"`
	// InvalidSkills are the head's skill directories that failed validation
	// and are not served; the rest of the source serves normally.
	InvalidSkills []store.InvalidSkill `json:"invalid_skills"`
	Scan          *scan.Report         `json:"scan,omitempty"`
	ScanError     string               `json:"scan_error,omitempty"`
}

// SkillView is a skill as shown to admins.
type SkillView struct {
	Key         string       `json:"key"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Dir         string       `json:"dir"`
	Category    string       `json:"category"`
	Tags        []string     `json:"tags"`
	Files       []store.File `json:"files"`
}

// Sources returns every source with its state and head skills.
func (e *Engine) Sources(ctx context.Context) ([]SourceView, error) {
	srcs, err := e.Store.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SourceView, 0, len(srcs))
	for _, s := range srcs {
		v, err := e.view(ctx, s)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Source returns one source view.
func (e *Engine) Source(ctx context.Context, id string) (SourceView, error) {
	s, err := e.Store.GetSource(ctx, id)
	if err != nil {
		return SourceView{}, err
	}
	return e.view(ctx, s)
}

func (e *Engine) view(ctx context.Context, s store.Source) (SourceView, error) {
	st, err := e.Store.GetState(ctx, s.ID)
	if err != nil {
		return SourceView{}, err
	}
	v := SourceView{ID: s.ID, Kind: s.Kind, URL: s.URL, Branch: s.Branch, Subdir: s.Subdir, HasToken: s.HasToken(),
		HeadSHA: st.HeadSHA, PollEvery: int64(e.PollEvery[s.Kind] / time.Second), LastPollAt: st.LastPollAt, LastSyncAt: st.LastSyncAt, LastError: st.LastError, Skills: []SkillView{}, InvalidSkills: []store.InvalidSkill{}}
	var head *store.Commit
	if st.HeadSHA != "" {
		if c, err := e.Store.GetCommit(ctx, s.ID, st.HeadSHA); err == nil {
			head = &c
			v.ScanState, v.ApprovedBy, v.CommitAt = c.ScanState, c.ApprovedBy, c.CommittedAt
			if c.InvalidSkills != nil {
				v.InvalidSkills = c.InvalidSkills
			}
			if c.ScanReport != "" {
				var r scan.Report
				if json.Unmarshal([]byte(c.ScanReport), &r) == nil && r.Results != nil {
					v.Scan = &r
				} else {
					var f struct{ Error string }
					json.Unmarshal([]byte(c.ScanReport), &f)
					v.ScanError = f.Error
				}
			}
		}
		skills, err := e.Store.Skills(ctx, s.ID, st.HeadSHA)
		if err != nil {
			return SourceView{}, err
		}
		for _, sk := range skills {
			tags := sk.Tags
			if tags == nil {
				tags = []string{}
			}
			v.Skills = append(v.Skills, SkillView{Key: s.ID + "/" + sk.Name, Name: sk.Name, Description: sk.Description, Dir: sk.Dir,
				Category: Category(s.Subdir, sk.Dir), Tags: tags, Files: sk.Files})
		}
	}
	v.Status = Status(s.Kind, st, head)
	v.ServingSHA = ServingSHA(s.Kind, st, head)
	return v, nil
}

// Category is the folder a skill is filed under: the first directory of its
// path below the source's subdir, when the skill is not at the top level
// itself. "kit" files skills as <category>/<skill>; a flat repo has none.
func Category(subdir, dir string) string {
	sub := strings.Trim(path.Clean("/"+subdir), "/")
	rel := strings.Trim(dir, "/")
	if sub != "" {
		if rel != sub && !strings.HasPrefix(rel, sub+"/") {
			return ""
		}
		rel = strings.TrimPrefix(strings.TrimPrefix(rel, sub), "/")
	}
	// A conventional "skills/" folder holds skills; it is not a category.
	if after, ok := strings.CutPrefix(rel, "skills/"); ok {
		rel = after
	}
	first, rest, ok := strings.Cut(rel, "/")
	if !ok || rest == "" {
		return ""
	}
	return first
}

// served returns every skill currently servable (from a serving commit),
// keyed by "<source>/<name>".
func (e *Engine) served(ctx context.Context) (map[string]Served, error) {
	views, err := e.Sources(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]Served{}
	for _, v := range views {
		if v.ServingSHA == "" {
			continue
		}
		skills, err := e.Store.Skills(ctx, v.ID, v.ServingSHA)
		if err != nil {
			return nil, err
		}
		for _, sk := range skills {
			s := Served{SourceID: v.ID, SHA: v.ServingSHA, Skill: sk, Dir: filepath.Join(e.Git.SnapshotDir(v.ID, v.ServingSHA), filepath.FromSlash(sk.Dir))}
			out[s.Key()] = s
		}
	}
	return out, nil
}

// Changed recomputes every agent's effective set and calls OnChange with
// the agents whose set (names or content) changed.
func (e *Engine) Changed(ctx context.Context) {
	served, err := e.served(ctx)
	if err != nil {
		e.Log.Error("recompute served skills", "err", err)
		return
	}
	as, err := e.Store.Assignments(ctx, "")
	if err != nil {
		e.Log.Error("recompute assignments", "err", err)
		return
	}
	next := map[string]map[string]Served{}
	agents, _ := e.Store.ListAgents(ctx)
	for _, a := range agents {
		next[a.ID] = map[string]Served{}
	}
	for _, a := range as {
		if s, ok := served[a.SourceID+"/"+a.SkillName]; ok {
			if next[a.AgentID] == nil {
				next[a.AgentID] = map[string]Served{}
			}
			next[a.AgentID][s.Key()] = s
		}
	}
	e.mu.Lock()
	prev := e.sets
	e.sets = next
	e.mu.Unlock()
	var changed []string
	for agent, set := range next {
		if fingerprint(prev[agent]) != fingerprint(set) {
			changed = append(changed, agent)
		}
	}
	for agent := range prev {
		if _, ok := next[agent]; !ok {
			changed = append(changed, agent)
		}
	}
	sort.Strings(changed)
	if len(changed) > 0 && e.OnChange != nil {
		e.OnChange(changed)
	}
}

func fingerprint(set map[string]Served) string {
	keys := make([]string, 0, len(set))
	for k, s := range set {
		keys = append(keys, k+"@"+s.SHA)
	}
	sort.Strings(keys)
	h := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return hex.EncodeToString(h[:])
}

// For returns an agent's effective set, sorted by key.
func (e *Engine) For(agent string) []Served {
	e.mu.Lock()
	set := e.sets[agent]
	e.mu.Unlock()
	out := make([]Served, 0, len(set))
	for _, s := range set {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// SeeAgent records an agent's contact; a new agent triggers a recompute so
// it has an (empty or pre-assigned) set.
func (e *Engine) SeeAgent(ctx context.Context, agent string) {
	e.mu.Lock()
	_, known := e.sets[agent]
	e.mu.Unlock()
	if err := e.Store.SeeAgent(ctx, agent); err != nil {
		e.Log.Warn("record agent", "agent", agent, "err", err)
	}
	if !known {
		e.Changed(ctx)
	}
}

// ParseKey splits "<source>/<name>".
func ParseKey(key string) (source, name string, err error) {
	source, name, ok := strings.Cut(key, "/")
	if !ok || !idRe.MatchString(source) || !discover.SkillName.MatchString(name) {
		return "", "", invalid("skill %q must be <source>/<name>", key)
	}
	return source, name, nil
}

func parseKeys(keys []string) ([][2]string, error) {
	if len(keys) == 0 || len(keys) > 500 {
		return nil, invalid("give 1 to 500 skills")
	}
	out := make([][2]string, 0, len(keys))
	for _, k := range keys {
		s, n, err := ParseKey(k)
		if err != nil {
			return nil, err
		}
		out = append(out, [2]string{s, n})
	}
	return out, nil
}

// ValidAgent checks an agent ID.
func ValidAgent(id string) error {
	if !agentRe.MatchString(id) {
		return invalid("agent %q is not a valid agent ID", id)
	}
	return nil
}

// Assign gives skills to an agent. Skills must exist at their source's
// head (served or not, so a flagged repo can be assigned in advance).
func (e *Engine) Assign(ctx context.Context, agent string, keys []string, by string) error {
	if err := ValidAgent(agent); err != nil {
		return err
	}
	pairs, err := parseKeys(keys)
	if err != nil {
		return err
	}
	if err := e.knownSkills(ctx, pairs); err != nil {
		return err
	}
	if err := e.Store.Assign(ctx, agent, by, pairs); err != nil {
		return err
	}
	e.Store.Audit(ctx, by, "assign", map[string]any{"agent": agent, "skills": keys})
	e.Changed(ctx)
	return nil
}

// Unassign removes skills from an agent.
func (e *Engine) Unassign(ctx context.Context, agent string, keys []string, by string) error {
	if err := ValidAgent(agent); err != nil {
		return err
	}
	pairs, err := parseKeys(keys)
	if err != nil {
		return err
	}
	if err := e.Store.Unassign(ctx, agent, pairs); err != nil {
		return err
	}
	e.Store.Audit(ctx, by, "unassign", map[string]any{"agent": agent, "skills": keys})
	e.Changed(ctx)
	return nil
}

func (e *Engine) knownSkills(ctx context.Context, pairs [][2]string) error {
	views, err := e.Sources(ctx)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, v := range views {
		for _, s := range v.Skills {
			known[s.Key] = true
		}
	}
	var missing []string
	for _, p := range pairs {
		if !known[p[0]+"/"+p[1]] {
			missing = append(missing, p[0]+"/"+p[1])
		}
	}
	if len(missing) > 0 {
		return invalid("unknown skills: %s", strings.Join(missing, ", "))
	}
	return nil
}

// AddAgent adds an agent by hand so skills can be assigned before it connects.
func (e *Engine) AddAgent(ctx context.Context, agent, by string) error {
	if err := ValidAgent(agent); err != nil {
		return err
	}
	if err := e.Store.AddAgent(ctx, agent, by); err != nil {
		return err
	}
	e.Store.Audit(ctx, by, "add_agent", map[string]any{"agent": agent})
	e.Changed(ctx)
	return nil
}

// RemoveAgent forgets an agent and its assignments.
func (e *Engine) RemoveAgent(ctx context.Context, agent, by string) error {
	if err := e.Store.RemoveAgent(ctx, agent); err != nil {
		return err
	}
	e.Store.Audit(ctx, by, "remove_agent", map[string]any{"agent": agent})
	e.Changed(ctx)
	return nil
}

// ReadFile returns a file of a skill at the source's head (admins may read
// flagged skills to judge them). path is relative to the skill directory.
func (e *Engine) ReadFile(ctx context.Context, key, path string) ([]byte, error) {
	src, name, err := ParseKey(key)
	if err != nil {
		return nil, err
	}
	st, err := e.Store.GetState(ctx, src)
	if err != nil {
		return nil, err
	}
	skills, err := e.Store.Skills(ctx, src, st.HeadSHA)
	if err != nil {
		return nil, err
	}
	for _, sk := range skills {
		if sk.Name != name {
			continue
		}
		for _, f := range sk.Files {
			if f.Path == path {
				return os.ReadFile(filepath.Join(e.Git.SnapshotDir(src, st.HeadSHA), filepath.FromSlash(sk.Dir), filepath.FromSlash(f.Path)))
			}
		}
		return nil, store.ErrNotFound
	}
	return nil, store.ErrNotFound
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
