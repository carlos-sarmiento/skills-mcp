package delivery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		return nil, text
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: %v %s", name, err, text)
	}
	return out, ""
}

// The tools are listed for every agent and profile, and work through the
// real MCP client; read_skill serves only the skill its grant covers.
func TestAgentDiscoveryTools(t *testing.T) {
	e, d, srv := setup(t)
	ctx := context.Background()
	// The test grant comes from a header; in production it is the verified
	// Nebartva authorization for that one skill.
	d.Granted = func(*http.Request, string) string { return "" }
	oli := connect(t, srv.URL, "oli", make(chan struct{}, 4))
	tl, err := oli.ListTools(ctx, nil)
	// Three discovery tools, the three instruction tools
	// and share_instruction.
	if err != nil || len(tl.Tools) != 7 {
		t.Fatalf("tools = %d %v", len(tl.Tools), err)
	}
	if oli.InitializeResult().Capabilities.Tools == nil {
		t.Fatal("tools capability missing")
	}

	out, msg := callTool(t, oli, ToolSearch, map[string]any{"query": "ref"})
	if msg != "" {
		t.Fatal(msg)
	}
	skills := out["skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("search = %v", out)
	}
	hit := skills[0].(map[string]any)
	if hit["key"] != "kit/alpha" || hit["description"] != "Alpha skill." || hit["assigned"] != false {
		t.Fatalf("hit = %v", hit)
	}
	for k := range hit {
		if k != "key" && k != "name" && k != "description" && k != "category" && k != "tags" && k != "assigned" {
			t.Fatalf("search result exposes %q", k)
		}
	}

	// An empty skill never matches an empty grant.
	if _, msg := callTool(t, oli, ToolRead, map[string]any{"skill": ""}); !strings.Contains(msg, "no grant") {
		t.Fatalf("empty skill read = %q", msg)
	}
	if _, msg := callTool(t, oli, ToolAssign, map[string]any{"skill": ""}); !strings.Contains(msg, "no grant") {
		t.Fatalf("empty skill assign = %q", msg)
	}
	// No grant: refused, no content.
	if _, msg := callTool(t, oli, ToolRead, map[string]any{"skill": "kit/alpha"}); !strings.Contains(msg, "no grant") {
		t.Fatalf("read without grant = %q", msg)
	}
	if _, msg := callTool(t, oli, ToolSearch, map[string]any{"query": "x", "extra": 1}); !strings.Contains(msg, "invalid arguments") {
		t.Fatalf("unknown argument = %q", msg)
	}
	if _, msg := callTool(t, oli, ToolAssign, map[string]any{"skill": "kit/alpha"}); !strings.Contains(msg, "no grant to assign") {
		t.Fatalf("assign without grant = %q", msg)
	}
	if got := e.For("oli"); len(got) != 0 {
		t.Fatalf("assigned without grant: %v", got)
	}
}

func TestReadSkillNeedsTheMatchingGrant(t *testing.T) {
	_, d, _ := setup(t)
	grant, grantCap := "kit/beta", CapRead
	d.Granted = func(_ *http.Request, c string) string {
		if c != grantCap {
			return ""
		}
		return grant
	}
	srv := httptest.NewServer(d.Handler())
	t.Cleanup(srv.Close)
	oli := connect(t, srv.URL, "oli", make(chan struct{}, 1))
	// A grant for another skill does not open this one.
	if _, msg := callTool(t, oli, ToolRead, map[string]any{"skill": "kit/alpha"}); !strings.Contains(msg, "no grant for kit/alpha") {
		t.Fatalf("mismatched grant = %q", msg)
	}
	grant = "kit/alpha"
	f, msg := callTool(t, oli, ToolRead, map[string]any{"skill": "kit/alpha"})
	if msg != "" || f["content"] != skillMD || len(f["files"].([]any)) != 2 {
		t.Fatalf("read = %v %q", f, msg)
	}
	f, msg = callTool(t, oli, ToolRead, map[string]any{"skill": "kit/alpha", "path": "refs/a b.md"})
	if msg != "" || f["content"] != "ref" {
		t.Fatalf("read file = %v %q", f, msg)
	}
	if _, msg := callTool(t, oli, ToolRead, map[string]any{"skill": "kit/alpha", "path": "nope.md"}); !strings.Contains(msg, "no skill or file") {
		t.Fatalf("missing file = %q", msg)
	}
	// A grant does not assign: only the always-listed manifest is there.
	if got := uris(t, oli); got != "instructions://compose/manifest.json" {
		t.Fatalf("grant leaked into resources: %s", got)
	}
	// A read grant does not assign, and an assign grant for one skill
	// assigns only that one, to the caller.
	if _, msg := callTool(t, oli, ToolAssign, map[string]any{"skill": "kit/alpha"}); !strings.Contains(msg, "no grant to assign") {
		t.Fatalf("read grant assigned = %q", msg)
	}
	grantCap = CapAssign
	if _, msg := callTool(t, oli, ToolAssign, map[string]any{"skill": "kit/beta"}); !strings.Contains(msg, "no grant to assign kit/beta") {
		t.Fatalf("other skill assigned = %q", msg)
	}
	if _, msg := callTool(t, oli, ToolRead, map[string]any{"skill": "kit/alpha"}); !strings.Contains(msg, "no grant for kit/alpha") {
		t.Fatalf("assign grant reads = %q", msg)
	}
	out, msg := callTool(t, oli, ToolAssign, map[string]any{"skill": "kit/alpha"})
	if msg != "" || out["skill"] != "kit/alpha" {
		t.Fatalf("assign = %v %q", out, msg)
	}
	if got := uris(t, oli); !strings.Contains(got, "skill://kit/alpha/SKILL.md") {
		t.Fatalf("assigned skill not delivered: %s", got)
	}
}
