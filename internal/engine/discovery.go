package engine

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Discovery lets agents find skills they are not assigned: search reads every file of every servable skill but returns
// only each skill's description; reading an unassigned skill needs a
// per-skill, session-scoped Nebartva grant, and so does assigning it to
// yourself to keep it.

// MaxSearchResults bounds one search.
const MaxSearchResults = 25

// maxIndexedFile bounds the text of one file that search reads.
const maxIndexedFile = 1 << 20

// Hit is one search result. It carries no skill content beyond the
// description, by design.
type Hit struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Category    string   `json:"category,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Assigned    bool     `json:"assigned"`
	score       int
}

type indexed struct {
	sha                    string
	name, desc, tags, text string
	category               string
}

// servable returns every skill an agent could be given right now, with
// its category, keyed by skill key.
func (e *Engine) servable(ctx context.Context) (map[string]Served, map[string]string, error) {
	views, err := e.Sources(ctx)
	if err != nil {
		return nil, nil, err
	}
	served := map[string]Served{}
	cats := map[string]string{}
	for _, v := range views {
		if v.ServingSHA == "" {
			continue
		}
		skills, err := e.Store.Skills(ctx, v.ID, v.ServingSHA)
		if err != nil {
			return nil, nil, err
		}
		for _, sk := range skills {
			s := Served{SourceID: v.ID, SHA: v.ServingSHA, Skill: sk, Dir: filepath.Join(e.Git.SnapshotDir(v.ID, v.ServingSHA), filepath.FromSlash(sk.Dir))}
			served[s.Key()] = s
			cats[s.Key()] = Category(v.Subdir, sk.Dir)
		}
	}
	return served, cats, nil
}

// Servable returns the skill if an agent could be given it now (its source
// serves it), for grant validation and reads.
func (e *Engine) Servable(ctx context.Context, key string) (Served, bool, error) {
	if _, _, err := ParseKey(key); err != nil {
		return Served{}, false, err
	}
	served, _, err := e.servable(ctx)
	if err != nil {
		return Served{}, false, err
	}
	s, ok := served[key]
	return s, ok, nil
}

func (e *Engine) index(ctx context.Context) (map[string]Served, map[string]indexed, error) {
	served, cats, err := e.servable(ctx)
	if err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	if e.idx == nil {
		e.idx = map[string]indexed{}
	}
	cache := e.idx
	e.mu.Unlock()
	next := make(map[string]indexed, len(served))
	for key, s := range served {
		if c, ok := cache[key]; ok && c.sha == s.SHA {
			c.category = cats[key]
			next[key] = c
			continue
		}
		var b strings.Builder
		for _, f := range s.Skill.Files {
			raw, err := os.ReadFile(filepath.Join(s.Dir, filepath.FromSlash(f.Path)))
			if err != nil || !isTextFile(raw) {
				continue
			}
			if len(raw) > maxIndexedFile {
				raw = raw[:maxIndexedFile]
			}
			b.WriteString(f.Path)
			b.WriteByte('\n')
			b.Write(raw)
			b.WriteByte('\n')
		}
		in := indexed{
			sha: s.SHA, name: strings.ToLower(s.Skill.Name), desc: strings.ToLower(s.Skill.Description),
			tags: strings.ToLower(strings.Join(s.Skill.Tags, " ")), text: strings.ToLower(b.String()), category: cats[key],
		}
		next[key] = in
	}
	e.mu.Lock()
	e.idx = next
	e.mu.Unlock()
	return served, next, nil
}

func isTextFile(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	return !strings.ContainsRune(string(b[:n]), 0)
}

func terms(q string) []string {
	f := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.'
	})
	seen := map[string]bool{}
	var out []string
	for _, t := range f {
		if t != "" && !seen[t] && len(out) < 16 {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// Search finds servable skills whose files contain every query term. The
// result shows only names and descriptions; agent marks the skills it is
// already assigned.
func (e *Engine) Search(ctx context.Context, agent, query string, limit int) ([]Hit, error) {
	ts := terms(query)
	if len(ts) == 0 {
		return nil, invalid("query has no words")
	}
	if limit <= 0 || limit > MaxSearchResults {
		limit = MaxSearchResults
	}
	served, idx, err := e.index(ctx)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, s := range e.For(agent) {
		mine[s.Key()] = true
	}
	var hits []Hit
	for key, s := range served {
		in, ok := idx[key]
		if !ok {
			continue
		}
		score := 0
		all := true
		for _, t := range ts {
			n := strings.Count(in.text, t)
			if n == 0 && !strings.Contains(in.name, t) && !strings.Contains(in.desc, t) && !strings.Contains(in.tags, t) && !strings.Contains(in.category, t) {
				all = false
				break
			}
			if n > 20 {
				n = 20
			}
			score += n
			if strings.Contains(in.name, t) {
				score += 40
			}
			if strings.Contains(in.desc, t) {
				score += 15
			}
			if strings.Contains(in.tags, t) || strings.Contains(in.category, t) {
				score += 10
			}
		}
		if !all {
			continue
		}
		hits = append(hits, Hit{Key: key, Name: s.Skill.Name, Description: s.Skill.Description, Category: in.category, Tags: s.Skill.Tags, Assigned: mine[key], score: score})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].Key < hits[j].Key
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// SkillFile is a file of a servable skill as read by an agent.
type SkillFile struct {
	Key     string       `json:"key"`
	Path    string       `json:"path"`
	Content string       `json:"content"`
	Files   []store.File `json:"files"`
}

// ReadServed returns a text file of a servable skill at its serving commit
// (never a flagged or unscanned one). path defaults to SKILL.md.
func (e *Engine) ReadServed(ctx context.Context, key, path string) (SkillFile, error) {
	if path == "" {
		path = "SKILL.md"
	}
	s, ok, err := e.Servable(ctx, key)
	if err != nil {
		return SkillFile{}, err
	}
	if !ok {
		return SkillFile{}, store.ErrNotFound
	}
	for _, f := range s.Skill.Files {
		if f.Path != path {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.Dir, filepath.FromSlash(f.Path)))
		if err != nil {
			return SkillFile{}, err
		}
		if !isTextFile(raw) {
			return SkillFile{}, invalid("%s is a binary file", path)
		}
		return SkillFile{Key: key, Path: path, Content: string(raw), Files: s.Skill.Files}, nil
	}
	return SkillFile{}, store.ErrNotFound
}

// SelfAssign assigns a servable skill to the agent (or profile) itself,
// under its skills-mcp.skill.assign grant for that skill. Assigning a
// skill it already has is a no-op.
func (e *Engine) SelfAssign(ctx context.Context, agent, key string) error {
	if err := ValidAgent(agent); err != nil {
		return err
	}
	if _, ok, err := e.Servable(ctx, key); err != nil {
		return err
	} else if !ok {
		return store.ErrNotFound
	}
	return e.Assign(ctx, agent, []string{key}, "agent:"+agent+" (grant)")
}
