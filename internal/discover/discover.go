// Package discover finds skills in a checked-out commit: every directory
// that contains a SKILL.md with name and description front matter.
package discover

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/carlos-sarmiento/skills-mcp/internal/store"
	"gopkg.in/yaml.v3"
)

// Limits (spec: Discovery).
const (
	MaxSkills     = 512
	MaxSkillBytes = 16 << 20
	MaxFiles      = 512
)

// SkillName is the allowed skill name grammar (agent skill names).
var SkillName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

var frontMatter = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---(?:\r?\n|\z)`)

// Skill is a discovered skill. Dir is relative to the snapshot root.
type Skill = store.Skill

// Find walks root/subdir and returns its skills sorted by name. Symlinks are
// never followed or served; hidden directories (".git", ".github", …) are
// skipped. A skill directory nested inside another skill belongs to the
// inner skill only.
func Find(root, subdir string) ([]Skill, error) {
	sub := path.Clean("/" + filepath.ToSlash(subdir))[1:]
	base := filepath.Join(root, filepath.FromSlash(sub))
	info, err := os.Lstat(base)
	if err != nil {
		return nil, fmt.Errorf("subdir %q: %w", subdir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("subdir %q is not a directory", subdir)
	}
	var dirs []string
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != base && strings.HasPrefix(d.Name(), ".") {
			return fs.SkipDir
		}
		if !d.IsDir() && d.Name() == "SKILL.md" && d.Type().IsRegular() {
			dirs = append(dirs, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(dirs) > MaxSkills {
		return nil, fmt.Errorf("%d skills found; the limit is %d", len(dirs), MaxSkills)
	}
	isSkill := map[string]bool{}
	for _, d := range dirs {
		isSkill[d] = true
	}
	seen := map[string]string{}
	var out []Skill
	for _, dir := range dirs {
		rel, _ := filepath.Rel(root, dir)
		rel = filepath.ToSlash(rel)
		sk, err := read(dir, isSkill)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", rel, err)
		}
		if prev, dup := seen[sk.Name]; dup {
			return nil, fmt.Errorf("skill name %q is used by both %s and %s", sk.Name, prev, rel)
		}
		seen[sk.Name] = rel
		sk.Dir = rel
		out = append(out, sk)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func read(dir string, isSkill map[string]bool) (Skill, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return Skill{}, err
	}
	name, desc, err := ParseFrontMatter(raw)
	if err != nil {
		return Skill{}, err
	}
	sk := Skill{Name: name, Description: desc, Tags: Tags(raw)}
	var total int64
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(d.Name(), ".") || isSkill[p]) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // symlinks and special files are never served
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, MaxSkillBytes+1))
		if err != nil {
			return err
		}
		total += n
		if total > MaxSkillBytes {
			return fmt.Errorf("larger than %d bytes", MaxSkillBytes)
		}
		rel, _ := filepath.Rel(dir, p)
		sk.Files = append(sk.Files, store.File{Path: filepath.ToSlash(rel), Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
		if len(sk.Files) > MaxFiles {
			return fmt.Errorf("more than %d files", MaxFiles)
		}
		return nil
	})
	if err != nil {
		return Skill{}, err
	}
	sort.Slice(sk.Files, func(i, j int) bool { return sk.Files[i].Path < sk.Files[j].Path })
	return sk, nil
}

// MaxTags bounds the tags kept per skill.
const MaxTags = 12

var tagRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._/-]{0,39}$`)

// Tags returns a SKILL.md's optional labels, best effort: "tags",
// "categories" or "category" at the top level of the front matter or under
// "metadata". They only decorate the admin UI, so anything malformed is
// ignored rather than failing discovery.
func Tags(raw []byte) []string {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	m := frontMatter.FindSubmatch(raw)
	if m == nil {
		return nil
	}
	var fm map[string]any
	if yaml.Unmarshal(m[1], &fm) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	one := func(s string) {
		s = strings.TrimSpace(s)
		if tagRe.MatchString(s) && !seen[strings.ToLower(s)] && len(out) < MaxTags {
			seen[strings.ToLower(s)] = true
			out = append(out, s)
		}
	}
	add := func(v any) {
		switch x := v.(type) {
		case string:
			for _, p := range strings.Split(x, ",") {
				one(p)
			}
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok {
					one(s)
				}
			}
		}
	}
	look := func(mm map[string]any) {
		for _, k := range []string{"category", "categories", "tags"} {
			if v, ok := mm[k]; ok {
				add(v)
			}
		}
	}
	look(fm)
	if md, ok := fm["metadata"].(map[string]any); ok {
		look(md)
	}
	return out
}

// ParseFrontMatter returns the name and description of a SKILL.md.
func ParseFrontMatter(raw []byte) (name, description string, err error) {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	m := frontMatter.FindSubmatch(raw)
	if m == nil {
		return "", "", errors.New("SKILL.md has no YAML front matter")
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(m[1], &fm); err != nil {
		return "", "", fmt.Errorf("front matter: %w", err)
	}
	fm.Name, fm.Description = strings.TrimSpace(fm.Name), strings.TrimSpace(fm.Description)
	if !SkillName.MatchString(fm.Name) {
		return "", "", fmt.Errorf("front matter name %q is not a valid skill name", fm.Name)
	}
	if fm.Description == "" {
		return "", "", errors.New("front matter description is required")
	}
	if len(fm.Description) > 2048 {
		return "", "", errors.New("front matter description is longer than 2048 bytes")
	}
	return fm.Name, fm.Description, nil
}
