package instructions

import (
	"strings"
	"testing"
)

func seg(body string) SegmentRev { return SegmentRev{Title: "t", Body: body, Rev: 1} }

// TestRenderHeaderAndDigest pins the render header: the exact header, its regex, and that
// the digest covers exactly everything after line 1.
func TestRenderHeaderAndDigest(t *testing.T) {
	items := []Item{{Kind: KindBlock, ID: mustID(t), Title: "A", Body: "first"}, {Kind: KindBlock, ID: mustID(t), Title: "B", Body: "second"}}
	text, digest, size, err := Render("felix", DocAgents, 7, items, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantLine := "<!-- composed by skills-mcp: agent=felix doc=agents render=7 digest=" + digest + " -->"
	lines := strings.Split(text, "\n")
	if lines[0] != wantLine {
		t.Errorf("line 1:\n got %q\nwant %q", lines[0], wantLine)
	}
	if _, ok := ParseHeader(lines[0]); !ok {
		t.Errorf("HeaderRE does not match its own header: %q", lines[0])
	}
	if DigestBody(Body(text)) != digest {
		t.Error("digest does not cover the body after line 1")
	}
	if size != len(text) {
		t.Errorf("agents size: got %d, want UTF-8 bytes %d", size, len(text))
	}
	if Body(text) != text[len(lines[0])+1:] {
		t.Error("Body is not everything after line 1")
	}
	if !strings.HasSuffix(text, "second\n") || strings.HasSuffix(text, "\n\n") {
		t.Errorf("bad ending: %q", text[len(text)-12:])
	}
	if !strings.Contains(text, "first\n\nsecond") {
		t.Errorf("items are not joined by one blank line: %q", text)
	}
}

// TestRenderHeaderRE pins the header regex on the shapes that must not parse.
func TestRenderHeaderRE(t *testing.T) {
	good := "<!-- composed by skills-mcp: agent=a1 doc=user render=12 digest=0123456789abcdef -->"
	if _, ok := ParseHeader(good); !ok {
		t.Fatalf("should parse: %q", good)
	}
	bad := []string{
		"<!-- composed by skills-mcp: agent=A doc=agents render=1 digest=0123456789abcdef -->",
		"<!-- composed by skills-mcp: agent=a doc=agents render=0 digest=0123456789abcdef -->",
		"<!-- composed by skills-mcp: agent=a doc=personas render=1 digest=0123456789abcdef -->",
		"<!-- composed by skills-mcp: agent=a doc=agents render=1 digest=0123456789abcde -->",
		"<!-- composed by skills-mcp: agent=a doc=agents render=1 digest=0123456789ABCDEF -->",
		"<!-- composed by skills-mcp: agent= doc=agents render=1 digest=0123456789abcdef -->",
		"x <!-- composed by skills-mcp: agent=a doc=agents render=1 digest=0123456789abcdef -->",
		"<!-- composed by skills-mcp: agent=a doc=agents render=1 digest=0123456789abcdef --> x",
	}
	for _, s := range bad {
		if _, ok := ParseHeader(s); ok {
			t.Errorf("should not parse: %q", s)
		}
	}
}

// TestRenderUnits checks the two size counters: agents in UTF-8 bytes, the three
// persona docs in UTF-16 code units. One emoji is 4 bytes and 2 code units,
// exactly where the two disagree.
func TestRenderUnits(t *testing.T) {
	face := string(rune(0x1F600))
	if got := Size(DocAgents, face); got != 4 {
		t.Errorf("agents: got %d bytes, want 4", got)
	}
	for _, d := range PersonaDocs() {
		if got := Size(d, face); got != 2 {
			t.Errorf("%s: got %d units, want 2", d, got)
		}
	}
}

// TestRenderTrimsAndRejects covers the rules Render enforces.
func TestRenderTrimsAndRejects(t *testing.T) {
	segs := map[string]SegmentRev{"red": seg("body  \t\n")}
	items := []Item{{Kind: KindSegment, Segment: "red"}}
	text, _, _, err := Render("felix", DocAgents, 1, items, segs)
	if err != nil {
		t.Fatal(err)
	}
	if Body(text) != "body\n" {
		t.Errorf("got %q, want %q", Body(text), "body\n")
	}
	if _, _, _, err := Render("felix", DocAgents, 1, items, nil); err == nil {
		t.Error("a missing segment should be an error")
	}
	arch := map[string]SegmentRev{"red": {Body: "b", Rev: 1, Archived: true}}
	if _, _, _, err := Render("felix", DocAgents, 1, items, arch); err == nil {
		t.Error("an archived segment should be an error")
	}
	if _, _, _, err := Render("felix", DocAgents, 1, nil, nil); err == nil {
		t.Error("an empty item list should be an error")
	}
	if _, _, _, err := Render("felix", "personas", 1, items, segs); err == nil {
		t.Error("an unknown doc should be an error")
	}
}

// TestRenderOverrideUsesItsOwnBody checks that an override renders its own text
// while the shared segment keeps moving underneath it.
func TestRenderOverrideUsesItsOwnBody(t *testing.T) {
	segs := map[string]SegmentRev{"red": seg("SHARED")}
	items := []Item{{Kind: KindOverride, Segment: "red", ForkRev: 1, Body: "LOCAL"}}
	text, _, _, err := Render("felix", DocAgents, 1, items, segs)
	if err != nil {
		t.Fatal(err)
	}
	b := Body(text)
	if !strings.Contains(b, "LOCAL") || strings.Contains(b, "SHARED") {
		t.Errorf("override did not win: %q", b)
	}
}

// TestItemsJSONShape pins the three item JSON shapes exactly:
// a plain reference carries no fork_rev or body, an override carries both,
// and a block carries id, title and body and no segment.
func TestItemsJSONShape(t *testing.T) {
	id := mustID(t)
	in := []Item{
		{Kind: KindSegment, Segment: "red"},
		{Kind: KindOverride, Segment: "blue", ForkRev: 3, Body: "local"},
		{Kind: KindBlock, ID: id, Title: "T", Body: "b"},
	}
	raw, err := MarshalItems(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "[{\"kind\":\"segment\",\"segment\":\"red\"}," +
		"{\"kind\":\"override\",\"segment\":\"blue\",\"fork_rev\":3,\"body\":\"local\"}," +
		"{\"kind\":\"block\",\"id\":\"" + id + "\",\"title\":\"T\",\"body\":\"b\"}]"
	if raw != want {
		t.Errorf("stored JSON:\n got %s\nwant %s", raw, want)
	}
	back, err := UnmarshalItems([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 3 || back[1].ForkRev != 3 || back[2].ID != id {
		t.Errorf("round trip lost data: %+v", back)
	}
}

// TestValidateItemsRejects pins the schema rules: duplicate segment
// references, a bad id, a zero fork_rev, a non-UUIDv7 block id and a long
// title are all caller errors.
func TestValidateItemsRejects(t *testing.T) {
	cases := []struct {
		name  string
		items []Item
	}{
		{"duplicate segment", []Item{{Kind: KindSegment, Segment: "a"}, {Kind: KindSegment, Segment: "a"}}},
		{"duplicate across kinds", []Item{{Kind: KindSegment, Segment: "a"}, {Kind: KindOverride, Segment: "a", ForkRev: 1, Body: "b"}}},
		{"bad segment id", []Item{{Kind: KindSegment, Segment: "A"}}},
		{"zero fork_rev", []Item{{Kind: KindOverride, Segment: "a", ForkRev: 0, Body: "b"}}},
		{"non-uuid block", []Item{{Kind: KindBlock, ID: "not-a-uuid", Title: "T", Body: "b"}}},
		{"wrong block version", []Item{{Kind: KindBlock, ID: "00000000-0000-4000-8000-000000000000", Title: "T", Body: "b"}}},
		{"empty title", []Item{{Kind: KindBlock, ID: mustID(t), Title: "", Body: "b"}}},
		{"long title", []Item{{Kind: KindBlock, ID: mustID(t), Title: strings.Repeat("x", 81), Body: "b"}}},
		{"unknown kind", []Item{{Kind: "segment2"}}},
		{"oversized body", []Item{{Kind: KindBlock, ID: mustID(t), Title: "T", Body: strings.Repeat("x", BodyMax+1)}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := ValidateItems(c.items); err == nil {
				t.Errorf("%s should be rejected", c.name)
			}
			if _, err := MarshalItems(c.items); err == nil {
				t.Errorf("%s should not marshal", c.name)
			}
		})
	}
}

func mustID(t *testing.T) string {
	t.Helper()
	id, err := NewBlockID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
