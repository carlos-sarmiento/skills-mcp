package delivery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// share_instruction works only under the share grant, adds the rule to every
// agent's AGENTS.md, notifies every managed follower, and is refused on a
// profile route.
func TestShareInstruction(t *testing.T) {
	e, d, _ := setup(t)
	st := e.Store
	granted := false
	d.HasGrant = func(_ *http.Request, c string) bool { return granted && c == CapShare }
	srv := httptest.NewServer(d.Handler())
	t.Cleanup(srv.Close)
	for _, a := range []string{"felix", "viola"} {
		addAgent(t, st, a)
		saveHuman(t, st, a, "agents", 0, []instructions.Item{newBlock(t, "Own", instrPad(400))})
		manage(t, st, a, "agents", 1)
	}
	d.NotifyInstructions("felix", "viola")
	changed := make(chan struct{}, 8)
	connect(t, srv.URL, "viola", changed)
	drain(changed)
	oli := connect(t, srv.URL, "oli", make(chan struct{}, 1))
	args := map[string]any{"segment": "staging-not-public", "title": "Staging is not public",
		"body": "## Staging is not public\n\nNever call it public.", "shared_rev": 0, "note": "agents keep calling staging public"}

	if _, msg := callTool(t, oli, ToolShareInstruction, args); !strings.Contains(msg, "no grant to share instructions") || !strings.Contains(msg, CapShare) {
		t.Fatalf("without grant = %q", msg)
	}
	if page, _ := st.Segments(context.Background(), "", ""); len(page.Items) != 0 {
		t.Fatal("a refused call created a segment")
	}
	granted = true
	out, msg := callTool(t, oli, ToolShareInstruction, args)
	if msg != "" || out["created"] != true || out["rev"].(float64) != 1 {
		t.Fatalf("share = %v %q", out, msg)
	}
	if got := out["added_to"].([]any); len(got) != 2 {
		t.Fatalf("added_to = %v", got)
	}
	// viola is managed, so its new render reaches its live session.
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no list_changed for a managed follower")
	}
	_, _, row := compositionOf(t, st, "viola", "agents")
	if !strings.Contains(row.Text, "Never call it public.") {
		t.Fatalf("viola render lacks the rule:\n%s", row.Text)
	}
	// Editing needs the current revision.
	args["shared_rev"], args["body"] = 1, "## Staging is not public\n\nNever, ever call it public."
	if out, msg = callTool(t, oli, ToolShareInstruction, args); msg != "" || out["rev"].(float64) != 2 {
		t.Fatalf("update = %v %q", out, msg)
	}
	// A profile route never shares, even with the grant.
	prof := httptest.NewServer(d.HandlerFor(func(r *http.Request) string { return r.Header.Get("X-Test-Agent") + "@work" }))
	t.Cleanup(prof.Close)
	po := connect(t, prof.URL, "oli", make(chan struct{}, 1))
	if _, msg := callTool(t, po, ToolShareInstruction, args); msg != ProfileDenied {
		t.Fatalf("profile = %q", msg)
	}
}
