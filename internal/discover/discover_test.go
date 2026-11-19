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
	if _, err := Find(root2, ""); err == nil {
		t.Fatal("missing front matter accepted")
	}
	if _, err := Find(root2, "missing"); err == nil {
		t.Fatal("missing subdir accepted")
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
