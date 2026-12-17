package delivery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// ---------------------------------------------------------------------------
// Helpers. The skill harness is in delivery_test.go, callTool in tools_test.go.
// ---------------------------------------------------------------------------

// instrPad returns n bytes of predictable text that starts with a heading, so
// two bodies of different sizes are tellable apart inside one render.
func instrPad(n int) string {
	const unit = "abcdefghij"
	var b strings.Builder
	b.WriteString("## Rules\n\n")
	for b.Len() < n {
		b.WriteString(unit)
	}
	return b.String()[:n]
}

func addAgent(t *testing.T, st *store.Store, id string) {
	t.Helper()
	if err := st.AddAgent(context.Background(), id, "human:carlos"); err != nil {
		t.Fatalf("AddAgent(%s): %v", id, err)
	}
}

func newSegment(t *testing.T, st *store.Store, id, body string) {
	t.Helper()
	if _, err := st.CreateSegment(context.Background(), id, "Shared "+id, body, "human:carlos"); err != nil {
		t.Fatalf("CreateSegment(%s): %v", id, err)
	}
}

func newBlock(t *testing.T, title, body string) instructions.Item {
	t.Helper()
	id, err := instructions.NewBlockID()
	if err != nil {
		t.Fatal(err)
	}
	return instructions.Item{Kind: instructions.KindBlock, ID: id, Title: title, Body: body}
}

func saveHuman(t *testing.T, st *store.Store, agent, doc string, rev int, items []instructions.Item) store.MutationResult {
	t.Helper()
	out, err := st.SaveComposition(context.Background(), agent, doc, rev, items, "human:carlos", instructions.AuthorHuman, "test save")
	if err != nil {
		t.Fatalf("SaveComposition(%s/%s): %v", agent, doc, err)
	}
	return out
}

func manage(t *testing.T, st *store.Store, agent, doc string, rev int) {
	t.Helper()
	if _, err := st.SetManaged(context.Background(), agent, doc, true, rev, "human:carlos"); err != nil {
		t.Fatalf("SetManaged(%s/%s): %v", agent, doc, err)
	}
}

func segRev(t *testing.T, st *store.Store, id string) int {
	t.Helper()
	head, err := st.SegmentHeads(context.Background(), []string{id})
	if err != nil || len(head) != 1 {
		t.Fatalf("SegmentHeads(%s): %v %v", id, head, err)
	}
	return head[id].Rev
}

func compositionOf(t *testing.T, st *store.Store, agent, doc string) (instructions.Composition, []instructions.Item, instructions.RenderRow) {
	t.Helper()
	comp, items, row, err := st.CompositionWithItems(context.Background(), agent, doc, 0)
	if err != nil {
		t.Fatalf("CompositionWithItems(%s/%s): %v", agent, doc, err)
	}
	return comp, items, row
}

// readInstr reads one URI over a real MCP client and returns the text and the
// mime type the server actually sent, which is what the client bridge checks.
func readInstr(t *testing.T, cs *mcp.ClientSession, uri string) (string, string, error) {
	t.Helper()
	res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", "", err
	}
	if len(res.Contents) != 1 {
		return "", "", nil
	}
	return res.Contents[0].Text, res.Contents[0].MIMEType, nil
}

func drain(ch chan struct{}) {
	for len(ch) > 0 {
		<-ch
	}
}

// serveRoot serves the root identities of an existing Delivery.
func serveRoot(t *testing.T, d *Delivery) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(d.Handler())
	t.Cleanup(s.Close)
	return s
}

// ---------------------------------------------------------------------------
// Resources
// ---------------------------------------------------------------------------

// A managed agent is served the manifest and one URI per managed render, and a
// later skill assignment leaves them all listed: skills and instructions share
// ONE want map, so neither sync may wipe the other.
func TestInstructionResourcesSurviveSkillChanges(t *testing.T) {
	e, d, srv := setup(t)
	ctx := context.Background()
	st := e.Store
	addAgent(t, st, "felix")
	newSegment(t, st, "rules", instrPad(600))
	out := saveHuman(t, st, "felix", "agents", 0, []instructions.Item{
		{Kind: instructions.KindSegment, Segment: "rules"},
		newBlock(t, "Extra", instrPad(400)),
	})
	if out.Render != 1 || len(out.Digest) != 16 {
		t.Fatalf("first save = %+v", out)
	}
	manage(t, st, "felix", "agents", 1)
	d.NotifyInstructions("felix")

	cs := connect(t, srv.URL, "felix", make(chan struct{}, 8))
	renderURI := instructions.RenderURI("agents", instructions.RenderRef{Render: out.Render, Digest: out.Digest})
	for _, want := range []string{instructions.ManifestURI, renderURI, "skill://kit/alpha/SKILL.md"} {
		if got := uris(t, cs); !strings.Contains(got, want) {
			t.Fatalf("resources = %s, want %s", got, want)
		}
	}

	// Assigning a skill re-syncs the agent; the instruction URIs must stay.
	if err := e.Assign(ctx, "felix", []string{"kit/beta"}, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{instructions.ManifestURI, renderURI, "skill://kit/alpha/SKILL.md", "skill://kit/beta/SKILL.md"} {
		if got := uris(t, cs); !strings.Contains(got, want) {
			t.Fatalf("after assign, resources = %s, want %s", got, want)
		}
	}

	text, mime, err := readInstr(t, cs, instructions.ManifestURI)
	if err != nil {
		t.Fatal(err)
	}
	if mime != instructions.ManifestMimeType {
		t.Fatalf("manifest mime = %q, want %s", mime, instructions.ManifestMimeType)
	}
	var man instructions.Manifest
	if err := json.Unmarshal([]byte(text), &man); err != nil {
		t.Fatalf("manifest %q: %v", text, err)
	}
	if man.V != 1 || man.Agent != "felix" || len(man.Docs) != 1 {
		t.Fatalf("manifest = %+v", man)
	}
	if got := man.Docs["agents"]; got.Render != out.Render || got.Digest != out.Digest {
		t.Fatalf("manifest docs = %+v, want seq %d digest %s", man.Docs, out.Render, out.Digest)
	}

	_, _, row := compositionOf(t, st, "felix", "agents")
	text, mime, err = readInstr(t, cs, renderURI)
	if err != nil {
		t.Fatal(err)
	}
	if mime != instructions.RenderMimeType {
		t.Fatalf("render mime = %q, want %s", mime, instructions.RenderMimeType)
	}
	if text != row.Text {
		t.Fatalf("render text differs from renders.text:\n%q\nwant\n%q", text, row.Text)
	}
	if head := "<!-- composed by skills-mcp: agent=felix doc=agents render=1 digest=" + out.Digest + " -->\n"; !strings.HasPrefix(text, head) {
		t.Fatalf("render does not start with the render header\n%q", text)
	}

	// Turning delivery off removes both instruction URIs and leaves the skills.
	if _, err := st.SetManaged(ctx, "felix", "agents", false, 1, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	d.NotifyInstructions("felix")
	got := uris(t, cs)
	if strings.Contains(got, "instructions://compose/agents/") {
		t.Fatalf("an unmanaged doc is still served: %s", got)
	}
	// The manifest itself is always listed for a root identity, now with
	// no docs in it, which is how the bridge learns to delete the file.
	if !strings.Contains(got, instructions.ManifestURI) {
		t.Fatalf("unmanage dropped the manifest, which the bridge needs to delete the file: %s", got)
	}
	mText, _, err := readInstr(t, cs, instructions.ManifestURI)
	if err != nil {
		t.Fatal(err)
	}
	var empty instructions.Manifest
	if err := json.Unmarshal([]byte(mText), &empty); err != nil || len(empty.Docs) != 0 {
		t.Fatalf("manifest after unmanage = %s (%v)", mText, err)
	}
	if !strings.Contains(got, "skill://kit/alpha/SKILL.md") {
		t.Fatalf("unmanage wiped the skills: %s", got)
	}
	if _, _, err := readInstr(t, cs, renderURI); err == nil {
		t.Fatal("an unmanaged render is still readable")
	}
}

// The bridge lists, then reads by the URI it just listed; a save in between
// must not break that read. Once a newer render replaces it the old seq is gone
// from the listing, yet its own URI still answers with its own stored text,
// because a render is immutable and a template routes any parseable URI.
func TestOldRenderURIKeepsItsText(t *testing.T) {
	e, d, srv := setup(t)
	st := e.Store
	addAgent(t, st, "felix")
	one := saveHuman(t, st, "felix", "soul", 0, []instructions.Item{newBlock(t, "Persona", instrPad(600))})
	manage(t, st, "felix", "soul", 1)
	oldURI := instructions.RenderURI("soul", instructions.RenderRef{Render: one.Render, Digest: one.Digest})
	_, _, rowOne := compositionOf(t, st, "felix", "soul")
	oldText := rowOne.Text

	cs := connect(t, srv.URL, "felix", make(chan struct{}, 8))
	if got := uris(t, cs); !strings.Contains(got, oldURI) {
		t.Fatalf("resources = %s, want %s", got, oldURI)
	}
	two := saveHuman(t, st, "felix", "soul", one.CompRev, []instructions.Item{newBlock(t, "Persona", instrPad(900))})
	if two.Render != one.Render+1 || two.Digest == one.Digest {
		t.Fatalf("second save = %+v after %+v", two, one)
	}
	// What a mutation's commit does in production: tell delivery who changed.
	d.NotifyInstructions("felix")
	newURI := instructions.RenderURI("soul", instructions.RenderRef{Render: two.Render, Digest: two.Digest})

	list := uris(t, cs)
	if !strings.Contains(list, newURI) {
		t.Fatalf("the new render is not listed: %s", list)
	}
	if strings.Contains(list, oldURI) {
		t.Fatalf("a replaced render is still listed: %s", list)
	}
	// The read the bridge makes from the OLD listing still works.
	text, mime, err := readInstr(t, cs, oldURI)
	if err != nil {
		t.Fatalf("the old render URI became unreadable: %v", err)
	}
	if mime != instructions.RenderMimeType {
		t.Fatalf("old render mime = %q", mime)
	}
	if text != oldText {
		t.Fatalf("the old URI returned other text:\n%q\nwant\n%q", text, oldText)
	}
	if head := "<!-- composed by skills-mcp: agent=felix doc=soul render=1 digest=" + one.Digest + " -->\n"; !strings.HasPrefix(text, head) {
		t.Fatalf("old render header = %q", text)
	}
	// The manifest points at the newest render only.
	mText, mMime, err := readInstr(t, cs, instructions.ManifestURI)
	if err != nil {
		t.Fatal(err)
	}
	if mMime != instructions.ManifestMimeType {
		t.Fatalf("manifest mime = %q", mMime)
	}
	var man instructions.Manifest
	if err := json.Unmarshal([]byte(mText), &man); err != nil {
		t.Fatal(err)
	}
	if got := man.Docs["soul"]; got.Render != two.Render || got.Digest != two.Digest {
		t.Fatalf("manifest = %+v, want only seq %d", man.Docs, two.Render)
	}
	// A URI that pairs a real seq with a digest that is not its own is refused,
	// so a URI addresses exactly one text.
	bogus := instructions.RenderURI("soul", instructions.RenderRef{Render: 1, Digest: strings.Repeat("a", 16)})
	if _, _, err := readInstr(t, cs, bogus); err == nil {
		t.Fatal("a made-up render URI was readable")
	}
	// And a seq that was never stored is refused too.
	if _, _, err := readInstr(t, cs, instructions.RenderURI("soul", instructions.RenderRef{Render: 9999, Digest: two.Digest})); err == nil {
		t.Fatal("a seq that was never stored was readable")
	}
}

// Reading a render records it, so the owner can see whether an agent picked up the
// current one; a refused read must not move the record.
func TestRenderReadIsRecorded(t *testing.T) {
	e, d, srv := setup(t)
	ctx := context.Background()
	st := e.Store
	addAgent(t, st, "felix")
	out := saveHuman(t, st, "felix", "identity", 0, []instructions.Item{newBlock(t, "Self", instrPad(400))})
	manage(t, st, "felix", "identity", 1)
	d.NotifyInstructions("felix")
	cs := connect(t, srv.URL, "felix", make(chan struct{}, 8))
	if seq, err := st.LastRenderRead(ctx, "felix", "identity"); err != nil || seq != 0 {
		t.Fatalf("last read before any read = %d %v", seq, err)
	}
	u := instructions.RenderURI("identity", instructions.RenderRef{Render: out.Render, Digest: out.Digest})
	if _, _, err := readInstr(t, cs, u); err != nil {
		t.Fatal(err)
	}
	if seq, err := st.LastRenderRead(ctx, "felix", "identity"); err != nil || seq != out.Render {
		t.Fatalf("last read = %d %v, want %d", seq, err, out.Render)
	}
	if _, _, err := readInstr(t, cs, instructions.RenderURI("identity", instructions.RenderRef{Render: 9999, Digest: out.Digest})); err == nil {
		t.Fatal("a seq that was never stored was readable")
	}
	if seq, err := st.LastRenderRead(ctx, "felix", "identity"); err != nil || seq != out.Render {
		t.Fatalf("a refused read moved the record: %d %v", seq, err)
	}
}

// A segment save moves only the plain follower's render, so only that agent is
// notified: neither an override holder nor an unrelated agent sees
// list_changed, which the bounded wait proves.
func TestSegmentSaveNotifiesOnlyPlainFollowers(t *testing.T) {
	e, d, srv := setup(t)
	ctx := context.Background()
	st := e.Store
	for _, a := range []string{"follower", "holder", "unrelated"} {
		addAgent(t, st, a)
	}
	newSegment(t, st, "shared", instrPad(600))
	saveHuman(t, st, "follower", "agents", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "shared"}})
	saveHuman(t, st, "holder", "agents", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "shared"}})
	saveHuman(t, st, "unrelated", "agents", 0, []instructions.Item{newBlock(t, "Own", instrPad(500))})
	for _, a := range []string{"follower", "holder", "unrelated"} {
		manage(t, st, a, "agents", 1)
	}
	// The holder forks the segment, so a new shared revision cannot move it.
	if _, err := st.EditSegmentOverride(ctx, "holder", "agents", 1, "shared", 1, instrPad(700), "agent:holder", instructions.AuthorAgent, "fork"); err != nil {
		t.Fatal(err)
	}
	d.NotifyInstructions("follower", "holder", "unrelated")

	followed, held, stray := make(chan struct{}, 8), make(chan struct{}, 8), make(chan struct{}, 8)
	connect(t, srv.URL, "follower", followed)
	connect(t, srv.URL, "holder", held)
	connect(t, srv.URL, "unrelated", stray)
	drain(followed)
	drain(held)
	drain(stray)

	res, err := st.UpdateSegment(ctx, "shared", segRev(t, st, "shared"), "Shared", instrPad(900), "human:carlos")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Changed) != 1 || res.Changed[0].AgentID != "follower" {
		t.Fatalf("Changed = %+v, the plain follower alone must have moved", res.Changed)
	}
	var agents []string
	for _, c := range res.Changed {
		agents = append(agents, c.AgentID)
	}
	d.NotifyInstructions(agents...)

	select {
	case <-followed:
	case <-time.After(5 * time.Second):
		t.Fatal("the plain follower got no resources/list_changed")
	}
	// Bounded negative control: wait a fixed time and expect no notification.
	time.Sleep(500 * time.Millisecond)
	if n := len(held); n > 0 {
		t.Fatalf("the override holder got %d list_changed notifications", n)
	}
	if n := len(stray); n > 0 {
		t.Fatalf("the unrelated agent got %d list_changed notifications", n)
	}
}

// A profile identity is served no instruction resources, and every
// instruction tool refuses it.
func TestProfileGetsNoInstructions(t *testing.T) {
	e, d, _ := setup(t)
	st := e.Store
	addAgent(t, st, "felix")
	saveHuman(t, st, "felix", "agents", 0, []instructions.Item{newBlock(t, "Own", instrPad(500))})
	manage(t, st, "felix", "agents", 1)
	d.NotifyInstructions("felix", "felix@reviews")

	prof := httptest.NewServer(d.HandlerFor(func(r *http.Request) string {
		if a := r.Header.Get("X-Test-Agent"); a != "" {
			return a + "@reviews"
		}
		return ""
	}))
	t.Cleanup(prof.Close)
	cs := connect(t, prof.URL, "felix", make(chan struct{}, 4))
	if got := uris(t, cs); strings.Contains(got, "instructions://") {
		t.Fatalf("a profile was served instruction resources: %s", got)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{ToolGetInstructions, map[string]any{"doc": "agents"}},
		{ToolUpdateInstructions, map[string]any{"doc": "agents", "comp_rev": 1, "note": "x",
			"ops": []any{map[string]any{"op": "remove_block", "id": "00000000-0000-7000-8000-000000000000"}}}},
		{ToolImportInstructions, map[string]any{"doc": "agents", "text": "## A\n\nb"}},
	} {
		if _, msg := callTool(t, cs, tc.name, tc.args); !strings.Contains(msg, "profile") {
			t.Fatalf("%s on a profile = %q, want the profile refusal", tc.name, msg)
		}
	}
	// The root identity still gets everything, so this is the identity, not data.
	if got := uris(t, connect(t, serveRoot(t, d).URL, "felix", make(chan struct{}, 4))); !strings.Contains(got, instructions.ManifestURI) {
		t.Fatalf("the root identity lost its manifest: %s", got)
	}
}

// ---------------------------------------------------------------------------
// Tools
// ---------------------------------------------------------------------------

// An agent's edit_segment against a stale shared_rev is a conflict that writes
// nothing; with the rev it actually read, the fork is created and delivered.
func TestEditSegmentStaleSharedRev(t *testing.T) {
	e, d, srv := setup(t)
	ctx := context.Background()
	st := e.Store
	addAgent(t, st, "felix")
	newSegment(t, st, "rules", instrPad(600))
	out := saveHuman(t, st, "felix", "agents", 0, []instructions.Item{{Kind: instructions.KindSegment, Segment: "rules"}})
	manage(t, st, "felix", "agents", 1)
	d.NotifyInstructions("felix")
	cs := connect(t, srv.URL, "felix", make(chan struct{}, 8))

	got, msg := callTool(t, cs, ToolGetInstructions, map[string]any{"doc": "agents"})
	if msg != "" {
		t.Fatal(msg)
	}
	if got["doc"] != "agents" || got["managed"] != true || got["comp_rev"].(float64) != 1 || got["render"].(float64) != 1 {
		t.Fatalf("get = %v", got)
	}
	if got["limit"].(float64) != float64(instructions.Max("agents")) {
		t.Fatalf("get limit = %v, want %d", got["limit"], instructions.Max("agents"))
	}
	if got["size"].(float64) <= 0 {
		t.Fatalf("get size = %v", got["size"])
	}
	items := got["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", got["items"])
	}
	it := items[0].(map[string]any)
	if it["kind"] != "segment" || it["ref"] != "segment:rules" || it["title"] != "Shared rules" {
		t.Fatalf("segment item = %v", it)
	}
	// The agent gets the shared text and the revision it must fork from.
	if body, ok := it["body"].(string); !ok || !strings.Contains(body, "## Rules") {
		t.Fatalf("a plain reference carries no shared body: %v", it)
	}
	if it["shared_rev"].(float64) != 1 || it["fork_rev"] != nil {
		t.Fatalf("a plain reference reports the wrong heads: %v", it)
	}
	shared := segRev(t, st, "rules")

	// The owner moves the segment; the agent still holds the old shared_rev. The
	// follower's render legitimately moves here, so the conflict check
	// below compares against where it stands after that save.
	if _, err := st.UpdateSegment(ctx, "rules", shared, "Shared rules", instrPad(700), "human:carlos"); err != nil {
		t.Fatal(err)
	}
	_, _, afterSeg := compositionOf(t, st, "felix", "agents")
	_, msg = callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 1, "note": "tighten the rule",
		"ops": []any{map[string]any{"op": "edit_segment", "segment": "rules", "shared_rev": shared, "body": instrPad(650)}},
	})
	if !strings.Contains(msg, "conflict") || !strings.Contains(msg, "segment:rules") {
		t.Fatalf("stale shared_rev = %q", msg)
	}
	comp, _, row := compositionOf(t, st, "felix", "agents")
	if comp.CurrentRev != out.CompRev || row.Seq != afterSeg.Seq {
		t.Fatalf("the conflicted write changed rows: rev %d render %d, want %d/%d", comp.CurrentRev, row.Seq, out.CompRev, afterSeg.Seq)
	}
	if n := segRev(t, st, "rules"); n != shared+1 {
		t.Fatalf("segment rev = %d, want %d", n, shared+1)
	}

	// With the rev it actually read, the fork is created and delivered.
	up, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 1, "note": "tighten the rule",
		"ops": []any{map[string]any{"op": "edit_segment", "segment": "rules", "shared_rev": shared + 1, "body": instrPad(650)}},
	})
	if msg != "" {
		t.Fatalf("edit_segment with a current shared_rev = %q", msg)
	}
	// comp_rev 2 is the agent's own revision; the render moved twice, once for
	// the operator's segment save and once for this fork.
	if up["comp_rev"].(float64) != 2 || up["render"].(float64) < 2 || up["size"].(float64) <= 0 {
		t.Fatalf("update out = %v", up)
	}
	_, items2, _ := compositionOf(t, st, "felix", "agents")
	if items2[0].Kind != instructions.KindOverride || items2[0].ForkRev != shared+1 {
		t.Fatalf("item after the fork = %+v", items2[0])
	}
	// get now shows the override's own body under the shared title.
	got, msg = callTool(t, cs, ToolGetInstructions, map[string]any{"doc": "agents"})
	if msg != "" {
		t.Fatal(msg)
	}
	o := got["items"].([]any)[0].(map[string]any)
	if o["kind"] != "override" || o["ref"] != "segment:rules" || o["fork_rev"].(float64) != float64(shared+1) || !strings.Contains(o["body"].(string), "## Rules") {
		t.Fatalf("override item = %v", o)
	}
	// An override reports its own fork point and the shared head it drifts from.
	if o["shared_rev"].(float64) != float64(shared+1) {
		t.Fatalf("override shared_rev = %v, want %d", o["shared_rev"], shared+1)
	}
	// restore_segment turns it back into a plain reference.
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 2, "note": "back to shared",
		"ops": []any{map[string]any{"op": "restore_segment", "segment": "rules"}},
	}); msg != "" {
		t.Fatalf("restore_segment = %q", msg)
	}
	_, items3, _ := compositionOf(t, st, "felix", "agents")
	if items3[0].Kind != instructions.KindSegment {
		t.Fatalf("restore_segment left %+v", items3[0])
	}
}

// Ordered ops all apply, and a list with one bad op writes nothing at all.
func TestOpsApplyInOrderOrNotAtAll(t *testing.T) {
	e, d, srv := setup(t)
	st := e.Store
	addAgent(t, st, "felix")
	b1 := newBlock(t, "One", instrPad(500))
	b2 := newBlock(t, "Two", instrPad(500))
	saveHuman(t, st, "felix", "agents", 0, []instructions.Item{b1, b2})
	manage(t, st, "felix", "agents", 1)
	d.NotifyInstructions("felix")
	cs := connect(t, srv.URL, "felix", make(chan struct{}, 8))

	out, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 1, "note": "reorganise",
		"ops": []any{
			map[string]any{"op": "add_block", "title": "Three", "body": instrPad(450), "after": "block:" + b1.ID},
			map[string]any{"op": "edit_block", "id": b2.ID, "title": "Second"},
		},
	})
	if msg != "" {
		t.Fatalf("ops = %q", msg)
	}
	if out["comp_rev"].(float64) != 2 {
		t.Fatalf("out = %v", out)
	}
	_, items, _ := compositionOf(t, st, "felix", "agents")
	if len(items) != 3 || items[1].Kind != instructions.KindBlock || items[1].Title != "Three" {
		t.Fatalf("items after add_block = %+v", items)
	}
	if items[2].Title != "Second" {
		t.Fatalf("edit_block did not retitle: %+v", items)
	}
	three := items[1].ID
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 2, "note": "to the top",
		"ops": []any{map[string]any{"op": "move_item", "ref": "block:" + three}},
	}); msg != "" {
		t.Fatalf("move_item = %q", msg)
	}
	_, items, _ = compositionOf(t, st, "felix", "agents")
	if items[0].ID != three {
		t.Fatalf("move_item did not move it to the top: %+v", items)
	}
	// A list whose second op is bad writes nothing at all.
	before := items
	_, msg = callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 3, "note": "half applied",
		"ops": []any{
			map[string]any{"op": "remove_block", "id": three},
			map[string]any{"op": "edit_block", "id": "00000000-0000-7000-8000-000000000000", "title": "Ghost"},
		},
	})
	if !strings.Contains(msg, "invalid") {
		t.Fatalf("a bad op in a list = %q", msg)
	}
	_, after, _ := compositionOf(t, st, "felix", "agents")
	if len(after) != len(before) || after[0].ID != before[0].ID {
		t.Fatalf("a rejected op list changed the items: %+v vs %+v", after, before)
	}
	// A malformed ref is refused before anything is written.
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 3, "note": "sneaky",
		"ops": []any{map[string]any{"op": "remove_block", "id": "not-a-uuid"}},
	}); !strings.Contains(msg, "invalid") {
		t.Fatalf("remove_block with a bad id = %q", msg)
	}
	_, still, _ := compositionOf(t, st, "felix", "agents")
	if len(still) != len(before) {
		t.Fatalf("a malformed ref changed the items: %+v", still)
	}
}

// An agent-authored revision that would cut the body by more than half is
// refused, and nothing is written.
func TestAgentShrinkRejected(t *testing.T) {
	e, d, srv := setup(t)
	st := e.Store
	addAgent(t, st, "felix")
	big := newBlock(t, "Long", instrPad(3000))
	small := newBlock(t, "Short", instrPad(1200))
	out := saveHuman(t, st, "felix", "agents", 0, []instructions.Item{big, small})
	manage(t, st, "felix", "agents", 1)
	d.NotifyInstructions("felix")
	cs := connect(t, srv.URL, "felix", make(chan struct{}, 8))

	_, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 1, "note": "drop the long block",
		"ops": []any{map[string]any{"op": "remove_block", "id": big.ID}},
	})
	if !strings.Contains(msg, "shrink") {
		t.Fatalf("a 60 percent cut = %q, want a shrink refusal", msg)
	}
	comp, _, row := compositionOf(t, st, "felix", "agents")
	if comp.CurrentRev != 1 || row.Seq != out.Render {
		t.Fatalf("the refused shrink was written: rev %d render %d", comp.CurrentRev, row.Seq)
	}
	// A small edit by the same agent goes through.
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 1, "note": "retitle",
		"ops": []any{map[string]any{"op": "edit_block", "id": small.ID, "title": "Shorter"}},
	}); msg != "" {
		t.Fatalf("small edit = %q", msg)
	}
	// The argument layer is strict: a required note, a current head, a known op,
	// and no way to name another agent.
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 2, "note": "",
		"ops": []any{map[string]any{"op": "edit_block", "id": small.ID, "title": "X"}},
	}); !strings.Contains(msg, "note") {
		t.Fatalf("empty note = %q", msg)
	}
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 99, "note": "stale",
		"ops": []any{map[string]any{"op": "edit_block", "id": small.ID, "title": "Y"}},
	}); !strings.Contains(msg, "conflict") {
		t.Fatalf("stale comp_rev = %q", msg)
	}
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 2, "note": "no such op",
		"ops": []any{map[string]any{"op": "add_segment", "segment": "rules"}},
	}); !strings.Contains(msg, "unknown op") {
		t.Fatalf("add_segment = %q", msg)
	}
	if _, msg := callTool(t, cs, ToolUpdateInstructions, map[string]any{
		"doc": "agents", "comp_rev": 2, "note": "extra", "agent": "oli",
		"ops": []any{map[string]any{"op": "edit_block", "id": small.ID, "title": "Z"}},
	}); !strings.Contains(msg, "invalid arguments") {
		t.Fatalf("an agent argument = %q", msg)
	}
	// An unknown doc and a missing composition are clear errors.
	if _, msg := callTool(t, cs, ToolGetInstructions, map[string]any{"doc": "soul"}); !strings.Contains(msg, "no composition") {
		t.Fatalf("missing composition = %q", msg)
	}
	if _, msg := callTool(t, cs, ToolGetInstructions, map[string]any{"doc": "bogus"}); !strings.Contains(msg, "invalid") {
		t.Fatalf("bad doc = %q", msg)
	}
}

// import_agent_instructions creates the composition once from the agent's own
// text and refuses to run over content that already exists.
func TestImportToolOnce(t *testing.T) {
	e, d, srv := setup(t)
	st := e.Store
	addAgent(t, st, "oli")
	d.NotifyInstructions("oli")
	cs := connect(t, srv.URL, "oli", make(chan struct{}, 8))

	text := "# Oli\n\n## Mission\n\nShip it.\n\n## Rules\n\nNo force pushes.\n"
	out, msg := callTool(t, cs, ToolImportInstructions, map[string]any{"doc": "user", "text": text})
	if msg != "" {
		t.Fatalf("import = %q", msg)
	}
	if out["comp_rev"].(float64) != 1 || out["managed"] != false || out["doc"] != "user" {
		t.Fatalf("import out = %v", out)
	}
	comp, items, row := compositionOf(t, st, "oli", "user")
	if comp.Managed || comp.CurrentRev != 1 || row.Seq != 1 {
		t.Fatalf("imported composition = %+v render %d", comp, row.Seq)
	}
	if len(items) < 3 {
		t.Fatalf("imported items = %+v, want the preamble plus both headings", items)
	}
	if _, msg := callTool(t, cs, ToolImportInstructions, map[string]any{"doc": "user", "text": text}); !strings.Contains(msg, "cannot be imported over") {
		t.Fatalf("a second import = %q", msg)
	}
	// Until the owner manages it, its render is not served.
	if got := uris(t, cs); strings.Contains(got, "instructions://compose/user/") {
		t.Fatalf("an unmanaged import was served: %s", got)
	}
	manage(t, st, "oli", "user", 1)
	d.NotifyInstructions("oli")
	want := instructions.RenderURI("user", instructions.RenderRef{Render: row.Seq, Digest: row.Digest})
	if got := uris(t, cs); !strings.Contains(got, want) {
		t.Fatalf("after manage, resources = %s, want %s", got, want)
	}
}

// All seven tools are listed, each with a description and an input schema.
func TestInstructionToolsAreListed(t *testing.T) {
	_, _, srv := setup(t)
	cs := connect(t, srv.URL, "felix", make(chan struct{}, 4))
	tl, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{ToolSearch: false, ToolRead: false, ToolAssign: false,
		ToolGetInstructions: false, ToolUpdateInstructions: false, ToolImportInstructions: false, ToolShareInstruction: false}
	for _, tool := range tl.Tools {
		if _, ok := want[tool.Name]; !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		want[tool.Name] = true
		if len(tool.Description) < 20 {
			t.Fatalf("tool %s has no usable description", tool.Name)
		}
		if tool.InputSchema == nil {
			t.Fatalf("tool %s has no input schema", tool.Name)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("tool %s is not listed", name)
		}
	}
}
