package instructions

import (
	"strings"
	"testing"
)

// TestImportGoldenFiles is the import round-trip gate: the seven instruction
// files in testdata (synthetic, shaped like real agent files) import, render
// and round-trip exactly. The contract is
// Body(Render(Import(x))) == NormalizeBlocks(x), which is what makes an
// import safe: nothing in a curated file is quietly rewritten.
func TestImportGoldenFiles(t *testing.T) {
	files := []struct {
		name, doc string
	}{
		{"builder-AGENTS.md", DocAgents},
		{"builder-SOUL.md", DocSoul},
		{"builder-IDENTITY.md", DocIdentity},
		{"builder-USER.md", DocUser},
		{"reviewer-AGENTS.md", DocAgents},
		{"planner-AGENTS.md", DocAgents},
		{"helper-AGENTS.md", DocAgents},
	}
	for _, f := range files {
		t.Run(f.name, func(t *testing.T) {
			x := readFixture(t, f.name)
			items, err := Import(x, nil)
			if err != nil {
				t.Fatalf("Import(%s): %v", f.name, err)
			}
			if len(items) == 0 {
				t.Fatalf("Import(%s): no items", f.name)
			}
			for _, it := range items {
				if it.Kind != KindBlock {
					t.Fatalf("Import(%s): got kind %q, want block", f.name, it.Kind)
				}
				if !isUUIDv7(it.ID) {
					t.Errorf("Import(%s): id %q is not a UUIDv7", f.name, it.ID)
				}
				if n := CodePoints(it.Title); n < 1 || n > 80 {
					t.Errorf("Import(%s): title %q is %d code points", f.name, it.Title, n)
				}
				if it.Body == "" {
					t.Errorf("Import(%s): block %q has an empty body", f.name, it.Title)
				}
			}
			// Unique block ids: two blocks with one id would make the item list
			// ambiguous and let one edit change two blocks.
			seen := map[string]bool{}
			for _, it := range items {
				if seen[it.ID] {
					t.Fatalf("Import(%s): block id %q appears twice", f.name, it.ID)
				}
				seen[it.ID] = true
			}
			text, digest, size, err := Render("felix-test", f.doc, 1, items, nil)
			if err != nil {
				t.Fatalf("Render(%s): %v", f.name, err)
			}
			want, err := NormalizeBlocks(x)
			if err != nil {
				t.Fatalf("NormalizeBlocks(%s): %v", f.name, err)
			}
			if got := Body(text); got != want {
				t.Errorf("golden contract broken for %s:\n got %d bytes\nwant %d bytes\nfirst diff at %d", f.name, len(got), len(want), firstDiff(got, want))
			}
			if DigestBody(Body(text)) != digest {
				t.Errorf("%s: digest does not match the body it names", f.name)
			}
			if size != Size(f.doc, text) {
				t.Errorf("%s: reported size %d, recomputed %d", f.name, size, Size(f.doc, text))
			}
			// Every render stays inside the size limits, which is the real-world check that the
			// chosen limits fit real-world files.
			if vs := CheckRender("felix-test", f.doc, size, Size(f.doc, Body(text)), 0); len(vs) > 0 {
				t.Errorf("%s renders at %d %s and breaks a size limit: %v", f.name, size, Unit(f.doc), vs)
			}
			if !strings.HasPrefix(text, header("felix-test", f.doc, 1, digest)) {
				t.Errorf("%s: line 1 is not the render header", f.name)
			}
			// The rendered body must still hold every heading of the source, so a
			// dropped section cannot pass the byte comparison by luck.
			for _, ln := range strings.Split(x, "\n") {
				if strings.HasPrefix(ln, headingPrefix) && !strings.Contains(Body(text), ln) {
					t.Errorf("%s: heading %q is missing from the render", f.name, ln)
				}
			}
		})
	}
}

// TestImportGoldenFileBlockCounts pins the block count of each fixture, so a
// change to the split rule cannot silently move sections around while still
// round-tripping. The numbers are what "## " produces on the fixtures:
// fenced "## " lines and "##NoSpace" stay inside their section.
func TestImportGoldenFileBlockCounts(t *testing.T) {
	want := map[string]int{
		"builder-AGENTS.md":   7,
		"builder-SOUL.md":     6,
		"builder-IDENTITY.md": 2,
		"builder-USER.md":     2,
		"reviewer-AGENTS.md":  7,
		"planner-AGENTS.md":   6,
		"helper-AGENTS.md":    5,
	}
	for name, wantN := range want {
		t.Run(name, func(t *testing.T) {
			items, err := Import(readFixture(t, name), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != wantN {
				t.Errorf("%s: %d blocks, want %d", name, len(items), wantN)
			}
		})
	}
}
