package webapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/carlos-sarmiento/skills-mcp/internal/admin"
	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Instruction routes in the browser (D25). These tests drive
// the whole handler, so a route that forgot the allow list fails here.

// pad returns n bytes of predictable text, the same trick the store tests use
// to push a body past a D15 limit.
func pad(n int) string {
	const unit = "abcdefghij"
	head := "[000000]"
	if n < 7 {
		return head[:n]
	}
	b := "[" + strings.Repeat("0", 6-len(fmt.Sprint(n))) + fmt.Sprint(n) + "]"
	for len(b) < n {
		b += unit
	}
	return b[:n]
}

// newBlockID returns a fresh block id, the shape the UI sends for a new block.
func newBlockID(t *testing.T) string {
	t.Helper()
	id, err := instructions.NewBlockID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// storeBlock makes one block item for a store call.
func storeBlock(title, body string) instructions.Item {
	id, err := instructions.NewBlockID()
	if err != nil {
		panic(err)
	}
	return instructions.Item{Kind: instructions.KindBlock, ID: id, Title: title, Body: body}
}

func first(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// adminGate is the gate of a deployment where only members of
// instruction-admins may edit composed instructions. req() sends that group
// for carlos-sub; notAdmin strips it.
func adminGate() *Gate {
	g := gate()
	g.InstructionAdminGroups = []string{"instruction-admins"}
	return g
}

// notAdmin makes req() a different person who is in allowed_groups but not in
// the instruction admin group.
func notAdmin(r *http.Request) {
	r.Header.Set("Remote-User", "staff-member")
	r.Header.Set("Remote-Groups", "admins,staff")
}

// instructionAPI returns a handler over a fresh store, the store itself, and
// the agent IDs each committed mutation notified delivery for.
func instructionAPI(t *testing.T, g *Gate) (http.Handler, *store.Store, *[]string) {
	t.Helper()
	st := testStore(t)
	notified := []string{}
	api := &API{Admin: &admin.Service{Store: st}, Gate: g,
		UI:     fstest.MapFS{"index.html": {Data: []byte("<html>")}},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Notify: func(agents []string) { notified = append(notified, agents...) }}
	return api.Handler(), st, &notified
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	return context.Background()
}

// addAgent adds an agent through the store, so the composition routes accept
// it.
func addAgent(t *testing.T, st *store.Store, id string) {
	t.Helper()
	if err := st.AddAgent(ctx(t), id, "human:carlos"); err != nil {
		t.Fatalf("AddAgent(%s): %v", id, err)
	}
}

func tok(g *Gate, kind, subject string) string {
	return g.Token(Human{Kind: kind, Issuer: g.Issuer, Subject: subject, Session: "sess-1"})
}

// withWrite sets the two headers a browser write needs.
func withWrite(token string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("Origin", "https://skills.example.com")
		r.Header.Set(CSRFHeader, token)
	}
}

// jsonBody encodes a request body; using Go values keeps the tests readable
// where JSON quoting would eat all the punctuation.
func jsonBody(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// call sends one request as the owner with a body and the CSRF headers.
func call(srv http.Handler, g *Gate, method, path string, body any) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := req(method, path, withWrite(tok(g, "human", "carlos-sub")))
	if body != nil {
		r.Body = io.NopCloser(strings.NewReader(jsonBody(body)))
	}
	srv.ServeHTTP(w, r)
	return w
}

// blockItem and segItem build one item each, the way the UI sends them.
func blockItem(id, title, body string) map[string]any {
	return map[string]any{"kind": "block", "id": id, "title": title, "body": body}
}

func segItem(seg string) map[string]any {
	return map[string]any{"kind": "segment", "segment": seg}
}

// TestInstructionRoutesAreAdminOnly pins D25 from the outside: an agent browser
// session is refused even on a GET, a person outside
// browser.instruction_admin_groups is refused too, and only a member gets through. The group check in
// gate.go already passed for all three, so these 403s are the instruction rule
// and nothing else.
func TestInstructionRoutesAreAdminOnly(t *testing.T) {
	g := adminGate()
	srv, _, _ := instructionAPI(t, g)
	paths := []string{
		"GET /api/instructions/config",
		"GET /api/segments",
		"GET /api/segments/red-lines",
		"GET /api/segments/red-lines/revisions/1",
		"GET /api/compositions/felix/agents",
		"GET /api/compositions/felix/agents/revisions",
		"GET /api/compositions/felix/agents/renders",
		"GET /api/compositions/felix/agents/diff?from=1&to=2",
		"GET /api/instructions/review",
		"GET /api/instructions/status",
		"GET /api/instructions/candidates",
		"POST /api/segments",
		"POST /api/instructions/preview",
		"PUT /api/segments/red-lines",
		"POST /api/segments/red-lines/promote",
		"POST /api/segments/red-lines/archive",
		"POST /api/segments/red-lines/unarchive",
		"PUT /api/compositions/felix/agents",
		"POST /api/compositions/felix/agents/import",
		"POST /api/compositions/felix/agents/managed",
		"POST /api/compositions/felix/agents/block-to-segment",
		"POST /api/compositions/felix/agents/discard-override",
		"POST /api/compositions/felix/agents/revert",
		"POST /api/compositions/felix/agents/revisions/1/review",
	}
	for _, p := range paths {
		parts := strings.SplitN(p, " ", 2)
		m, path := parts[0], parts[1]
		// An agent's isolated browser, in the allowed group, holding a valid CSRF
		// token: refused. On a GET the refusal must name the instruction rule,
		// because a GET is otherwise something an agent session may do. On a
		// write the gate's own agent rule answers first, which is the better
		// message; either way the request never reaches an instruction handler.
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, agentReq(m, path, withWrite(tok(g, "agent", "felix"))))
		if w.Code != http.StatusForbidden {
			t.Errorf("agent %s: %d %s, want 403", p, w.Code, w.Body)
			continue
		}
		if m == "GET" && !strings.Contains(w.Body.String(), "instruction_admin_required") {
			t.Errorf("agent %s: %s, want the body to name the instruction rule", p, w.Body)
		}
		if m != "GET" && !strings.Contains(w.Body.String(), "read_only") && !strings.Contains(w.Body.String(), "instruction_admin_required") {
			t.Errorf("agent %s: %s, want an agent refusal", p, w.Body)
		}
		// A person who is not an instruction admin, with their own valid token.
		w = httptest.NewRecorder()
		other := tok(g, "human", "staff-member")
		srv.ServeHTTP(w, req(m, path, func(r *http.Request) {
			notAdmin(r)
			withWrite(other)(r)
		}))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "instruction_admin_required") {
			t.Errorf("non-admin human %s: %d %s, want 403 instruction_admin_required", p, w.Code, w.Body)
		}
		// The admin gets through: none of these may answer 403 for them. An
		// empty body makes most of them a 400 or 404, which is proof the gate
		// let the request reach the handler.
		w = httptest.NewRecorder()
		srv.ServeHTTP(w, req(m, path, withWrite(tok(g, "human", "carlos-sub"))))
		if w.Code == http.StatusForbidden {
			t.Errorf("admin %s: refused with %s", p, w.Body)
		}
	}
}

// TestInstructionWritesNeedCSRF: an admin's request without the CSRF header is
// still refused, and the refusal names csrf_failed rather than the admin rule.
func TestInstructionWritesNeedCSRF(t *testing.T) {
	g := adminGate()
	srv, _, _ := instructionAPI(t, g)
	// No CSRF header at all.
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req("POST", "/api/segments", func(r *http.Request) { r.Header.Set("Origin", "https://skills.example.com") }))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "csrf_failed") {
		t.Fatalf("no csrf = %d %s", w.Code, w.Body)
	}
	// CSRF present, wrong Origin.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("POST", "/api/segments", func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
		r.Header.Set(CSRFHeader, tok(g, "human", "carlos-sub"))
	}))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "csrf_failed") {
		t.Fatalf("wrong origin = %d %s", w.Code, w.Body)
	}
	// A non-admin's write is answered by the admin rule, not the CSRF rule, so
	// the reason a person sees is the one that applies to them.
	w = httptest.NewRecorder()
	other := tok(g, "human", "staff-member")
	srv.ServeHTTP(w, req("POST", "/api/segments", func(r *http.Request) {
		notAdmin(r)
		withWrite(other)(r)
	}))
	if !strings.Contains(w.Body.String(), "instruction_admin_required") {
		t.Fatalf("non-admin write = %d %s", w.Code, w.Body)
	}
}

// TestGateIsInstructionAdmin checks the group rule itself: an empty list
// admits nobody, an agent session is refused whatever groups it carries, and
// only a person in one of the listed groups gets through.
func TestGateIsInstructionAdmin(t *testing.T) {
	g := gate()
	carlos := Human{Kind: "human", Issuer: g.Issuer, Subject: "carlos-sub", Groups: []string{"admins", "instruction-admins"}}
	if g.IsInstructionAdmin(carlos) {
		t.Fatal("an empty group list admitted someone")
	}
	g.InstructionAdminGroups = []string{"instruction-admins"}
	if !g.IsInstructionAdmin(carlos) {
		t.Fatal("a member of the instruction admin group was refused")
	}
	// An agent browser session carrying the admin group gets nothing: the kind
	// is checked first (D25).
	if g.IsInstructionAdmin(Human{Kind: "agent", Issuer: AgentIssuer, Subject: "felix", Groups: []string{"instruction-admins"}}) {
		t.Fatal("an agent session was admitted as an instruction admin")
	}
	// allowed_groups alone is not enough.
	if g.IsInstructionAdmin(Human{Kind: "human", Issuer: g.Issuer, Subject: "staff-member", Groups: []string{"admins"}}) {
		t.Fatal("a person outside the instruction admin group was admitted")
	}
	g.InstructionAdminGroups = append(g.InstructionAdminGroups, "ops")
	if !g.IsInstructionAdmin(Human{Kind: "human", Issuer: g.Issuer, Subject: "o", Groups: []string{"ops"}}) {
		t.Fatal("the group list does not behave as a list")
	}
}

// TestPromoteThroughTheAPI covers what the API must do around a promote: the
// persisted segment revision, promoted_from, the followers that get notified,
// and the 409 that names the heads when the operator's dialog is stale (D18, D20).
func TestPromoteThroughTheAPI(t *testing.T) {
	g := adminGate()
	srv, st, notified := instructionAPI(t, g)
	addAgent(t, st, "felix")
	addAgent(t, st, "oli")
	if w := call(srv, g, "POST", "/api/segments", map[string]any{"id": "red-lines", "title": "Red lines", "body": pad(400)}); w.Code != 200 {
		t.Fatalf("create segment = %d %s", w.Code, w.Body)
	}
	seed := func(agent string) {
		w := call(srv, g, "PUT", "/api/compositions/"+agent+"/agents", map[string]any{
			"expected_comp_rev": 0, "note": "seed",
			"items": []any{segItem("red-lines"), blockItem(newBlockID(t), "Keep", pad(500))}})
		if w.Code != 200 {
			t.Fatalf("save %s = %d %s", agent, w.Code, w.Body)
		}
	}
	seed("felix")
	seed("oli")
	// felix overrides red-lines the way the agent tool does (the store's write
	// path); the browser only promotes and discards.
	if _, err := st.EditSegmentOverride(ctx(t), "felix", "agents", 1, "red-lines", 1, "FELIX OWN", "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatal(err)
	}
	*notified = nil
	// A promote whose segment head is wrong is 409 and changes nothing.
	w := call(srv, g, "POST", "/api/segments/red-lines/promote", map[string]any{
		"agent": "felix", "doc": "agents", "expected_comp_rev": 2, "expected_segment_rev": 9, "segment": "red-lines"})
	if w.Code != http.StatusConflict {
		t.Fatalf("stale promote = %d %s, want 409", w.Code, w.Body)
	}
	var conf struct {
		Error   string         `json:"error"`
		CompRev int            `json:"composition_rev"`
		Segs    map[string]int `json:"segments"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conf); err != nil {
		t.Fatal(err)
	}
	if conf.Error != "conflict" || conf.CompRev != 2 || conf.Segs["red-lines"] != 1 {
		t.Fatalf("D18 body = %s, want the current heads", w.Body)
	}
	if *notified != nil {
		t.Fatalf("a refused promote notified %v", *notified)
	}
	// The real promote.
	w = call(srv, g, "POST", "/api/segments/red-lines/promote", map[string]any{
		"agent": "felix", "doc": "agents", "expected_comp_rev": 2, "expected_segment_rev": 1, "segment": "red-lines"})
	if w.Code != 200 {
		t.Fatalf("promote = %d %s", w.Code, w.Body)
	}
	var mut mutation
	if err := json.Unmarshal(w.Body.Bytes(), &mut); err != nil {
		t.Fatal(err)
	}
	if mut.SegmentRev != 2 || mut.CompRev != 3 {
		t.Fatalf("promote heads = %+v", mut)
	}
	// The persisted segment revision is felix's body and names its origin,
	// which is what makes a promote auditable after the fact.
	d, err := st.Segment(ctx(t), "red-lines")
	if err != nil {
		t.Fatal(err)
	}
	if d.Body != "FELIX OWN" || d.Rev != 2 {
		t.Fatalf("segment after promote = %+v", d)
	}
	if len(d.Revisions) != 2 || d.Revisions[0].PromotedFrom != "felix/agents@2" {
		t.Fatalf("promoted_from = %+v, want felix/agents@2", d.Revisions)
	}
	// Everyone whose render text actually moved was notified: oli, whose
	// shared body moved underneath it. felix is not on the list because its
	// text did not change, only the kind of the item, so D10 appended no
	// render for it and there is nothing to tell it.
	got := map[string]bool{}
	for _, a := range *notified {
		got[a] = true
	}
	if !got["oli"] {
		t.Fatalf("notified %v, want at least oli", *notified)
	}
	if got["felix"] {
		t.Fatalf("notified %v, but felix's render text did not change", *notified)
	}
	if len(*notified) != 1 {
		t.Fatalf("notified %v, want exactly oli", *notified)
	}
	if len(d.Followers) != 2 {
		t.Fatalf("followers after promote = %+v, want felix and oli", d.Followers)
	}
	// Promoting an item that is not an override is a caller error.
	if w := call(srv, g, "POST", "/api/segments/red-lines/promote", map[string]any{
		"agent": "oli", "doc": "agents", "expected_comp_rev": 1, "expected_segment_rev": 2, "segment": "red-lines"}); w.Code != http.StatusBadRequest {
		t.Fatalf("promote of a plain reference = %d %s, want 400", w.Code, w.Body)
	}
}

// TestBlockToSegmentIsAtomic: one call creates the segment from the block body
// and replaces the block with a plain reference. A refusal leaves neither half
// behind.
func TestBlockToSegmentIsAtomic(t *testing.T) {
	g := adminGate()
	srv, st, _ := instructionAPI(t, g)
	addAgent(t, st, "felix")
	id := newBlockID(t)
	other := newBlockID(t)
	w := call(srv, g, "PUT", "/api/compositions/felix/agents", map[string]any{
		"expected_comp_rev": 0, "note": "seed",
		"items": []any{blockItem(id, "Shared rule", pad(400)), blockItem(other, "Mine", pad(300))}})
	if w.Code != 200 {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	count := func() int {
		all, err := st.Segments(ctx(t), "", "")
		if err != nil {
			t.Fatal(err)
		}
		return len(all.Items)
	}
	before := count()
	// A stale head refuses the whole thing: no orphan segment row.
	w = call(srv, g, "POST", "/api/compositions/felix/agents/block-to-segment", map[string]any{
		"expected_comp_rev": 7, "block_id": id, "segment_id": "shared-rule", "title": "Shared rule"})
	if w.Code != http.StatusConflict {
		t.Fatalf("stale block-to-segment = %d %s, want 409", w.Code, w.Body)
	}
	if count() != before {
		t.Fatalf("a refused block-to-segment left a segment behind")
	}
	// An id that already exists is a caller error and still leaves nothing.
	if w := call(srv, g, "POST", "/api/segments", map[string]any{"id": "taken", "title": "T", "body": pad(300)}); w.Code != 200 {
		t.Fatalf("create segment = %d %s", w.Code, w.Body)
	}
	w = call(srv, g, "POST", "/api/compositions/felix/agents/block-to-segment", map[string]any{
		"expected_comp_rev": 1, "block_id": id, "segment_id": "taken", "title": "Shared rule"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("existing id = %d %s, want 400", w.Code, w.Body)
	}
	if count() != before+1 {
		t.Fatalf("the pre-created segment vanished: %d to %d", before, count())
	}
	// The real call: the segment holds the block body and the item list now
	// references it plainly.
	w = call(srv, g, "POST", "/api/compositions/felix/agents/block-to-segment", map[string]any{
		"expected_comp_rev": 1, "block_id": id, "segment_id": "shared-rule", "title": "Shared rule"})
	if w.Code != 200 {
		t.Fatalf("block-to-segment = %d %s", w.Code, w.Body)
	}
	d, err := st.Segment(ctx(t), "shared-rule")
	if err != nil {
		t.Fatalf("the segment half did not commit: %v", err)
	}
	if d.Rev != 1 || d.Title != "Shared rule" || d.Body != pad(400) {
		t.Fatalf("new segment = %+v body=%q, want the block body", d, first(d.Body, 40))
	}
	if d.References != 1 || d.OverrideN != 0 {
		t.Fatalf("new segment usage = %+v, want one plain reference", d)
	}
	_, its, row, err := st.CompositionWithItems(ctx(t), "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(its) != 2 || its[0].Kind != instructions.KindSegment || its[0].Segment != "shared-rule" {
		t.Fatalf("items after block-to-segment = %+v, want the block replaced by a reference", its)
	}
	if its[1].Kind != instructions.KindBlock || its[1].ID != other {
		t.Fatalf("the other block moved or vanished: %+v", its[1])
	}
	// Only the item kind changed, so D10 adds no render row: the agent is not
	// disturbed for identical text.
	if row.Seq != 1 {
		t.Fatalf("renders after block-to-segment = %d, want 1 (D10)", row.Seq)
	}
	// An unknown block id is a 409 naming the block, not a 500, and the head
	// does not move.
	w = call(srv, g, "POST", "/api/compositions/felix/agents/block-to-segment", map[string]any{
		"expected_comp_rev": 2, "block_id": "no-such-block", "segment_id": "another", "title": "T"})
	if w.Code != http.StatusConflict {
		t.Fatalf("unknown block = %d %s, want 409", w.Code, w.Body)
	}
	comp, _, _, err := st.CompositionWithItems(ctx(t), "felix", "agents", 0)
	if err != nil || comp.CurrentRev != 2 {
		t.Fatalf("a refused block-to-segment moved the head: %+v %v", comp, err)
	}
}

// TestReviewRevertThroughTheAPI covers the Review screen's two buttons: Revert,
// which appends a new head carrying the older items and re-renders, and Keep,
// which is idempotent and clears the badge.
func TestReviewRevertThroughTheAPI(t *testing.T) {
	g := adminGate()
	srv, st, notified := instructionAPI(t, g)
	addAgent(t, st, "felix")
	w := call(srv, g, "PUT", "/api/compositions/felix/agents", map[string]any{
		"expected_comp_rev": 0, "note": "seed",
		"items": []any{blockItem(newBlockID(t), "A", pad(400))}})
	if w.Code != 200 {
		t.Fatalf("seed = %d %s", w.Code, w.Body)
	}
	agentSave := func(rev int, body, note string) {
		if _, err := st.SaveComposition(ctx(t), "felix", "agents", rev,
			[]instructions.Item{storeBlock("A", body)}, "agent:felix", instructions.AuthorAgent, note); err != nil {
			t.Fatal(err)
		}
	}
	agentSave(1, pad(500), "agent edit one")
	agentSave(2, pad(600), "agent edit two")
	// The queue carries both, oldest first, each with the diff it caused.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/review", nil))
	if w.Code != 200 {
		t.Fatalf("review = %d %s", w.Code, w.Body)
	}
	var q struct {
		Revisions []struct {
			Rev   int               `json:"rev"`
			Agent string            `json:"agent"`
			Note  string            `json:"note"`
			Diff  instructions.Diff `json:"diff"`
		} `json:"revisions"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil {
		t.Fatal(err)
	}
	if q.Count != 2 || len(q.Revisions) != 2 {
		t.Fatalf("queue = %s, want two entries and a badge of 2", w.Body)
	}
	if q.Revisions[0].Rev != 2 || q.Revisions[1].Rev != 3 {
		t.Fatalf("queue order = %d,%d, want oldest first", q.Revisions[0].Rev, q.Revisions[1].Rev)
	}
	if q.Revisions[0].Diff.Additions == 0 || q.Revisions[0].Note != "agent edit one" {
		t.Fatalf("queue entry = %+v, want its diff and note", q.Revisions[0])
	}
	// Revert to revision 2 from the current head 3.
	*notified = nil
	w = call(srv, g, "POST", "/api/compositions/felix/agents/revert", map[string]any{
		"expected_comp_rev": 3, "to_rev": 2, "note": "undo the second edit"})
	if w.Code != 200 {
		t.Fatalf("revert = %d %s", w.Code, w.Body)
	}
	var mut mutation
	if err := json.Unmarshal(w.Body.Bytes(), &mut); err != nil {
		t.Fatal(err)
	}
	if mut.CompRev != 4 || !mut.RenderAdded {
		t.Fatalf("revert result = %+v, want a new head and a new render", mut)
	}
	// The persisted revision carries the older item list, the revert author
	// kind, and is reviewed the moment it lands (D22).
	revs, err := st.CompositionRevisions(ctx(t), "felix", "agents", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(revs.Items) != 4 {
		t.Fatalf("revisions = %+v, want four: a revert appends, never deletes", revs.Items)
	}
	head := revs.Items[0]
	if head.Rev != 4 || head.AuthorKind != instructions.AuthorRevert || head.ReviewedBy != "human:carlos-sub" || head.RenderSeq != 4 {
		t.Fatalf("revert revision = %+v", head)
	}
	if head.Note != "undo the second edit" {
		t.Fatalf("revert note = %q", head.Note)
	}
	_, its, row, err := st.CompositionWithItems(ctx(t), "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(its) != 1 || its[0].Body != pad(500) {
		t.Fatalf("reverted items = %+v, want revision 2's list", its)
	}
	if row.Seq != 4 || row.Cause != instructions.CauseRevert {
		t.Fatalf("revert render = %+v", row)
	}
	// The agent whose file moved was notified, once.
	if len(*notified) != 1 || (*notified)[0] != "felix" {
		t.Fatalf("notified %v, want exactly felix", *notified)
	}
	// The audit row names the revert and carries no body.
	acts, err := (&admin.Service{Store: st}).QueryActivity(ctx(t), admin.ActivityQuery{Action: "composition_revert", Limit: 10})
	if err != nil || len(acts) != 1 {
		t.Fatalf("composition_revert audit rows = %d %v, want 1", len(acts), err)
	}
	if strings.Contains(acts[0].Detail, pad(500)) {
		t.Fatalf("audit detail holds a body: %s", acts[0].Detail)
	}
	// to_rev must name a revision in the past.
	if w := call(srv, g, "POST", "/api/compositions/felix/agents/revert", map[string]any{"expected_comp_rev": 4, "to_rev": 4}); w.Code != http.StatusBadRequest {
		t.Fatalf("revert to the head = %d %s, want 400", w.Code, w.Body)
	}
	// Keep clears the queue entry and the badge, and is idempotent.
	if w := call(srv, g, "POST", "/api/compositions/felix/agents/revisions/3/review", map[string]any{}); w.Code != 200 {
		t.Fatalf("keep = %d %s", w.Code, w.Body)
	}
	if w := call(srv, g, "POST", "/api/compositions/felix/agents/revisions/3/review", map[string]any{}); w.Code != 200 {
		t.Fatalf("keep twice = %d %s, want idempotent", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/review", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil {
		t.Fatal(err)
	}
	if q.Count != 1 || len(q.Revisions) != 1 || q.Revisions[0].Rev != 2 {
		t.Fatalf("queue after keep = %s, want only revision 2", w.Body)
	}
	// The counter only ever grows: a second revert from head 4 works.
	if w := call(srv, g, "POST", "/api/compositions/felix/agents/revert", map[string]any{"expected_comp_rev": 4, "to_rev": 2}); w.Code != 200 {
		t.Fatalf("second revert = %d %s", w.Code, w.Body)
	}
}

// TestSaveBarAnswers covers what the Save bar hits: the 409 shape the Reload
// action needs (D18), the 422 that lists oversized renders (D16), the shrink
// guard (D17), and the caller errors.
func TestSaveBarAnswers(t *testing.T) {
	g := adminGate()
	srv, st, notified := instructionAPI(t, g)
	addAgent(t, st, "felix")
	put := func(body map[string]any) *httptest.ResponseRecorder {
		return call(srv, g, "PUT", "/api/compositions/felix/agents", body)
	}
	// Creating one needs expected_comp_rev 0.
	if w := put(map[string]any{"expected_comp_rev": 4, "note": "x", "items": []any{blockItem(newBlockID(t), "A", pad(400))}}); w.Code != http.StatusConflict {
		t.Fatalf("create with a stale head = %d %s, want 409", w.Code, w.Body)
	}
	// A save with no note is refused: D14 wants a reason for every human save.
	if w := put(map[string]any{"expected_comp_rev": 0, "items": []any{blockItem(newBlockID(t), "A", pad(400))}}); w.Code != http.StatusBadRequest {
		t.Fatalf("save without a note = %d %s, want 400", w.Code, w.Body)
	}
	// A reference to a segment that does not exist is a 404, not a 500.
	if w := put(map[string]any{"expected_comp_rev": 0, "note": "x", "items": []any{segItem("nope")}}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown segment = %d %s, want 404", w.Code, w.Body)
	}
	// An item list the store rejects is a 400.
	if w := put(map[string]any{"expected_comp_rev": 0, "note": "x", "items": []any{}}); w.Code != http.StatusBadRequest {
		t.Fatalf("empty items = %d %s, want 400", w.Code, w.Body)
	}
	// The real save.
	if w := put(map[string]any{"expected_comp_rev": 0, "note": "first", "items": []any{blockItem(newBlockID(t), "A", pad(400))}}); w.Code != 200 {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	*notified = nil
	// A stale save answers with the current head so the UI can reload.
	w := put(map[string]any{"expected_comp_rev": 0, "note": "stale", "items": []any{blockItem(newBlockID(t), "A", pad(500))}})
	if w.Code != http.StatusConflict {
		t.Fatalf("stale save = %d %s, want 409", w.Code, w.Body)
	}
	var conf struct {
		Error   string `json:"error"`
		CompRev int    `json:"composition_rev"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conf); err != nil {
		t.Fatal(err)
	}
	if conf.Error != "conflict" || conf.CompRev != 1 {
		t.Fatalf("D18 body = %s", w.Body)
	}
	if *notified != nil {
		t.Fatalf("a refused save notified %v", *notified)
	}
	// An oversized body is D16's 422 with the limit code.
	if w := put(map[string]any{"expected_comp_rev": 1, "note": "too big", "items": []any{blockItem(newBlockID(t), "A", pad(instructions.BodyMax+1))}}); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "limit") {
		t.Fatalf("oversized save = %d %s, want 422 limit", w.Code, w.Body)
	}
	// A shrinking save from the browser is allowed: D17 guards the agent tools
	// only, precisely so the owner always has a way to cut a file down. The
	// result still reports the size, which is what the bar shows.
	if w := put(map[string]any{"expected_comp_rev": 1, "note": "shrink", "items": []any{blockItem(newBlockID(t), "A", pad(300))}}); w.Code != http.StatusOK {
		t.Fatalf("shrinking human save = %d %s, want 200: D17 is agent-only", w.Code, w.Body)
	}
	// Preview answers without writing and reports the same limit trouble,
	// which is how the UI can warn while the owner types. The count before and
	// after must be identical: a preview never touches the store.
	before, err := st.CompositionRevisions(ctx(t), "felix", "agents", "", "")
	if err != nil {
		t.Fatal(err)
	}
	w = call(srv, g, "POST", "/api/instructions/preview", map[string]any{
		"agent": "felix", "doc": "agents", "items": []any{blockItem(newBlockID(t), "A", pad(450))}})
	if w.Code != 200 {
		t.Fatalf("preview = %d %s", w.Code, w.Body)
	}
	var pv store.PreviewResult
	if err := json.Unmarshal(w.Body.Bytes(), &pv); err != nil {
		t.Fatal(err)
	}
	if pv.Text == "" || pv.Digest == "" || pv.Size == 0 || pv.Limit != instructions.Max("agents") {
		t.Fatalf("preview = %+v", pv)
	}
	if revs, err := st.CompositionRevisions(ctx(t), "felix", "agents", "", ""); err != nil || len(revs.Items) != len(before.Items) {
		t.Fatalf("preview wrote revisions: %d, was %d (%v)", len(revs.Items), len(before.Items), err)
	}
	// An unknown agent or doc is a caller error on every route that takes one.
	for _, p := range []string{"/api/compositions/felix/bogus", "/api/compositions/UPPER/agents", "/api/instructions/candidates?doc=bogus"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req("GET", p, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", p, w.Code, w.Body)
		}
	}
	// The composition payload carries the shared title, body and rev for each
	// item, which is what lets the UI draw the drift pill and the side-by-side
	// diff without a request per item. This also proves the added fields really
	// serialize: instructions.Item has its own MarshalJSON, and embedding it
	// here would answer for the whole struct and drop them.
	if w := call(srv, g, "POST", "/api/segments", map[string]any{"id": "shared-note", "title": "Shared note", "body": pad(320)}); w.Code != 200 {
		t.Fatalf("create segment = %d %s", w.Code, w.Body)
	}
	if w := call(srv, g, "PUT", "/api/compositions/felix/agents", map[string]any{
		"expected_comp_rev": 2, "note": "use shared",
		"items": []any{segItem("shared-note"), blockItem(newBlockID(t), "A", pad(400))}}); w.Code != 200 {
		t.Fatalf("use shared = %d %s", w.Code, w.Body)
	}
	if _, err := st.EditSegmentOverride(ctx(t), "felix", "agents", 3, "shared-note", 1, "MY OWN", "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/compositions/felix/agents", nil))
	if w.Code != 200 {
		t.Fatalf("read composition = %d %s", w.Code, w.Body)
	}
	var compResp struct {
		CompRev int    `json:"comp_rev"`
		Unit    string `json:"unit"`
		Limit   int    `json:"limit"`
		Warn    int    `json:"warn"`
		Items   []struct {
			Kind      string `json:"kind"`
			Segment   string `json:"segment"`
			ForkRev   int    `json:"fork_rev"`
			Title     string `json:"title"`
			SharedRev int    `json:"shared_rev"`
			Shared    string `json:"shared_body"`
			Drift     int    `json:"drift"`
		} `json:"items"`
		Render struct {
			Seq  int    `json:"seq"`
			Text string `json:"text"`
		} `json:"render"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &compResp); err != nil {
		t.Fatal(err)
	}
	if compResp.Render.Seq == 0 || !strings.HasPrefix(compResp.Render.Text, "<!-- composed by skills-mcp:") {
		t.Fatalf("composition render = %+v, want the current stored render", compResp.Render)
	}
	if len(compResp.Items) != 2 {
		t.Fatalf("composition items = %s", w.Body)
	}
	over := compResp.Items[0]
	if over.Kind != "override" || over.Segment != "shared-note" || over.ForkRev != 1 {
		t.Fatalf("override item = %+v", over)
	}
	if over.Title != "Shared note" || over.SharedRev != 1 || over.Shared != pad(320) {
		t.Fatalf("override lost the shared side: %+v", over)
	}
	if over.Drift != 0 {
		t.Fatalf("drift = %d, want 0 against the rev it forked from", over.Drift)
	}
	// Move the shared segment under the override: drift becomes 1 and the
	// shared body the UI diffs against is the new one.
	if w := call(srv, g, "PUT", "/api/segments/shared-note", map[string]any{"expected_rev": 1, "title": "Shared note", "body": pad(330)}); w.Code != 200 {
		t.Fatalf("edit segment = %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/compositions/felix/agents", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &compResp); err != nil {
		t.Fatal(err)
	}
	if compResp.Items[0].Drift != 1 || compResp.Items[0].Shared != pad(330) || compResp.Items[0].SharedRev != 2 {
		t.Fatalf("override after the shared side moved = %+v, want drift 1 and the new shared body", compResp.Items[0])
	}
	// The block item keeps its own fields and carries no shared side.
	blk := compResp.Items[1]
	if blk.Kind != "block" || blk.Title != "A" || blk.Shared != "" || blk.SharedRev != 0 {
		t.Fatalf("block item = %+v", blk)
	}
	// A composition that does not exist yet is a 404.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/compositions/nobody/agents", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown composition = %d %s", w.Code, w.Body)
	}
}

// TestInstructionConfigServesTheLimits is why the UI holds no numbers of its
// own: every D15 value comes from this one route.
func TestInstructionConfigServesTheLimits(t *testing.T) {
	g := adminGate()
	srv, _, _ := instructionAPI(t, g)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/config", nil))
	if w.Code != 200 {
		t.Fatalf("config = %d %s", w.Code, w.Body)
	}
	var cfg struct {
		Docs map[string]struct {
			Unit    string `json:"unit"`
			Max     int    `json:"max"`
			Warn    int    `json:"warn"`
			MinBody int    `json:"min_body"`
		} `json:"docs"`
		DocOrder       []string `json:"doc_order"`
		PersonaDocs    []string `json:"persona_docs"`
		BodyMax        int      `json:"body_max"`
		PersonaTotal   int      `json:"persona_total_max"`
		PageDefault    int      `json:"page_default"`
		SegmentPattern string   `json:"segment_id_pattern"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Docs) != 4 || len(cfg.DocOrder) != 4 || len(cfg.PersonaDocs) != 3 {
		t.Fatalf("config = %s", w.Body)
	}
	for _, doc := range instructions.Docs() {
		d := cfg.Docs[doc]
		if d.Max != instructions.Max(doc) || d.Warn != instructions.Warn(doc) ||
			d.MinBody != instructions.MinBody(doc) || d.Unit != instructions.Unit(doc) {
			t.Fatalf("doc %s = %+v, want the D15 numbers", doc, d)
		}
	}
	if cfg.BodyMax != instructions.BodyMax || cfg.PersonaTotal != instructions.PersonaTotalMax || cfg.PageDefault != 50 {
		t.Fatalf("config scalars = %+v", cfg)
	}
	if cfg.SegmentPattern == "" {
		t.Fatal("the UI needs the segment id pattern to validate before saving")
	}
}

// TestStatusCandidatesAndArchive checks the read routes the Agents screen and
// the Make-shared affordance use, the paging rule, and D21's archive answers.
func TestStatusCandidatesAndArchive(t *testing.T) {
	g := adminGate()
	srv, st, _ := instructionAPI(t, g)
	addAgent(t, st, "felix")
	addAgent(t, st, "oli")
	shared := pad(300)
	for _, a := range []string{"felix", "oli"} {
		if w := call(srv, g, "PUT", "/api/compositions/"+a+"/agents", map[string]any{
			"expected_comp_rev": 0, "note": "seed",
			"items": []any{blockItem(newBlockID(t), "Cite", shared)}}); w.Code != 200 {
			t.Fatalf("seed %s = %d %s", a, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/status", nil))
	if w.Code != 200 {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	var page store.Page[store.StatusRow]
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("status rows = %+v, want one per composition", page.Items)
	}
	for _, r := range page.Items {
		if r.Seq != 1 || r.Unit != "utf8_bytes" || r.Limit == 0 || r.Digest == "" {
			t.Fatalf("status row = %+v", r)
		}
	}
	// Paging: limit=1 walks both rows and the cursor ends empty.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/status?limit=1", nil))
	var p1 store.Page[store.StatusRow]
	if err := json.Unmarshal(w.Body.Bytes(), &p1); err != nil {
		t.Fatal(err)
	}
	if len(p1.Items) != 1 || p1.NextCursor == "" {
		t.Fatalf("page 1 = %+v", p1)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/status?limit=1&cursor="+p1.NextCursor, nil))
	var p2 store.Page[store.StatusRow]
	if err := json.Unmarshal(w.Body.Bytes(), &p2); err != nil {
		t.Fatal(err)
	}
	if len(p2.Items) != 1 || p2.NextCursor != "" || p2.Items[0].Agent == p1.Items[0].Agent {
		t.Fatalf("page 2 = %+v", p2)
	}
	// A bad limit or cursor is a 400, not a silent default.
	for _, q := range []string{"limit=0", "limit=abc", "cursor=-1", "cursor=zzz"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req("GET", "/api/instructions/status?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("?%s = %d %s, want 400", q, w.Code, w.Body)
		}
	}
	// Candidates: the two agents' identical block is suggested, with the block
	// id the UI needs to call block-to-segment.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("GET", "/api/instructions/candidates?doc=agents", nil))
	if w.Code != 200 {
		t.Fatalf("candidates = %d %s", w.Code, w.Body)
	}
	var cand store.Page[store.Candidate]
	if err := json.Unmarshal(w.Body.Bytes(), &cand); err != nil {
		t.Fatal(err)
	}
	if len(cand.Items) == 0 {
		t.Fatalf("candidates = %s, want the shared block", w.Body)
	}
	if cand.Items[0].Agents != 2 || len(cand.Items[0].Items) != 2 {
		t.Fatalf("candidate = %+v", cand.Items[0])
	}
	for _, it := range cand.Items[0].Items {
		if it.BlockID == "" || it.Agent == "" {
			t.Fatalf("candidate hit lacks the block to make shared: %+v", it)
		}
	}
	// Archive, then try to reference it: D21 answers segment_archived.
	if w := call(srv, g, "POST", "/api/segments", map[string]any{"id": "temp", "title": "Temp", "body": pad(300)}); w.Code != 200 {
		t.Fatalf("create segment = %d %s", w.Code, w.Body)
	}
	if w := call(srv, g, "POST", "/api/segments/temp/archive", map[string]any{"expected_rev": 1}); w.Code != 200 {
		t.Fatalf("archive = %d %s", w.Code, w.Body)
	}
	w = call(srv, g, "PUT", "/api/compositions/felix/agents", map[string]any{
		"expected_comp_rev": 1, "note": "use archived", "items": []any{segItem("temp")}})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "segment_archived") {
		t.Fatalf("reference an archived segment = %d %s, want 409 segment_archived", w.Code, w.Body)
	}
	if w := call(srv, g, "POST", "/api/segments/temp/unarchive", map[string]any{"expected_rev": 1}); w.Code != 200 {
		t.Fatalf("unarchive = %d %s", w.Code, w.Body)
	}
	// A segment still referenced by a composition cannot be archived, and the
	// code says referenced so the UI can name the compositions.
	if w := call(srv, g, "PUT", "/api/compositions/felix/agents", map[string]any{
		"expected_comp_rev": 1, "note": "use temp", "items": []any{segItem("temp")}}); w.Code != 200 {
		t.Fatalf("reference temp = %d %s", w.Code, w.Body)
	}
	w = call(srv, g, "POST", "/api/segments/temp/archive", map[string]any{"expected_rev": 1})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "referenced") {
		t.Fatalf("archive a referenced segment = %d %s, want 409 referenced", w.Code, w.Body)
	}
	// A stale expected_rev on a segment write is D18's conflict.
	if w := call(srv, g, "PUT", "/api/segments/temp", map[string]any{"expected_rev": 9, "title": "Temp", "body": pad(320)}); w.Code != http.StatusConflict {
		t.Fatalf("stale segment edit = %d %s, want 409", w.Code, w.Body)
	}
	// Discarding an override that is not there is a caller error.
	w = call(srv, g, "POST", "/api/compositions/felix/agents/discard-override", map[string]any{"expected_comp_rev": 2, "segment": "temp"})
	if w.Code == http.StatusInternalServerError {
		t.Fatalf("discard of a plain reference = 500 %s", w.Body)
	}
}

// TestSegmentDetailWireShape reads the segment detail route as raw JSON rather
// than into a Go struct. Every other test in this package addresses fields by
// Go name, so a type that reaches the browser without json tags passes all of
// them and still hands the UI PromotedFrom where it reads promoted_from. This
// is the check that catches it, on the route whose payload had that bug.
func TestSegmentDetailWireShape(t *testing.T) {
	srv, st, _ := instructionAPI(t, adminGate())
	c := ctx(t)
	// The composition rows have a foreign key on agents, so both agents have to
	// exist before anything can reference them.
	addAgent(t, st, "felix")
	addAgent(t, st, "oli")
	if _, err := st.CreateSegment(c, "wire-check", "Wire check", pad(300), "human:carlos"); err != nil {
		t.Fatal(err)
	}
	items := []instructions.Item{{Kind: instructions.KindSegment, Segment: "wire-check"}}
	if _, err := st.SaveComposition(c, "felix", "agents", 0, items, "human:carlos", instructions.AuthorHuman, "start"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveComposition(c, "oli", "agents", 0, items, "human:carlos", instructions.AuthorHuman, "start"); err != nil {
		t.Fatal(err)
	}
	// oli keeps an override, so the detail's overrides array has a row whose keys
	// get read. felix's override is the one promoted, which is what fills in
	// promoted_from on the new segment revision.
	forgeHead, _, _, err := st.CompositionWithItems(c, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EditSegmentOverride(c, "felix", "agents", forgeHead.CurrentRev, "wire-check", 1, "FELIX OWN "+pad(400), "agent:felix", instructions.AuthorAgent, "mine"); err != nil {
		t.Fatal(err)
	}
	oriHead, _, _, err := st.CompositionWithItems(c, "oli", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EditSegmentOverride(c, "oli", "agents", oriHead.CurrentRev, "wire-check", 1, "OLI OWN "+pad(400), "agent:oli", instructions.AuthorAgent, "theirs"); err != nil {
		t.Fatal(err)
	}
	forgeHead, _, _, err = st.CompositionWithItems(c, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PromoteSegment(c, "felix", "agents", forgeHead.CurrentRev, 1, "wire-check", "human:carlos"); err != nil {
		t.Fatal(err)
	}

	w := call(srv, adminGate(), "GET", "/api/segments/wire-check", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("segment detail = %d %s", w.Code, w.Body)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "title", "rev", "archived", "references",
		"override_count", "size", "body", "revisions", "overrides", "followers"} {
		if _, ok := top[k]; !ok {
			t.Errorf("segment detail is missing %q in %s", k, w.Body)
		}
	}
	noGoNames(t, "segment detail", top)
	var revs []map[string]json.RawMessage
	if err := json.Unmarshal(top["revisions"], &revs); err != nil {
		t.Fatalf("revisions in %s: %v", top["revisions"], err)
	}
	if len(revs) != 2 {
		t.Fatalf("revisions = %d, want 2 in %s", len(revs), top["revisions"])
	}
	for _, k := range []string{"segment_id", "rev", "body", "author", "promoted_from", "created_at"} {
		if _, ok := revs[0][k]; !ok {
			t.Errorf("segment revision is missing %q in %s", k, top["revisions"])
		}
	}
	noGoNames(t, "segment revision", revs[0])
	// The newest revision first, and it is the promote, so it names where the
	// body came from. Decoding it by key also proves the key spells right.
	var revRow struct {
		Rev          int    `json:"rev"`
		SegmentID    string `json:"segment_id"`
		PromotedFrom string `json:"promoted_from"`
	}
	var rawRevs []json.RawMessage
	if err := json.Unmarshal(top["revisions"], &rawRevs); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawRevs[0], &revRow); err != nil {
		t.Fatal(err)
	}
	if revRow.Rev != 2 || revRow.SegmentID != "wire-check" {
		t.Errorf("newest revision = %+v, want rev 2 of wire-check", revRow)
	}
	if !strings.Contains(revRow.PromotedFrom, "felix/agents@") {
		t.Errorf("promoted_from = %q, want the promoting composition", revRow.PromotedFrom)
	}
	var ovr []map[string]json.RawMessage
	if err := json.Unmarshal(top["overrides"], &ovr); err != nil {
		t.Fatalf("overrides in %s: %v", top["overrides"], err)
	}
	if len(ovr) != 1 {
		t.Fatalf("overrides = %d, want oli still holding one: %s", len(ovr), top["overrides"])
	}
	for _, k := range []string{"agent", "doc", "comp_rev", "fork_rev", "drift", "size", "body", "managed"} {
		if _, ok := ovr[0][k]; !ok {
			t.Errorf("override row is missing %q in %s", k, top["overrides"])
		}
	}
	noGoNames(t, "override row", ovr[0])
	var followers []map[string]json.RawMessage
	if err := json.Unmarshal(top["followers"], &followers); err != nil {
		t.Fatalf("followers in %s: %v", top["followers"], err)
	}
	if len(followers) != 1 {
		t.Fatalf("followers = %d, want felix only: %s", len(followers), top["followers"])
	}
	noGoNames(t, "follower row", followers[0])
}

// noGoNames fails on any key carrying a capital letter: that is an untagged
// Go field name reaching the browser, which the UI cannot read.
func noGoNames(t *testing.T, what string, obj map[string]json.RawMessage) {
	t.Helper()
	for k := range obj {
		for i := 0; i < len(k); i++ {
			if k[i] >= 'A' && k[i] <= 'Z' {
				t.Errorf("%s: key %q is a Go field name, not a wire key", what, k)
				break
			}
		}
	}
}

// TestRenderDiffWireShape reads GET .../diff as raw JSON. Its from_render and
// to_render are instructions.RenderRow, which had no json tags either: the
// route answered with AgentID and CompRev while docs/browser-api.md and the web
// client promised snake_case. The auth test above only proves the route answers.
func TestRenderDiffWireShape(t *testing.T) {
	srv, st, _ := instructionAPI(t, adminGate())
	c := ctx(t)
	addAgent(t, st, "felix")
	if _, err := st.SaveComposition(c, "felix", "agents", 0,
		[]instructions.Item{storeBlock("A", pad(300))}, "human:carlos", instructions.AuthorHuman, "first"); err != nil {
		t.Fatal(err)
	}
	head, _, _, err := st.CompositionWithItems(c, "felix", "agents", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveComposition(c, "felix", "agents", head.CurrentRev,
		[]instructions.Item{storeBlock("A", pad(300)), storeBlock("B", pad(300))}, "human:carlos", instructions.AuthorHuman, "second"); err != nil {
		t.Fatal(err)
	}
	w := call(srv, adminGate(), "GET", "/api/compositions/felix/agents/diff?from=1&to=2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("diff = %d %s", w.Code, w.Body)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"diff", "from_render", "to_render"} {
		if _, ok := top[k]; !ok {
			t.Errorf("diff response is missing %q in %s", k, w.Body)
		}
	}
	for _, k := range []string{"from_render", "to_render"} {
		var row map[string]json.RawMessage
		if err := json.Unmarshal(top[k], &row); err != nil {
			t.Fatalf("%s: %v in %s", k, err, top[k])
		}
		for _, key := range []string{"agent_id", "doc", "seq", "comp_rev", "cause", "cause_ref", "text", "digest", "size", "created_at"} {
			if _, ok := row[key]; !ok {
				t.Errorf("%s is missing %q in %s", k, key, top[k])
			}
		}
		noGoNames(t, k, row)
	}
	// The two sides are the two renders, in the order asked for.
	var from, to struct {
		Seq  int    `json:"seq"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(top["from_render"], &from); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(top["to_render"], &to); err != nil {
		t.Fatal(err)
	}
	if from.Seq != 1 || to.Seq != 2 {
		t.Errorf("from/to seq = %d/%d, want 1/2", from.Seq, to.Seq)
	}
	if from.Text == "" || to.Text == "" {
		t.Errorf("a diff side came back with no text; the caller shows either side whole")
	}
}
