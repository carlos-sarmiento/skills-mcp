package discover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skill(name string) string {
	return "---\nname: " + name + "\ndescription: Does " + name + " things.\n---\n# " + name + "\n"
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	write(t, root, "dev/forgejo-ci/SKILL.md", skill("forgejo-ci"))
	write(t, root, "dev/forgejo-ci/references/a.md", "ref")
	write(t, root, "dev/forgejo-ci/inner/SKILL.md", skill("inner"))
	write(t, root, "media/astryx/SKILL.md", skill("astryx"))
	write(t, root, ".github/x/SKILL.md", skill("hidden-dir"))
	write(t, root, "README.md", "not a skill")
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "media/astryx/leak")); err != nil {
		t.Fatal(err)
	}
	got, err := Find(root, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range got {
		names = append(names, s.Name+"@"+s.Dir)
	}
	if strings.Join(names, ",") != "astryx@media/astryx,forgejo-ci@dev/forgejo-ci,inner@dev/forgejo-ci/inner" {
		t.Fatalf("names = %v", names)
	}
	ci := got[1]
	if len(ci.Files) != 2 || ci.Files[0].Path != "SKILL.md" || ci.Files[1].Path != "references/a.md" {
		t.Fatalf("forgejo-ci files = %+v (nested skill must not be included)", ci.Files)
	}
	for _, f := range got[0].Files {
		if f.Path == "leak" {
			t.Fatal("symlink served")
		}
	}
	sub, err := Find(root, "media")
	if err != nil || len(sub) != 1 || sub[0].Dir != "media/astryx" {
		t.Fatalf("subdir = %+v %v", sub, err)
	}
	// A subdir cannot climb out of the snapshot: "../.." cleans to root.
	if up, err := Find(root, "../.."); err != nil || len(up) != len(got) {
		t.Fatalf("../.. = %d skills, %v", len(up), err)
	}
}

func TestFindErrors(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/SKILL.md", skill("same"))
	write(t, root, "b/SKILL.md", skill("same"))
	if _, err := Find(root, ""); err == nil || !strings.Contains(err.Error(), "used by both") {
		t.Fatalf("duplicate = %v", err)
	}
	root2 := t.TempDir()
	write(t, root2, "a/SKILL.md", "# no front matter")
	if got, err := Find(root2, ""); err != nil || len(got) != 0 {
		t.Fatalf("missing front matter = %v, %v; want skipped, no error", got, err)
	}
	if _, err := Find(root2, "missing"); err == nil {
		t.Fatal("missing subdir accepted")
	}
}

// One broken skill is held back with its reasons; the rest still serve
//.
func TestScanIsolatesBrokenSkills(t *testing.T) {
	root := t.TempDir()
	write(t, root, "good/SKILL.md", skill("good"))
	write(t, root, "good/ref.md", "fine")
	write(t, root, "nofm/SKILL.md", "# no front matter")
	write(t, root, "badname/SKILL.md", "---\nname: Bad Name\ndescription: x\n---\n")
	write(t, root, "date/SKILL.md", "---\nname: dated\ndescription: d\nupdated: 2026-11-25\n---\n")
	write(t, root, "nan/SKILL.md", "---\nname: nan\ndescription: d\nweight: .nan\n---\n")
	write(t, root, "numname/SKILL.md", "---\nname: 123\ndescription: d\n---\n")
	write(t, root, "intkey/SKILL.md", "---\nname: intkey\ndescription: d\nmetadata:\n  1: one\n---\n")
	write(t, root, "alias/SKILL.md", "---\nname: alias\ndescription: &d text\nsummary: *d\n---\n")
	write(t, root, "latin1/SKILL.md", "---\nname: latin1\ndescription: caf\xe9\n---\n")
	// poster-image's break (yaml-test-suite QB6E): yaml.v3 parses it, a
	// YAML 1.2 parser (what agents use) does not.
	write(t, root, "wrapped/SKILL.md", "---\nname: wrapped\ndescription: \"Starts here and\nwraps here.\"\n---\n")
	// Root (as in CI) reads mode-0 files, so only test that unprivileged.
	canDeny := os.Geteuid() != 0
	if canDeny {
		write(t, root, "unreadable/SKILL.md", skill("unreadable"))
		write(t, root, "unreadable/secret.md", "x")
		if err := os.Chmod(filepath.Join(root, "unreadable/secret.md"), 0); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Scan(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 1 || res.Skills[0].Name != "good" || len(res.Skills[0].Files) != 2 {
		t.Fatalf("servable = %+v; want only good with 2 files", res.Skills)
	}
	want := map[string]string{
		"nofm":    "no YAML front matter",
		"badname": "not a valid skill name",
		"date":    "updated is a YAML date",
		"nan":     "weight is not a finite number",
		"numname": "name must be a string",
		"intkey":  "is not a string",
		"alias":   "uses a YAML alias",
		"latin1":  "not valid UTF-8",
		"wrapped": "not valid YAML 1.2",
	}
	if canDeny {
		want["unreadable"] = "secret.md is unreadable"
	}
	got := map[string]Invalid{}
	for _, inv := range res.Invalid {
		got[inv.Dir] = inv
	}
	for dir, frag := range want {
		inv, ok := got[dir]
		if !ok {
			t.Errorf("%s: not reported invalid", dir)
			continue
		}
		if !strings.Contains(strings.Join(inv.Problems, "; "), frag) {
			t.Errorf("%s: problems %q lack %q", dir, inv.Problems, frag)
		}
	}
	if got["date"].Name != "dated" || got["badname"].Name != "" {
		t.Errorf("names: date=%q badname=%q", got["date"].Name, got["badname"].Name)
	}
	// A broken skill's name does not count as taken: a valid skill with the
	// same name still serves.
	write(t, root, "good2/SKILL.md", skill("dated"))
	res, err = Scan(root, "")
	if err != nil || len(res.Skills) != 2 {
		t.Fatalf("after valid twin: %d skills, %v", len(res.Skills), err)
	}
}

func TestPathProblem(t *testing.T) {
	for in, bad := range map[string]bool{"SKILL.md": false, "a/b.md": false, "a\\b.md": true, "a/\x00": true, "\xff.md": true} {
		if (PathProblem(in) != "") != bad {
			t.Errorf("%q: %q", in, PathProblem(in))
		}
	}
}

func TestParseFrontMatter(t *testing.T) {
	cases := map[string]bool{
		skill("ok-name"):                             true,
		"\ufeff" + skill("bom"):                      true,
		"---\nname: Bad Name\ndescription: x\n---\n": false,
		"---\nname: ok\n---\n":                       false,
		"---\nname: [\n---\n":                        false,
		"no front matter":                            false,
	}
	for in, ok := range cases {
		_, _, err := ParseFrontMatter([]byte(in))
		if (err == nil) != ok {
			t.Errorf("%q: err = %v", in, err)
		}
	}
}

func TestTags(t *testing.T) {
	cases := map[string]string{
		"---\nname: a\ndescription: d\ntags: [docs, Office, docs]\n---\n":               "docs,Office",
		"---\nname: a\ndescription: d\ncategory: research\n---\n":                       "research",
		"---\nname: a\ndescription: d\nmetadata:\n  tags: \"web, search\"\n---\n":       "web,search",
		"---\nname: a\ndescription: d\nmetadata:\n  kit:\n    dependencies: [x]\n---\n": "",
		"---\nname: a\ndescription: d\ntags: {bad: map}\n---\n":                         "",
		"---\nname: a\ndescription: d\ntags: [\"<script>\", ok]\n---\n":                 "ok",
	}
	for in, want := range cases {
		if got := strings.Join(Tags([]byte(in)), ","); got != want {
			t.Errorf("Tags(%q) = %q, want %q", in, got, want)
		}
	}
}
