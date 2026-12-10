package instructions

import "testing"

// The URIs the client bridge asks for are built here and parsed back by the
// reader, so the round trip and the rejects are the delivery contract.
func TestRenderURIRoundTrip(t *testing.T) {
	for _, doc := range Docs() {
		ref := RenderRef{Render: 12, Digest: "0123abcDEF"[0:0] + "0123456789abcdef"}
		uri := RenderURI(doc, ref)
		want := ManifestScheme + "://compose/" + doc + "/r12-0123456789abcdef/" + FileOf(doc)
		if uri != want {
			t.Fatalf("RenderURI(%s) = %s, want %s", doc, uri, want)
		}
		gotDoc, gotRef, file, ok := ParseRenderURI(uri)
		if !ok || gotDoc != doc || gotRef != ref || file != FileOf(doc) {
			t.Fatalf("ParseRenderURI(%s) = %s %+v %s %v", uri, gotDoc, gotRef, file, ok)
		}
	}
	if b, err := ManifestJSON("felix", map[string]RenderRef{"agents": {Render: 3, Digest: "aaaaaaaaaaaaaaaa"}}); err != nil || string(b) != `{"v":1,"agent":"felix","docs":{"agents":{"render":3,"digest":"aaaaaaaaaaaaaaaa"}}}` {
		t.Fatalf("ManifestJSON = %s %v", b, err)
	}
	if ManifestFingerprint([]byte("x")) == ManifestFingerprint([]byte("y")) {
		t.Fatal("fingerprint collides")
	}
}

func TestParseRenderURIRejects(t *testing.T) {
	bad := []string{
		"",
		"skill://kit/alpha/SKILL.md",
		"instructions://compose/manifest.json",
		"instructions://compose/agents/r1-0123456789abcdef",                // no file
		"instructions://compose/agents/r1-0123456789abcdef/SOUL.md",        // wrong file for the doc
		"instructions://compose/soul/r1-0123456789abcdef/AGENTS.md",        // wrong file for the doc
		"instructions://compose/agents/r1-0123456789abcde/AGENTS.md",       // 15-char digest
		"instructions://compose/agents/r1-0123456789abcdef0/AGENTS.md",     // 17-char digest
		"instructions://compose/agents/r1-0123456789ABCDEF/AGENTS.md",      // uppercase hex
		"instructions://compose/agents/r0-0123456789abcdef/AGENTS.md",      // seq 0
		"instructions://compose/agents/r-0123456789abcdef/AGENTS.md",       // no digits
		"instructions://compose/agents/r007-0123456789abcdef/AGENTS.md",    // leading zeros
		"instructions://compose/agents/r+7-0123456789abcdef/AGENTS.md",     // plus sign
		"instructions://compose/agents/q7-0123456789abcdef/AGENTS.md",      // not r
		"instructions://compose/bogus/r7-0123456789abcdef/AGENTS.md",       // not a doc
		"instructions://compose/agents/deep/r7-0123456789abcdef/AGENTS.md", // too many segments
		"instructions://compose/manifest.json",                             // the manifest is not a render
	}
	for _, u := range bad {
		if _, _, _, ok := ParseRenderURI(u); ok {
			t.Errorf("ParseRenderURI(%q) accepted", u)
		}
	}
}
