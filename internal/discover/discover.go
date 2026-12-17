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
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/carlos-sarmiento/skills-mcp/internal/store"
	"github.com/carlos-sarmiento/skills-mcp/internal/yaml12"
	"gopkg.in/yaml.v3"
)

// Discovery limits: the most skills one source may hold, the largest a skill
// may be in bytes, and the most files one skill may contain.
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

// Invalid is a skill directory that cannot be served, with every reason
// found. Name is its front matter name when that parsed, else "".
type Invalid struct {
	Dir      string   `json:"dir"`
	Name     string   `json:"name,omitempty"`
	Problems []string `json:"problems"`
}

// Result is one discovery: the servable skills and the broken ones.
type Result struct {
	Skills  []Skill
	Invalid []Invalid
}

// Find returns the servable skills of root/subdir; broken skills are left
// out (see Scan to see them). Only source-level problems are errors.
func Find(root, subdir string) ([]Skill, error) {
	r, err := Scan(root, subdir)
	return r.Skills, err
}

// Scan walks root/subdir and validates every skill on its own (a broken skill must never block the others). Symlinks are
// never followed or served; hidden directories (".git", ".github", …) are
// skipped. A skill directory nested inside another skill belongs to the
// inner skill only. Errors are source-level only: a missing subdir, too
// many skills, or two valid skills sharing a name.
func Scan(root, subdir string) (Result, error) {
	sub := path.Clean("/" + filepath.ToSlash(subdir))[1:]
	base := filepath.Join(root, filepath.FromSlash(sub))
	info, err := os.Lstat(base)
	if err != nil {
		return Result{}, fmt.Errorf("subdir %q: %w", subdir, err)
	}
	if !info.IsDir() {
		return Result{}, fmt.Errorf("subdir %q is not a directory", subdir)
	}
	var dirs []string
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// An unreadable directory below the base hides only what it
			// holds; any skill inside it is simply not found.
			if p != base && d != nil && d.IsDir() {
				return fs.SkipDir
			}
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
		return Result{}, err
	}
	if len(dirs) > MaxSkills {
		return Result{}, fmt.Errorf("%d skills found; the limit is %d", len(dirs), MaxSkills)
	}
	isSkill := map[string]bool{}
	for _, d := range dirs {
		isSkill[d] = true
	}
	seen := map[string]string{}
	res := Result{Skills: []Skill{}, Invalid: []Invalid{}}
	for _, dir := range dirs {
		rel, _ := filepath.Rel(root, dir)
		rel = filepath.ToSlash(rel)
		sk, problems := read(dir, isSkill)
		if len(problems) > 0 {
			res.Invalid = append(res.Invalid, Invalid{Dir: rel, Name: sk.Name, Problems: problems})
			continue
		}
		if prev, dup := seen[sk.Name]; dup {
			return Result{}, fmt.Errorf("skill name %q is used by both %s and %s", sk.Name, prev, rel)
		}
		seen[sk.Name] = rel
		sk.Dir = rel
		res.Skills = append(res.Skills, sk)
	}
	sort.Slice(res.Skills, func(i, j int) bool { return res.Skills[i].Name < res.Skills[j].Name })
	sort.Slice(res.Invalid, func(i, j int) bool { return res.Invalid[i].Dir < res.Invalid[j].Dir })
	return res, nil
}

// MaxProblems bounds the reasons kept per invalid skill.
const MaxProblems = 20

// read loads one skill and returns every problem that keeps it from being
// served. The checks mirror what agent clients enforce on a skills/list
// entry (as agent clients do), so a skill that passes here is
// one a client accepts; one that fails is held back with its reasons
// instead of breaking the listing for everyone.
func read(dir string, isSkill map[string]bool) (Skill, []string) {
	var problems []string
	add := func(format string, a ...any) {
		if len(problems) < MaxProblems {
			problems = append(problems, fmt.Sprintf(format, a...))
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return Skill{}, []string{"SKILL.md is unreadable: " + cleanErr(err, dir)}
	}
	sk := Skill{}
	if name, desc, err := ParseFrontMatter(raw); err != nil {
		add("%v", err)
		// Keep a name for the report when only another field is wrong.
		sk.Name = looseName(raw)
	} else {
		sk.Name, sk.Description, sk.Tags = name, desc, Tags(raw)
	}
	for _, p := range CheckFrontMatter(raw) {
		add("%s", p)
	}
	if !utf8.Valid(bytes.TrimPrefix(raw, []byte("\ufeff"))) {
		add("SKILL.md is not valid UTF-8")
	}
	var total int64
	tooBig, tooMany := false, false
	walkErr := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if err != nil {
			add("%s is unreadable: %s", rel, cleanErr(err, dir))
			if d != nil && d.IsDir() && p != dir {
				return fs.SkipDir
			}
			return nil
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
		if p := PathProblem(rel); p != "" {
			add("%s: %s", rel, p)
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			add("%s is unreadable: %s", rel, cleanErr(err, dir))
			return nil
		}
		defer f.Close()
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, MaxSkillBytes+1))
		if err != nil {
			add("%s is unreadable: %s", rel, cleanErr(err, dir))
			return nil
		}
		total += n
		if total > MaxSkillBytes {
			if !tooBig {
				add("larger than %d bytes", MaxSkillBytes)
			}
			tooBig = true
			return fs.SkipAll
		}
		sk.Files = append(sk.Files, store.File{Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
		if len(sk.Files) > MaxFiles {
			if !tooMany {
				add("more than %d files", MaxFiles)
			}
			tooMany = true
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil {
		add("files cannot be listed: %s", cleanErr(walkErr, dir))
	}
	sort.Slice(sk.Files, func(i, j int) bool { return sk.Files[i].Path < sk.Files[j].Path })
	hasSkillMD := false
	for _, f := range sk.Files {
		if f.Path == "SKILL.md" {
			hasSkillMD = true
		}
	}
	if !hasSkillMD && len(problems) == 0 {
		add("SKILL.md is not among the served files")
	}
	if len(problems) > 0 {
		return Skill{Name: sk.Name}, problems
	}
	return sk, nil
}

// cleanErr renders a filesystem error without the snapshot's absolute path.
func cleanErr(err error, dir string) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), "")
}

// PathProblem reports why a file path inside a skill cannot be served as a
// skill:// resource ("" when it can). Clients rebuild the path from the URI
// and refuse empty, "." and ".." segments, NUL bytes and invalid UTF-8.
func PathProblem(rel string) string {
	if !utf8.ValidString(rel) {
		return "file name is not valid UTF-8"
	}
	for _, seg := range strings.Split(rel, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return "file path has an empty, \".\" or \"..\" segment"
		case strings.ContainsRune(seg, 0):
			return "file name contains a NUL byte"
		case strings.ContainsAny(seg, "\\"):
			return "file name contains a backslash"
		}
	}
	return ""
}

var nameLine = regexp.MustCompile(`(?m)^name:[ \t]*["']?([^"'\r\n]*?)["']?[ \t]*$`)

// looseName finds a front matter name line without full parsing, only to
// label a broken skill in reports.
func looseName(raw []byte) string {
	m := frontMatter.FindSubmatch(bytes.TrimPrefix(raw, []byte("\ufeff")))
	if m == nil {
		return ""
	}
	if n := nameLine.FindSubmatch(m[1]); n != nil && SkillName.Match(n[1]) {
		return string(n[1])
	}
	return ""
}

// CheckFrontMatter reports front matter that agent clients cannot take as
// served: first anything that is not valid YAML 1.2 (agents use a YAML 1.2
// parser, yaml.v3 is laxer), then values that change shape. skills/list carries the front matter as JSON and clients compare
// it with SKILL.md parsed by their own YAML reader, so every value must
// survive that round trip unchanged: string keys only, no YAML timestamps
// (they arrive as strings in one parser and dates in another), no NaN or
// infinite numbers (not JSON), and name and description must be strings.
func CheckFrontMatter(raw []byte) []string {
	m := frontMatter.FindSubmatch(bytes.TrimPrefix(raw, []byte("\ufeff")))
	if m == nil {
		return nil // reported by ParseFrontMatter
	}
	var node yaml.Node
	if err := yaml.Unmarshal(m[1], &node); err != nil {
		return nil // reported by ParseFrontMatter
	}
	// yaml.v3 accepts some documents YAML 1.2 forbids (yaml-test-suite QB6E,
	// the poster-image break). Agents parse with a YAML 1.2 parser and skip
	// the skill, so hold it back here with the same parser's reasons.
	problems, err := yaml12.Check(string(m[1]))
	if err != nil {
		return []string{"front matter could not be checked as YAML 1.2: " + err.Error()}
	}
	if len(problems) > 0 {
		out := make([]string, 0, len(problems))
		for _, p := range problems {
			if len(out) >= MaxProblems {
				break
			}
			out = append(out, "front matter is not valid YAML 1.2: "+p)
		}
		return out
	}
	var out []string
	if len(node.Content) == 0 || node.Content[0].Kind != yaml.MappingNode {
		return []string{"front matter is not a YAML mapping"}
	}
	top := node.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		k, v := top.Content[i], top.Content[i+1]
		if (k.Value == "name" || k.Value == "description") && (v.Kind != yaml.ScalarNode || v.Tag != "!!str") {
			out = append(out, fmt.Sprintf("front matter %s must be a string", k.Value))
		}
	}
	var walk func(n *yaml.Node, at string)
	walk = func(n *yaml.Node, at string) {
		if len(out) >= MaxProblems {
			return
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i]
				if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
					out = append(out, fmt.Sprintf("front matter key %q under %s is not a string", k.Value, at))
					continue
				}
				walk(n.Content[i+1], at+"."+k.Value)
			}
		case yaml.SequenceNode:
			for i, c := range n.Content {
				walk(c, fmt.Sprintf("%s[%d]", at, i))
			}
		case yaml.AliasNode:
			out = append(out, fmt.Sprintf("front matter %s uses a YAML alias", at))
		case yaml.ScalarNode:
			switch n.Tag {
			case "!!timestamp":
				out = append(out, fmt.Sprintf("front matter %s is a YAML date; quote it", at))
			case "!!float":
				if f, err := strconv.ParseFloat(strings.TrimPrefix(n.Value, "+"), 64); err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
					out = append(out, fmt.Sprintf("front matter %s is not a finite number", at))
				}
			case "!!binary":
				out = append(out, fmt.Sprintf("front matter %s is binary", at))
			}
		}
	}
	walk(top, "front matter")
	for i := range out {
		out[i] = strings.Replace(out[i], "front matter front matter.", "front matter ", 1)
		out[i] = strings.Replace(out[i], "under front matter is", "is", 1)
	}
	return out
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
