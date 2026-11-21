package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Agent tools on /mcp: find skills you are not
// assigned, try one under a per-skill session grant, and keep it under
// another per-skill grant.
const (
	ToolSearch = "search_skills"
	ToolRead   = "read_skill"
	ToolAssign = "assign_skill"
	// Nebartva capabilities of read_skill and assign_skill (auth package).
	CapRead   = "skills-mcp.skill.read"
	CapAssign = "skills-mcp.skill.assign"
)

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

const searchDesc = "Search every skill the owner can give you, including skills you are not assigned, by words anywhere in their files. Results show only each skill's name, description and tags, and whether you already have it. To try a skill you do not have, call read_skill. To keep it, call assign_skill."

const readDesc = "Read a file of a skill you are not assigned, to try it for this session. It needs a Nebartva grant for that one skill: type skills-mcp.skill.read, service skills-mcp, payload {\"resource\":\"skills-mcp\",\"skill\":\"<key>\"}, session scope. Request it for 86400 seconds (24 hours) unless you need longer; up to 7 days. Without it the call fails and names the exact grant to request. Returns SKILL.md by default plus the list of the skill's files. Skills you are assigned are already in your skills; you do not need this for them."

const assignDesc = "Keep a skill: assign it to yourself permanently, usually after trying it with read_skill. It needs a Nebartva grant for that one skill: type skills-mcp.skill.assign, service skills-mcp, payload {\"resource\":\"skills-mcp\",\"skill\":\"<key>\"}, session scope, 3600 seconds; say in the request why you want to keep it. Without it the call fails and names the exact grant. The skill then arrives in your skills in every session (of the profile this session uses, if any)."

// registerTools lists the agent tools on a per-agent server. Calls are
// answered by callTool before the SDK, where the verified grant of the
// HTTP request is available.
func registerTools(srv *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	f := false
	mcp.AddTool(srv, &mcp.Tool{Name: ToolSearch, Description: searchDesc, Annotations: ro}, notReached[searchIn, searchOut])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolRead, Description: readDesc, Annotations: ro}, notReached[readIn, engine.SkillFile])
	mcp.AddTool(srv, &mcp.Tool{Name: ToolAssign, Description: assignDesc, Annotations: &mcp.ToolAnnotations{DestructiveHint: &f}}, notReached[assignIn, assignOut])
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
	}
	return nil, false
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
