package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Agent tools on /mcp: find skills you are not assigned,
// try one under a per-skill session grant, and keep it under another per-skill
// grant. The three instruction tools let an agent read and
// edit its own composed AGENTS.md, SOUL.md, IDENTITY.md and USER.md. The
// target is always the verified principal of the request, never an argument.
const (
	ToolSearch = "search_skills"
	ToolRead   = "read_skill"
	ToolAssign = "assign_skill"
	// The instruction tools.
	ToolGetInstructions    = "get_agent_instructions"
	ToolUpdateInstructions = "update_agent_instructions"
	ToolImportInstructions = "import_agent_instructions"
	// ToolShareInstruction adds or edits a rule in every agent's AGENTS.md
	//. It is the one instruction tool that reaches past
	// the caller, so it needs CapShare.
	ToolShareInstruction = "share_instruction"
	// Nebartva capabilities of read_skill and assign_skill (auth package).
	CapRead   = "skills-mcp.skill.read"
	CapAssign = "skills-mcp.skill.assign"
	// CapShare is share_instruction's capability (auth.CapShareInstructions).
	CapShare = "skills-mcp.instructions.share"
)

// HasGrant reports whether the request's verified Nebartva grant is of type
// capType for this service; auth.HasGrant in production.
type HasGrant func(r *http.Request, capType string) bool

// ProfileDenied is D6: a profile identity ("<agent>@<profile>") has no
// compositions of its own, so it gets no instruction resources and no
// instruction tool.
const ProfileDenied = "instructions are not available on a profile route: they belong to the root agent, edit them there"

// GrantedSkill returns the skill the request's verified Nebartva grant of
// type capType covers ("" when none); auth.GrantedSkill in production.
type GrantedSkill func(r *http.Request, capType string) string

type searchIn struct {
	Query string `json:"query" jsonschema:"words to find anywhere in a skill's files, for example: postgres backup restore"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum results, 1-25, default 25"`
}

type searchOut struct {
	Skills []engine.Hit `json:"skills"`
	Note   string       `json:"note"`
}

type readIn struct {
	Skill string `json:"skill" jsonschema:"skill key <source>/<name> from search_skills"`
	Path  string `json:"path,omitempty" jsonschema:"file inside the skill; default SKILL.md"`
}

type assignIn struct {
	Skill string `json:"skill" jsonschema:"skill key <source>/<name>"`
}

type assignOut struct {
	Skill   string `json:"skill"`
	Message string `json:"message"`
}

// getIn is get_agent_instructions' argument list. It has no agent field on
// purpose: strictArgs rejects unknown arguments, so a caller can never name a
// target agent and the tools can only ever act on the verified principal.
type getIn struct {
	Doc string `json:"doc" jsonschema:"which document: agents, soul, identity or user"`
}

// getOut is get_agent_instructions' result.
type getOut struct {
	Doc     string     `json:"doc"`
	Managed bool       `json:"managed"`
	CompRev int        `json:"comp_rev"`
	Render  int        `json:"render"`
	Size    int        `json:"size"`
	Limit   int        `json:"limit"`
	Items   []itemView `json:"items"`
}

// itemView is one item as an agent is shown it. instructions.Item marshals to
// its stored shape, where a plain reference carries nothing but its kind and
// segment id, which is right for storage and renders but would hide exactly
// what an agent needs to act: the shared text behind a reference, the revision
// edit_segment must be given, and the ref that move_item and edit_block use.
type itemView struct {
	Ref   string `json:"ref"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	// SharedRev is the segment's current revision, the value edit_segment must
	// send to fork from it. ForkRev is an override's own fork point (D19).
	SharedRev int `json:"shared_rev,omitempty"`
	ForkRev   int `json:"fork_rev,omitempty"`
}

type updateIn struct {
	Doc     string            `json:"doc" jsonschema:"which document: agents, soul, identity or user"`
	CompRev int               `json:"comp_rev" jsonschema:"the comp_rev get_agent_instructions returned; a stale value writes nothing and returns conflict"`
	Ops     []instructions.Op `json:"ops" jsonschema:"operations applied in order, all or nothing"`
	Note    string            `json:"note" jsonschema:"why you are making this change, 1 to 200 characters; required"`
}

type updateOut struct {
	CompRev int `json:"comp_rev"`
	Render  int `json:"render"`
	Size    int `json:"size"`
}

type importIn struct {
	Doc  string `json:"doc" jsonschema:"which document: agents, soul, identity or user"`
	Text string `json:"text" jsonschema:"the full current text of your file, split into blocks on its ## headings"`
}

type shareIn struct {
	Segment   string `json:"segment" jsonschema:"id of the shared rule, for example staging-not-public: lowercase letters, digits and hyphens, 2 to 48 characters"`
	Title     string `json:"title" jsonschema:"short title, 1 to 80 characters"`
	Body      string `json:"body" jsonschema:"the rule's full Markdown text, usually starting with a ## heading"`
	SharedRev int    `json:"shared_rev" jsonschema:"0 to create a new rule; to edit an existing rule, its current revision (shared_rev from get_agent_instructions)"`
	Note      string `json:"note" jsonschema:"why every agent needs this rule, 1 to 200 characters; required"`
}

type shareOut struct {
	Segment string   `json:"segment"`
	Rev     int      `json:"rev"`
	Created bool     `json:"created"`
	AddedTo []string `json:"added_to"`
	Changed []string `json:"changed"`
	Message string   `json:"message"`
}

type importOut struct {
	Doc     string `json:"doc"`
	CompRev int    `json:"comp_rev"`
	Render  int    `json:"render"`
	Size    int    `json:"size"`
	Managed bool   `json:"managed"`
	Message string `json:"message"`
}

const searchDesc = "Search every skill the owner can give you, including skills you are not assigned, by words anywhere in their files. Results show only each skill's name, description and tags, and whether you already have it. To try a skill you do not have, call read_skill. To keep it, call assign_skill."

const readDesc = "Read a file of a skill you are not assigned, to try it for this session. It needs a Nebartva grant for that one skill: type skills-mcp.skill.read, service skills-mcp, payload {\"resource\":\"skills-mcp\",\"skill\":\"<key>\"}, session scope. Request it for 86400 seconds (24 hours) unless you need longer; up to 7 days. Without it the call fails and names the exact grant to request. Returns SKILL.md by default plus the list of the skill's files. Skills you are assigned are already in your skills; you do not need this for them."

const assignDesc = "Keep a skill: assign it to yourself permanently, usually after trying it with read_skill. It needs a Nebartva grant for that one skill: type skills-mcp.skill.assign, service skills-mcp, payload {\"resource\":\"skills-mcp\",\"skill\":\"<key>\"}, session scope, 3600 seconds; say in the request why you want to keep it. Without it the call fails and names the exact grant. The skill then arrives in your skills in every session (of the profile this session uses, if any)."

const getInstrDesc = "Read your own composed instruction document: AGENTS.md, SOUL.md, IDENTITY.md or USER.md, as your agent id. It returns the item list (shared segments, your overrides of them, and your own blocks) plus the current render seq, its size and the limit it must stay under. The file in your container is built by your client from these items: never edit that file, edit the items with update_agent_instructions."

const updateInstrDesc = "Edit your own composed instruction document with operations applied in order, all or nothing: add_block{title,body,after}, edit_block{id,title?,body?}, remove_block{id}, move_item{ref,after}, edit_segment{segment,shared_rev,body} and restore_segment{segment}. A ref is \"block:<uuid>\" or \"segment:<id>\"; after names the item to insert after, or is omitted for the top. Send the comp_rev get_agent_instructions returned; if it is stale nothing is written and you get conflict with the current rev. note (why you changed it) is required. edit_segment on a shared segment forks it as your override and needs the shared_rev you read; restore_segment drops your override. You cannot add or remove a shared segment reference, and a cut of more than half the document needs the owner. Size limits apply."

const importInstrDesc = "Bring your current instruction file into skills-mcp, once, for a document you have no composition for yet: the text is split into blocks on its ## headings and stored unreviewed. It fails if a composition already exists, so it can never overwrite curated content. The owner then turns on delivery for it. After that, use update_agent_instructions."

const shareDesc = "Add a rule to every agent's AGENTS.md, or edit one you or another agent added this way. It needs the Nebartva grant skills-mcp.instructions.share: service skills-mcp, payload {\"resource\":\"skills-mcp\"}, session scope, 3600 seconds unless you need longer (at most 24 hours); say in the request which rule and why. Without it the call fails and names the grant. With shared_rev 0 it creates the rule as a shared segment and appends it to every agent's AGENTS.md composition, and agents added later get it too. With shared_rev set to the rule's current revision it replaces the rule's text everywhere it is used. note is required. The change applies at once and appears in the operator's Review queue. Use it only for rules every agent needs; use update_agent_instructions for your own."

// registerTools lists the agent tools on a per-agent server. Calls are
// answered by toolCall before the SDK, where the verified grant of the
// HTTP request is available.
func registerTools(srv *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	f := false
	mcp.AddTool(srv, &mcp.Tool{Name: ToolSearch, Description: searchDesc, Annotations: ro}, notReached[searchIn, searchOut])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolRead, Description: readDesc, Annotations: ro}, notReached[readIn, engine.SkillFile])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolAssign, Description: assignDesc, Annotations: &mcp.ToolAnnotations{DestructiveHint: &f}}, notReached[assignIn, assignOut])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolGetInstructions, Description: getInstrDesc, Annotations: ro}, notReached[getIn, getOut])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolUpdateInstructions, Description: updateInstrDesc, Annotations: &mcp.ToolAnnotations{DestructiveHint: &f}, InputSchema: updateSchema()}, notReached[updateIn, updateOut])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolImportInstructions, Description: importInstrDesc, Annotations: &mcp.ToolAnnotations{DestructiveHint: &f}}, notReached[importIn, importOut])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolShareInstruction, Description: shareDesc, Annotations: &mcp.ToolAnnotations{DestructiveHint: &f}}, notReached[shareIn, shareOut])
}

func notReached[In, Out any](context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error) {
	var out Out
	return nil, out, errors.New("internal error: tool call bypassed skills-mcp")
}

// toolCall answers tools/call for the agent tools; ok is false for any
// other tool.
func (d *Delivery) toolCall(r *http.Request, agent, name string, args json.RawMessage) (result any, ok bool) {
	ctx := r.Context()
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	switch name {
	case ToolSearch:
		var in searchIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		hits, err := d.Engine.Search(ctx, agent, in.Query, in.Limit)
		if err != nil {
			return toolError(d.message(err, "")), true
		}
		if hits == nil {
			hits = []engine.Hit{}
		}
		return toolResult(searchOut{Skills: hits, Note: "Only descriptions are shown. read_skill and assign_skill each need a session grant for that one skill."}), true
	case ToolRead:
		var in readIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		if in.Skill == "" || d.Granted == nil || d.Granted(r, CapRead) != in.Skill {
			return toolError("this call carries no grant for " + in.Skill), true
		}
		f, err := d.Engine.ReadServed(ctx, in.Skill, in.Path)
		if err != nil {
			return toolError(d.message(err, in.Skill)), true
		}
		d.Engine.Store.Audit(ctx, "agent:"+agent, "read skill", map[string]any{"skill": in.Skill, "path": f.Path})
		return toolResult(f), true
	case ToolAssign:
		var in assignIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		if in.Skill == "" || d.Granted == nil || d.Granted(r, CapAssign) != in.Skill {
			return toolError("this call carries no grant to assign " + in.Skill), true
		}
		if err := d.Engine.SelfAssign(ctx, agent, in.Skill); err != nil {
			return toolError(d.message(err, in.Skill)), true
		}
		return toolResult(assignOut{Skill: in.Skill, Message: in.Skill + " is assigned to " + agent + ". It arrives in your skills automatically."}), true
	case ToolGetInstructions:
		var in getIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		if err := instructionAccess(agent, in.Doc); err != nil {
			return toolError(err.Error()), true
		}
		out, err := d.getInstructions(ctx, agent, in.Doc)
		if err != nil {
			return toolError(d.instructionMessage(err)), true
		}
		return toolResult(out), true
	case ToolUpdateInstructions:
		var in updateIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		if err := instructionAccess(agent, in.Doc); err != nil {
			return toolError(err.Error()), true
		}
		res, err := d.Engine.Store.ApplyAgentOps(ctx, agent, in.Doc, in.CompRev, in.Ops, "agent:"+agent, in.Note)
		if err != nil {
			return toolError(d.instructionMessage(err)), true
		}
		// The acting agent is always notified: its composition may have come
		// into being here, which no Changed entry would otherwise report.
		d.NotifyInstructions(append([]string{agent}, changedAgents(res)...)...)
		return toolResult(updateOut{CompRev: res.CompRev, Render: res.Render, Size: res.Size}), true
	case ToolImportInstructions:
		var in importIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		if err := instructionAccess(agent, in.Doc); err != nil {
			return toolError(err.Error()), true
		}
		res, err := d.Engine.Store.ImportComposition(ctx, agent, in.Doc, in.Text, "agent:"+agent, true)
		if err != nil {
			return toolError(d.instructionMessage(err)), true
		}
		d.NotifyInstructions(append([]string{agent}, changedAgents(res)...)...)
		return toolResult(importOut{Doc: in.Doc, CompRev: res.CompRev, Render: res.Render, Size: res.Size,
			Message: in.Doc + " is imported. The owner turns on delivery for it at https://skills.example.com after he reviews it."}), true
	case ToolShareInstruction:
		var in shareIn
		if err := strictArgs(args, &in); err != nil {
			return toolError(err.Error()), true
		}
		if IsProfile(agent) {
			return toolError(ProfileDenied), true
		}
		if d.HasGrant == nil || !d.HasGrant(r, CapShare) {
			return toolError("this call carries no grant to share instructions: request " + CapShare + " for service skills-mcp with payload {\"resource\":\"skills-mcp\"}, session scope"), true
		}
		res, err := d.Engine.Store.ShareSegment(ctx, in.Segment, in.Title, in.Body, in.SharedRev, "agent:"+agent, in.Note)
		if err != nil {
			return toolError(d.instructionMessage(err)), true
		}
		d.NotifyInstructions(changedAgents(res.MutationResult)...)
		out := shareOut{Segment: in.Segment, Rev: res.SegmentRev, Created: res.Created, AddedTo: res.AddedTo, Changed: changedAgents(res.MutationResult)}
		if out.AddedTo == nil {
			out.AddedTo = []string{}
		}
		if out.Changed == nil {
			out.Changed = []string{}
		}
		if res.Created {
			out.Message = instructions.SegmentRef(in.Segment) + " is shared: it was added to the AGENTS.md of every agent listed in added_to, and every agent added later gets it. Agents whose AGENTS.md delivery is on receive it now."
		} else {
			out.Message = instructions.SegmentRef(in.Segment) + " is now revision " + fmt.Sprint(res.SegmentRev) + " everywhere it is used, except where an agent holds its own override."
		}
		return toolResult(out), true
	}
	return nil, false
}

// instructionAccess rejects the two things every instruction tool must refuse
// before it touches the database: a profile identity (D6) and a doc that is
// not one of the four.
func instructionAccess(agent, doc string) error {
	if IsProfile(agent) {
		return errors.New(ProfileDenied)
	}
	if !instructions.IsDoc(doc) {
		return fmt.Errorf("%w: doc must be one of %v", instructions.ErrInvalid, instructions.Docs())
	}
	return nil
}

// getInstructions answers get_agent_instructions. size is in the doc's own
// unit (D15): UTF-8 bytes for AGENTS.md, UTF-16 code units for a persona doc,
// which is what the agent must compare against limit.
func (d *Delivery) getInstructions(ctx context.Context, agent, doc string) (getOut, error) {
	comp, items, row, err := d.Engine.Store.CompositionWithItems(ctx, agent, doc, 0)
	if err != nil {
		return getOut{}, err
	}
	out := getOut{Doc: doc, Managed: comp.Managed, CompRev: comp.CurrentRev, Render: row.Seq, Size: row.Size,
		Limit: instructions.Max(doc)}
	// The heads of every referenced segment come from one query, so a
	// composition with many references does not read the database once per item.
	var want []string
	for _, it := range items {
		if it.Kind == instructions.KindSegment || it.Kind == instructions.KindOverride {
			want = append(want, it.Segment)
		}
	}
	heads, err := d.Engine.Store.SegmentHeads(ctx, want)
	if err != nil {
		return getOut{}, err
	}
	// A segment reference and an override carry the shared title, and a plain
	// reference carries the shared body too, so the agent can read what it
	// forks from and see how far its own fork has drifted (D19). A block comes
	// back exactly as stored. Every item carries the ref an op addresses it by.
	for _, it := range items {
		v := itemView{Kind: it.Kind}
		if it.Kind == instructions.KindBlock {
			v.Ref, v.Title, v.Body = "block:"+it.ID, it.Title, it.Body
			out.Items = append(out.Items, v)
			continue
		}
		v.Ref, v.ForkRev = instructions.SegmentRef(it.Segment), it.ForkRev
		if it.Kind == instructions.KindOverride {
			v.Body = it.Body
		}
		if seg, ok := heads[it.Segment]; ok {
			v.Title, v.SharedRev = seg.Title, seg.Rev
			if it.Kind == instructions.KindSegment {
				v.Body = seg.Body
			}
		}
		out.Items = append(out.Items, v)
	}
	if out.Items == nil {
		out.Items = []itemView{}
	}
	return out, nil
}

// changedAgents is the agent list a mutation's Changed set implies.
func changedAgents(res store.MutationResult) []string {
	if len(res.Changed) == 0 {
		return nil
	}
	out := make([]string, 0, len(res.Changed))
	for _, c := range res.Changed {
		out = append(out, c.AgentID)
	}
	return out
}

// instructionMessage turns a store error into what the agent is told. The
// classification is the one the browser API uses too, so an
// agent and the owner see the same reason for the same refusal.
func (d *Delivery) instructionMessage(err error) string {
	switch {
	case errors.Is(err, instructions.ErrConflict),
		errors.Is(err, instructions.ErrLimit),
		errors.Is(err, instructions.ErrShrink),
		errors.Is(err, instructions.ErrArchived),
		errors.Is(err, instructions.ErrNotFound),
		errors.Is(err, instructions.ErrInvalid),
		errors.Is(err, instructions.ErrEmptyComposition):
		return err.Error()
	default:
		d.Log.Error("instruction tool", "err", err)
		return "internal error"
	}
}

func (d *Delivery) message(err error, skill string) string {
	switch {
	case errors.Is(err, store.ErrNotFound):
		if skill == "" {
			return "not found"
		}
		return "no skill or file " + skill + " that can be given to agents now (it may not exist, or its source is flagged or not scanned yet)"
	case errors.Is(err, engine.ErrInvalid):
		return err.Error()
	default:
		d.Log.Error("agent tool", "err", err)
		return "internal error"
	}
}

func strictArgs(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytesReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %v", err)
	}
	return nil
}

func toolResult(v any) map[string]any {
	b, _ := json.Marshal(v)
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}, "structuredContent": v}
}

func toolError(msg string) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": msg}}, "isError": true}
}

// updateSchema is update_agent_instructions' advertised input schema. It is
// written out rather than reflected because an op item is decoded by
// instructions.Op's own UnmarshalJSON: one "op" discriminator plus exactly the
// fields that op takes. The schema keeps the shape the agent must send; the
// decoder is what rejects a field an op does not take.
func updateSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"doc":      map[string]any{"type": "string", "enum": instructions.Docs()},
			"comp_rev": map[string]any{"type": "integer", "minimum": 1},
			"note":     map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
			"ops": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items":    map[string]any{"type": "object"},
			},
		},
		"required":             []string{"doc", "comp_rev", "ops", "note"},
		"additionalProperties": false,
	}
}
