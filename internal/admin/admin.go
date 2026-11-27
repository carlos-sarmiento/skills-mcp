// Package admin is the admin surface shared by /mcp/admin (MCP tools) and
// the browser API (/api). Both call the same Service methods with the
// caller's principal ("agent:<id>" or "human:<subject>") for the audit log.
package admin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// MaxReadBytes caps a file returned to an admin.
const MaxReadBytes = 1 << 20

// Service is the admin API.
type Service struct {
	Engine *engine.Engine
	Store  *store.Store
}

// SourceInput adds or updates a source. Token: nil keeps it, "" clears it.
type SourceInput struct {
	ID     string  `json:"id" jsonschema:"short lowercase source ID, e.g. agent-skills"`
	Kind   string  `json:"kind,omitempty" jsonschema:"internal (git.example.com) or github; required when adding"`
	URL    string  `json:"url" jsonschema:"https clone URL"`
	Branch string  `json:"branch" jsonschema:"branch to follow"`
	Subdir string  `json:"subdir,omitempty" jsonschema:"optional folder inside the repository to search for skills"`
	Token  *string `json:"token,omitempty" jsonschema:"optional read token for a private repository; empty string removes it; omitted keeps it"`
}

func (in SourceInput) engine() engine.SourceInput {
	return engine.SourceInput{ID: in.ID, Kind: in.Kind, URL: in.URL, Branch: in.Branch, Subdir: in.Subdir, Token: in.Token}
}

// Sources lists every source.
func (s *Service) Sources(ctx context.Context) ([]engine.SourceView, error) {
	return s.Engine.Sources(ctx)
}

// Source returns one source.
func (s *Service) Source(ctx context.Context, id string) (engine.SourceView, error) {
	return s.Engine.Source(ctx, id)
}

// AddSource adds a source; it syncs in the background.
func (s *Service) AddSource(ctx context.Context, by string, in SourceInput) error {
	return s.Engine.AddSource(ctx, in.engine(), by)
}

// UpdateSource changes a source.
func (s *Service) UpdateSource(ctx context.Context, by string, in SourceInput) error {
	return s.Engine.UpdateSource(ctx, in.engine(), by)
}

// RemoveSource deletes a source and its assignments.
func (s *Service) RemoveSource(ctx context.Context, by, id string) error {
	return s.Engine.RemoveSource(ctx, id, by)
}

// Refresh syncs a source now and waits for the result (bounded by ctx).
func (s *Service) Refresh(ctx context.Context, by, id string) (engine.SourceView, error) {
	if _, err := s.Store.GetSource(ctx, id); err != nil {
		return engine.SourceView{}, err
	}
	s.Store.Audit(ctx, by, "refresh", map[string]any{"source": id})
	res := s.Engine.Sync(ctx, id)
	v, err := s.Engine.Source(ctx, id)
	if err != nil {
		return v, err
	}
	if res.Err != nil {
		v.LastError = res.Err.Error()
	}
	return v, nil
}

// RefreshAll syncs every source now.
func (s *Service) RefreshAll(ctx context.Context, by string) ([]engine.SourceView, error) {
	srcs, err := s.Store.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	s.Store.Audit(ctx, by, "refresh_all", map[string]any{"sources": len(srcs)})
	for _, src := range srcs {
		s.Engine.Sync(ctx, src.ID)
	}
	return s.Engine.Sources(ctx)
}

// Approve lets a flagged head commit serve.
func (s *Service) Approve(ctx context.Context, by, id, sha string) error {
	return s.Engine.Approve(ctx, id, sha, by)
}

// Rescan scans a GitHub source's head again.
func (s *Service) Rescan(ctx context.Context, by, id string) error {
	return s.Engine.Rescan(ctx, id, by)
}

// File is a file returned to an admin.
type File struct {
	Skill     string `json:"skill"`
	Path      string `json:"path"`
	Text      string `json:"text,omitempty"`
	Binary    bool   `json:"binary"`
	Size      int    `json:"size"`
	Truncated bool   `json:"truncated"`
}

// ReadFile returns one file of a skill at its source's head.
func (s *Service) ReadFile(ctx context.Context, key, path string) (File, error) {
	if path == "" {
		path = "SKILL.md"
	}
	raw, err := s.Engine.ReadFile(ctx, key, path)
	if err != nil {
		return File{}, err
	}
	f := File{Skill: key, Path: path, Size: len(raw)}
	if len(raw) > MaxReadBytes {
		raw, f.Truncated = raw[:MaxReadBytes], true
	}
	if utf8.Valid(raw) || f.Truncated {
		f.Text = string(raw)
	} else {
		f.Binary = true
	}
	return f, nil
}

// AgentView is an agent with its assignments.
type AgentView struct {
	ID          string    `json:"id"`
	AddedBy     string    `json:"added_by,omitempty"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	Assigned    []string  `json:"assigned"`
	Served      []string  `json:"served"`
}

// Agents lists agents with their assigned and actually served skills.
func (s *Service) Agents(ctx context.Context) ([]AgentView, error) {
	agents, err := s.Store.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	as, err := s.Store.Assignments(ctx, "")
	if err != nil {
		return nil, err
	}
	by := map[string][]string{}
	for _, a := range as {
		by[a.AgentID] = append(by[a.AgentID], a.SourceID+"/"+a.SkillName)
	}
	out := make([]AgentView, 0, len(agents))
	for _, a := range agents {
		v := AgentView{ID: a.ID, AddedBy: a.AddedBy, FirstSeenAt: a.FirstSeenAt, LastSeenAt: a.LastSeenAt, Assigned: by[a.ID], Served: []string{}}
		if v.Assigned == nil {
			v.Assigned = []string{}
		}
		for _, sv := range s.Engine.For(a.ID) {
			v.Served = append(v.Served, sv.Key())
		}
		out = append(out, v)
	}
	return out, nil
}

// Agent returns one agent.
func (s *Service) Agent(ctx context.Context, id string) (AgentView, error) {
	all, err := s.Agents(ctx)
	if err != nil {
		return AgentView{}, err
	}
	for _, a := range all {
		if a.ID == id {
			return a, nil
		}
	}
	return AgentView{}, store.ErrNotFound
}

// AddAgent adds an agent by hand.
func (s *Service) AddAgent(ctx context.Context, by, id string) error {
	return s.Engine.AddAgent(ctx, id, by)
}

// RemoveAgent removes an agent and its assignments.
func (s *Service) RemoveAgent(ctx context.Context, by, id string) error {
	return s.Engine.RemoveAgent(ctx, id, by)
}

// Assign gives skills to an agent.
func (s *Service) Assign(ctx context.Context, by, agent string, skills []string) error {
	return s.Engine.Assign(ctx, agent, skills, by)
}

// Unassign removes skills from an agent.
func (s *Service) Unassign(ctx context.Context, by, agent string, skills []string) error {
	return s.Engine.Unassign(ctx, agent, skills, by)
}

// Matrix is the agents × skills grid.
type Matrix struct {
	Agents []string            `json:"agents"`
	Skills []MatrixSkill       `json:"skills"`
	Cells  map[string][]string `json:"cells"` // agent -> assigned skill keys
	// Invalid lists skills that failed validation and are not served, with
	// their reasons. They cannot be assigned until fixed in the repository.
	Invalid []InvalidSkill `json:"invalid"`
}

// InvalidSkill is one broken skill of a source's head.
type InvalidSkill struct {
	Source   string   `json:"source"`
	Dir      string   `json:"dir"`
	Name     string   `json:"name,omitempty"`
	Problems []string `json:"problems"`
}

// MatrixSkill is one column.
type MatrixSkill struct {
	Key         string   `json:"key"`
	Source      string   `json:"source"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Category    string   `json:"category"`
	Tags        []string `json:"tags"`
	Serving     bool     `json:"serving"`
	Status      string   `json:"status"`
}

// Matrix returns the grid.
func (s *Service) Matrix(ctx context.Context) (Matrix, error) {
	srcs, err := s.Engine.Sources(ctx)
	if err != nil {
		return Matrix{}, err
	}
	agents, err := s.Agents(ctx)
	if err != nil {
		return Matrix{}, err
	}
	m := Matrix{Agents: []string{}, Skills: []MatrixSkill{}, Cells: map[string][]string{}, Invalid: []InvalidSkill{}}
	for _, a := range agents {
		m.Agents = append(m.Agents, a.ID)
		m.Cells[a.ID] = a.Assigned
	}
	for _, src := range srcs {
		for _, sk := range src.Skills {
			m.Skills = append(m.Skills, MatrixSkill{Key: sk.Key, Source: src.ID, Name: sk.Name, Description: sk.Description, Category: sk.Category, Tags: sk.Tags, Serving: src.ServingSHA != "", Status: src.Status})
		}
		for _, inv := range src.InvalidSkills {
			m.Invalid = append(m.Invalid, InvalidSkill{Source: src.ID, Dir: inv.Dir, Name: inv.Name, Problems: inv.Problems})
		}
	}
	sort.Slice(m.Skills, func(i, j int) bool { return m.Skills[i].Key < m.Skills[j].Key })
	return m, nil
}

// Activity is an audit record.
type Activity struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Principal string    `json:"principal"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
}

// Activity returns recent audit records.
func (s *Service) Activity(ctx context.Context, limit int) ([]Activity, error) {
	return s.QueryActivity(ctx, ActivityQuery{Limit: limit})
}

// ActivityQuery filters and pages audit records; see store.AuditQuery.
type ActivityQuery struct {
	Limit     int
	Before    int64
	Action    string
	Principal string
	Text      string
}

// QueryActivity returns one page of audit records, newest first. Limit is
// 1-500 (default 100); pass the last record's ID as Before for the next page.
func (s *Service) QueryActivity(ctx context.Context, q ActivityQuery) ([]Activity, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	if q.Before < 0 || len(q.Text) > 200 || len(q.Action) > 64 || len(q.Principal) > 200 {
		return nil, fmt.Errorf("%w: activity filter out of range", engine.ErrInvalid)
	}
	es, err := s.Store.QueryAudit(ctx, store.AuditQuery{Limit: q.Limit, Before: q.Before, Action: q.Action, Principal: q.Principal, Text: strings.TrimSpace(q.Text)})
	if err != nil {
		return nil, err
	}
	out := make([]Activity, 0, len(es))
	for _, e := range es {
		out = append(out, Activity{ID: e.ID, At: e.At, Principal: e.Principal, Action: e.Action, Detail: e.Detail})
	}
	return out, nil
}

// RememberName records a principal's display name; see store.RememberName.
func (s *Service) RememberName(ctx context.Context, principal, name string) error {
	return s.Store.RememberName(ctx, principal, name)
}

// Names maps the principals of the given records to their last known
// display names. Principals without one are left out.
func (s *Service) Names(ctx context.Context, acts []Activity) (map[string]string, error) {
	seen := map[string]bool{}
	var ps []string
	for _, a := range acts {
		if !seen[a.Principal] {
			seen[a.Principal] = true
			ps = append(ps, a.Principal)
		}
	}
	return s.Store.Names(ctx, ps)
}

// IsInvalid reports a caller error.
func IsInvalid(err error) bool { return errors.Is(err, engine.ErrInvalid) }

// IsNotFound reports a missing object.
func IsNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }
