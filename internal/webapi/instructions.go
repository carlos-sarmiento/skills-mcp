package webapi

import (
	"net/http"
	"strconv"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Composed agent instructions, browser side (D25). Every
// route in this file is human-only and limited to browser.instruction_admin_groups:
// an agent browser session is refused even on a GET, and a person in none of
// those groups is refused too. The proxy, group and CSRF checks in gate.go run
// before any of this.

// notifyChanged tells the delivery layer that these (agent, doc) pairs moved,
// so the agents' resource sets are rebuilt. It is the only place the browser
// API reaches delivery, and it never fails a request that already committed.
func (a *API) notifyChanged(changed []store.ChangedDoc) {
	if a.Notify == nil || len(changed) == 0 {
		return
	}
	seen := map[string]bool{}
	var agents []string
	for _, c := range changed {
		if !seen[c.AgentID] {
			seen[c.AgentID] = true
			agents = append(agents, c.AgentID)
		}
	}
	a.Notify(agents)
}

// instructionRoute registers one route behind the D25 allow list.
func (a *API) instructionRoute(mux *http.ServeMux, pattern string, fn func(w http.ResponseWriter, r *http.Request, by string)) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		hu := humanOf(r.Context())
		if !a.Gate.IsInstructionAdmin(hu) {
			// D25: an agent browser session and a person who is not an
			// instruction admin both get 403, on a GET as much as a write.
			// The message says what is required without confirming anything
			// about the object the path named.
			writeError(w, http.StatusForbidden, "instruction_admin_required",
				"Only a member of browser.instruction_admin_groups can read or edit composed instructions.")
			return
		}
		a.rememberName(r.Context(), hu)
		fn(w, r, hu.Principal())
	})
}

// pageQuery reads ?limit=&cursor= for a list.
func pageQuery(r *http.Request) (string, string) {
	q := r.URL.Query()
	return q.Get("limit"), q.Get("cursor")
}

type (
	segmentCreateBody struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	segmentUpdateBody struct {
		ExpectedRev int    `json:"expected_rev"`
		Title       string `json:"title"`
		Body        string `json:"body"`
	}
	segmentHeadBody struct {
		ExpectedRev int `json:"expected_rev"`
	}
	promoteBody struct {
		Agent              string `json:"agent"`
		Doc                string `json:"doc"`
		ExpectedCompRev    int    `json:"expected_comp_rev"`
		ExpectedSegmentRev int    `json:"expected_segment_rev"`
		Segment            string `json:"segment"`
	}
	previewBody struct {
		Agent string              `json:"agent"`
		Doc   string              `json:"doc"`
		Items []instructions.Item `json:"items"`
	}
	saveBody struct {
		ExpectedCompRev int                 `json:"expected_comp_rev"`
		Items           []instructions.Item `json:"items"`
		Note            string              `json:"note"`
	}
	importBody struct {
		Text string `json:"text"`
	}
	managedBody struct {
		Managed         bool `json:"managed"`
		ExpectedCompRev int  `json:"expected_comp_rev"`
	}
	blockToSegmentBody struct {
		ExpectedCompRev int    `json:"expected_comp_rev"`
		BlockID         string `json:"block_id"`
		SegmentID       string `json:"segment_id"`
		Title           string `json:"title"`
	}
	discardBody struct {
		ExpectedCompRev int    `json:"expected_comp_rev"`
		Segment         string `json:"segment"`
	}
	revertBody struct {
		ExpectedCompRev int    `json:"expected_comp_rev"`
		ToRev           int    `json:"to_rev"`
		Note            string `json:"note"`
	}
)

// changedDoc is store.ChangedDoc with the field names a browser expects. The
// store's own struct has no tags, and the wire shape belongs to this package,
// not to the storage layer.
type changedDoc struct {
	Agent string `json:"agent"`
	Doc   string `json:"doc"`
	Seq   int    `json:"seq"`
	Size  int    `json:"size"`
}

// mutation is the answer every committed instruction change returns: what the
// heads are now and which render is current.
type mutation struct {
	CompRev     int                           `json:"comp_rev"`
	SegmentRev  int                           `json:"segment_rev,omitempty"`
	Render      int                           `json:"render"`
	Size        int                           `json:"size"`
	Digest      string                        `json:"digest"`
	RenderAdded bool                          `json:"render_added"`
	Changed     []changedDoc                  `json:"changed"`
	Violations  []instructions.LimitViolation `json:"violations,omitempty"`
}

func mutationOf(res store.MutationResult) mutation {
	m := mutation{CompRev: res.CompRev, SegmentRev: res.SegmentRev, Render: res.Render, Size: res.Size,
		Digest: res.Digest, RenderAdded: res.RenderAdded, Violations: res.Violations}
	for _, c := range res.Changed {
		m.Changed = append(m.Changed, changedDoc{Agent: c.AgentID, Doc: c.Doc, Seq: c.Seq, Size: c.Size})
	}
	if m.Changed == nil {
		m.Changed = []changedDoc{}
	}
	return m
}

// badAgentDoc answers a caller who named an agent or doc that cannot exist.
func badAgentDoc(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, "invalid", "Unknown agent or doc.")
}

// agentDoc validates the {agent}/{doc} path pair.
func agentDoc(r *http.Request) (string, string, bool) {
	agent, doc := r.PathValue("agent"), r.PathValue("doc")
	if !instructions.AgentRE.MatchString(agent) || !instructions.IsDoc(doc) {
		return "", "", false
	}
	return agent, doc, true
}

// registerInstructionRoutes adds every the design route to mux.
func (a *API) registerInstructionRoutes(mux *http.ServeMux) {
	// Limits. The UI reads them only from here, so the two sides can never
	// disagree about a number.
	a.instructionRoute(mux, "GET /api/instructions/config", func(w http.ResponseWriter, _ *http.Request, _ string) {
		docs := map[string]any{}
		for _, d := range instructions.Docs() {
			docs[d] = map[string]any{"unit": instructions.Unit(d), "max": instructions.Max(d),
				"warn": instructions.Warn(d), "min_body": instructions.MinBody(d)}
		}
		writeJSON(w, map[string]any{
			"docs":               docs,
			"doc_order":          instructions.Docs(),
			"persona_docs":       instructions.PersonaDocs(),
			"body_max":           instructions.BodyMax,
			"persona_total_max":  instructions.PersonaTotalMax,
			"note_max":           200,
			"title_max":          80,
			"page_default":       50,
			"segment_id_pattern": instructions.SegmentIDRE.String(),
		})
	})

	// Segments.
	a.instructionRoute(mux, "GET /api/segments", func(w http.ResponseWriter, r *http.Request, _ string) {
		limit, cursor := pageQuery(r)
		page, err := a.Admin.Store.Segments(r.Context(), limit, cursor)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, page)
	})
	a.instructionRoute(mux, "POST /api/segments", func(w http.ResponseWriter, r *http.Request, by string) {
		var in segmentCreateBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.CreateSegment(r.Context(), in.ID, in.Title, in.Body, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "GET /api/segments/{id}", func(w http.ResponseWriter, r *http.Request, _ string) {
		d, err := a.Admin.Store.Segment(r.Context(), r.PathValue("id"))
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, d)
	})
	a.instructionRoute(mux, "GET /api/segments/{id}/revisions/{rev}", func(w http.ResponseWriter, r *http.Request, _ string) {
		rev, err := strconv.Atoi(r.PathValue("rev"))
		if err != nil || rev < 1 {
			writeError(w, http.StatusBadRequest, "invalid", "rev must be a positive integer.")
			return
		}
		sr, err := a.Admin.Store.SegmentBody(r.Context(), r.PathValue("id"), rev)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, sr)
	})
	a.instructionRoute(mux, "PUT /api/segments/{id}", func(w http.ResponseWriter, r *http.Request, by string) {
		var in segmentUpdateBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		// D16: every follower is re-rendered inside the same transaction, and
		// one oversized follower rejects the whole write with 422 and lists
		// every offending render.
		res, err := a.Admin.Store.UpdateSegment(r.Context(), r.PathValue("id"), in.ExpectedRev, in.Title, in.Body, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/segments/{id}/archive", func(w http.ResponseWriter, r *http.Request, by string) {
		var in segmentHeadBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.ArchiveSegment(r.Context(), r.PathValue("id"), in.ExpectedRev, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/segments/{id}/unarchive", func(w http.ResponseWriter, r *http.Request, by string) {
		var in segmentHeadBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.UnarchiveSegment(r.Context(), r.PathValue("id"), in.ExpectedRev, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/segments/{id}/promote", func(w http.ResponseWriter, r *http.Request, by string) {
		var in promoteBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if !instructions.AgentRE.MatchString(in.Agent) || !instructions.IsDoc(in.Doc) {
			badAgentDoc(w)
			return
		}
		// D20: both heads are required, a mismatch is 409 and changes
		// nothing, and every other plain follower is re-rendered here.
		res, err := a.Admin.Store.PromoteSegment(r.Context(), in.Agent, in.Doc, in.ExpectedCompRev, in.ExpectedSegmentRev, in.Segment, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})

	// Preview: the same render path as a save, with no write, D15 checked.
	a.instructionRoute(mux, "POST /api/instructions/preview", func(w http.ResponseWriter, r *http.Request, _ string) {
		var in previewBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if !instructions.AgentRE.MatchString(in.Agent) || !instructions.IsDoc(in.Doc) {
			badAgentDoc(w)
			return
		}
		out, err := a.Admin.Store.Preview(r.Context(), in.Agent, in.Doc, in.Items)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, out)
	})

	// Compositions.
	a.instructionRoute(mux, "GET /api/compositions/{agent}/{doc}", func(w http.ResponseWriter, r *http.Request, _ string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		comp, items, row, err := a.Admin.Store.CompositionWithItems(r.Context(), agent, doc, 0)
		if err != nil {
			a.fail(w, err)
			return
		}
		seq, at, err := a.Admin.Store.LastRead(r.Context(), agent, doc)
		if err != nil {
			a.fail(w, err)
			return
		}
		// Each item carries the shared title, body and rev it points at, so the
		// UI can show drift and a side-by-side diff without one request per
		// item. The shared body is the segment's current revision, which is
		// what makes an override's drift visible (D19).
		//
		// The fields are listed out rather than embedding instructions.Item:
		// Item has its own MarshalJSON, and a promoted method would answer for
		// the whole struct and quietly drop everything added here.
		type enriched struct {
			Kind      string `json:"kind"`
			Segment   string `json:"segment,omitempty"`
			ForkRev   int    `json:"fork_rev,omitempty"`
			Body      string `json:"body,omitempty"`
			ID        string `json:"id,omitempty"`
			Title     string `json:"title,omitempty"`
			SharedRev int    `json:"shared_rev,omitempty"`
			Shared    string `json:"shared_body,omitempty"`
			Drift     int    `json:"drift,omitempty"`
		}
		out := make([]enriched, 0, len(items))
		for _, it := range items {
			e := enriched{Kind: it.Kind, Segment: it.Segment, ForkRev: it.ForkRev,
				Body: it.Body, ID: it.ID, Title: it.Title}
			if it.Kind == instructions.KindSegment || it.Kind == instructions.KindOverride {
				if d, err := a.Admin.Store.Segment(r.Context(), it.Segment); err == nil {
					e.Title, e.SharedRev, e.Shared = d.Title, d.Rev, d.Body
					if it.Kind == instructions.KindOverride {
						e.Drift = d.Rev - it.ForkRev
					}
				}
			}
			out = append(out, e)
		}
		writeJSON(w, map[string]any{
			"agent": agent, "doc": doc, "managed": comp.Managed, "comp_rev": comp.CurrentRev,
			"items": out, "unit": instructions.Unit(doc), "limit": instructions.Max(doc), "warn": instructions.Warn(doc),
			"render":        map[string]any{"seq": row.Seq, "text": row.Text, "size": row.Size, "digest": row.Digest, "cause": row.Cause, "cause_ref": row.CauseRef, "comp_rev": row.CompRev},
			"last_read_seq": seq, "last_read_at": at,
		})
	})
	a.instructionRoute(mux, "PUT /api/compositions/{agent}/{doc}", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		var in saveBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		// A human save through the browser needs a note (the
		// Save bar has a required note). The store only insists on one from an
		// agent, because a revert and a promote write their own; here the reason
		// is the whole point of the click, so an empty one is a caller error.
		if err := instructions.ValidateNote(in.Note, true); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.SaveComposition(r.Context(), agent, doc, in.ExpectedCompRev, in.Items, by, instructions.AuthorHuman, in.Note)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/compositions/{agent}/{doc}/import", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		var in importBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		// Only while there is no composition (D24), and the header must
		// match. A browser import is created reviewed: the owner pasted it.
		res, err := a.Admin.Store.ImportComposition(r.Context(), agent, doc, in.Text, by, false)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/compositions/{agent}/{doc}/managed", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		var in managedBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		// D24: managed=true needs a render that passes every limit, which the
		// store checks and answers with 409 empty_composition or 422 limit.
		res, err := a.Admin.Store.SetManaged(r.Context(), agent, doc, in.Managed, in.ExpectedCompRev, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		// Managed decides whether the agent is served the render at all, so
		// the agent's resource set moves either way.
		a.notifyChanged([]store.ChangedDoc{{AgentID: agent, Doc: doc, Seq: res.Render, Size: res.Size}})
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/compositions/{agent}/{doc}/block-to-segment", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		var in blockToSegmentBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.BlockToSegment(r.Context(), agent, doc, in.ExpectedCompRev, in.BlockID, in.SegmentID, in.Title, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/compositions/{agent}/{doc}/discard-override", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		var in discardBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.DiscardOverride(r.Context(), agent, doc, in.ExpectedCompRev, in.Segment, by, instructions.AuthorHuman, "")
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "POST /api/compositions/{agent}/{doc}/revert", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		var in revertBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		res, err := a.Admin.Store.RevertComposition(r.Context(), agent, doc, in.ExpectedCompRev, in.ToRev, in.Note, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.notifyChanged(res.Changed)
		writeJSON(w, mutationOf(res))
	})
	a.instructionRoute(mux, "GET /api/compositions/{agent}/{doc}/revisions", func(w http.ResponseWriter, r *http.Request, _ string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		limit, cursor := pageQuery(r)
		page, err := a.Admin.Store.CompositionRevisions(r.Context(), agent, doc, limit, cursor)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, page)
	})
	a.instructionRoute(mux, "GET /api/compositions/{agent}/{doc}/renders", func(w http.ResponseWriter, r *http.Request, _ string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		limit, cursor := pageQuery(r)
		page, err := a.Admin.Store.CompositionRenders(r.Context(), agent, doc, limit, cursor)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, page)
	})
	a.instructionRoute(mux, "GET /api/compositions/{agent}/{doc}/diff", func(w http.ResponseWriter, r *http.Request, _ string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		q := r.URL.Query()
		from, err1 := strconv.Atoi(q.Get("from"))
		to, err2 := strconv.Atoi(q.Get("to"))
		if err1 != nil || err2 != nil || from < 1 || to < 1 {
			writeError(w, http.StatusBadRequest, "invalid", "from and to must both be render numbers.")
			return
		}
		// D10: a diff always compares stored renders, never a re-render.
		d, aRow, bRow, err := a.Admin.Store.RenderDiff(r.Context(), agent, doc, from, to)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"diff": d, "from_render": aRow, "to_render": bRow})
	})
	a.instructionRoute(mux, "POST /api/compositions/{agent}/{doc}/revisions/{rev}/review", func(w http.ResponseWriter, r *http.Request, by string) {
		agent, doc, ok := agentDoc(r)
		if !ok {
			badAgentDoc(w)
			return
		}
		rev, err := strconv.Atoi(r.PathValue("rev"))
		if err != nil || rev < 1 {
			writeError(w, http.StatusBadRequest, "invalid", "rev must be a positive integer.")
			return
		}
		// Keep in the Review queue. Idempotent, so a double click or a
		// second tab cannot fail on an already-reviewed revision.
		if err := a.Admin.Store.MarkReviewed(r.Context(), agent, doc, rev, by); err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"agent": agent, "doc": doc, "rev": rev, "reviewed": true})
	})

	// Review queue, delivery status, and block-to-segment candidates.
	a.instructionRoute(mux, "GET /api/instructions/review", func(w http.ResponseWriter, r *http.Request, _ string) {
		limit, cursor := pageQuery(r)
		page, err := a.Admin.Store.ReviewQueue(r.Context(), limit, cursor)
		if err != nil {
			a.fail(w, err)
			return
		}
		count, err := a.Admin.Store.ReviewCount(r.Context())
		if err != nil {
			a.fail(w, err)
			return
		}
		// count is the tab badge (D5): the whole queue, not this page.
		writeJSON(w, map[string]any{"revisions": page.Items, "next_cursor": page.NextCursor, "count": count})
	})
	a.instructionRoute(mux, "GET /api/instructions/status", func(w http.ResponseWriter, r *http.Request, _ string) {
		limit, cursor := pageQuery(r)
		page, err := a.Admin.Store.InstructionStatus(r.Context(), limit, cursor)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, page)
	})
	a.instructionRoute(mux, "GET /api/instructions/candidates", func(w http.ResponseWriter, r *http.Request, _ string) {
		doc := r.URL.Query().Get("doc")
		if doc == "" {
			doc = instructions.DocAgents
		}
		if !instructions.IsDoc(doc) {
			badAgentDoc(w)
			return
		}
		limit, cursor := pageQuery(r)
		page, err := a.Admin.Store.Candidates(r.Context(), doc, limit, cursor)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, page)
	})
}
