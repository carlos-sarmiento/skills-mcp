package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"

	"unicode/utf8"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

// Skill discovery on /mcp: agents search every skill
// and see only descriptions. Reading a skill they are not assigned needs
// the session-scoped grant CapSkillRead for that one skill; keeping it
// needs CapSkillAssign for that one skill, which is good for nothing else.
const (
	CapSkillRead   = "skills-mcp.skill.read"
	CapSkillAssign = "skills-mcp.skill.assign"
	// MaxSkillReadTTL bounds a skill trial (up to 7 days, 24 hours
	// by default).
	MaxSkillReadTTL int64 = 7 * 24 * 60 * 60
	// MaxSkillAssignTTL bounds the grant to assign a skill to yourself.
	MaxSkillAssignTTL int64 = 24 * 60 * 60
	// Delivery tools on /mcp. The three instruction tools are deliberately not
	// named here: like search_skills they are authenticated only, because each
	// can act on nothing but the verified principal of its own request.
	// A capability would add an approval for an agent
	// editing its own instructions and could not widen or narrow anything.
	ToolSearch = "search_skills"
	ToolRead   = "read_skill"
	ToolAssign = "assign_skill"
	// The instruction tools, named so the tests and the delivery package agree
	// on the exact strings.
	ToolGetInstructions    = "get_agent_instructions"
	ToolUpdateInstructions = "update_agent_instructions"
	ToolImportInstructions = "import_agent_instructions"
	// ToolShareInstruction changes every agent's AGENTS.md, not only the
	// caller's, so it needs CapShareInstructions.
	ToolShareInstruction = "share_instruction"
)

// skillTools maps each per-skill tool to its capability.
var skillTools = map[string]string{ToolRead: CapSkillRead, ToolAssign: CapSkillAssign}

// skillKeyRe mirrors engine.ParseKey (source ID / skill name); the engine
// re-validates.
var skillKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}/[a-z0-9][a-z0-9-]{0,63}$`)

// SkillPayload is the payload of CapSkillRead for one skill.
func SkillPayload(skill string) map[string]string {
	return map[string]string{"resource": ServiceID, "skill": skill}
}

// SkillArg returns the "skill" argument of a tools/call.
func SkillArg(args json.RawMessage) (string, bool) {
	var in struct {
		Skill *string `json:"skill"`
	}
	if json.Unmarshal(args, &in) != nil || in.Skill == nil || !skillKeyRe.MatchString(*in.Skill) {
		return "", false
	}
	return *in.Skill, true
}

// DeliveryRoute authenticates the agent for every /mcp request, and for
// read_skill and assign_skill authorizes that tool's capability for the
// named skill. Each attestation is single-use, so the capability is chosen
// here, from the call.
func DeliveryRoute(_ *http.Request, call *nr.RPCCall) (nr.Route, error) {
	name, args, ok := call.ToolCall()
	if ok && name == ToolShareInstruction {
		return nr.Route{
			Capability: capability(CapShareInstructions),
			Policy:     nr.DecisionPolicy{RequireSessionScope: true, RefuseStanding: true},
		}, nil
	}
	capType, perSkill := skillTools[name]
	if !ok || !perSkill {
		return nr.Route{Mode: nr.DiscoveryAuthenticate}, nil
	}
	skill, ok := SkillArg(args)
	if !ok {
		return nr.Route{}, nr.NewError(http.StatusBadRequest, "skill_invalid")
	}
	return nr.Route{
		Capability: &nr.Capability{Type: capType, Payload: SkillPayload(skill)},
		Policy:     nr.DecisionPolicy{RequireSessionScope: true, RefuseStanding: true},
	}, nil
}

// GrantedSkill is the skill the request's verified grant of type capType
// covers, "" when it carries no such authorization.
func GrantedSkill(r *http.Request, capType string) string {
	v, ok := nr.VerifiedFrom(r.Context())
	if !ok || v.Authorization == nil || v.Authorization.Capability.Type != capType {
		return ""
	}
	b, err := json.Marshal(v.Authorization.Capability.Payload)
	if err != nil {
		return ""
	}
	var p map[string]string
	if json.Unmarshal(b, &p) != nil || len(p) != 2 || p["resource"] != ServiceID {
		return ""
	}
	if !skillKeyRe.MatchString(p["skill"]) {
		return ""
	}
	return p["skill"]
}

// SkillLookup reports whether a skill can be given to agents now and its
// description, for validating CapSkillRead requests.
type SkillLookup func(ctx context.Context, key string) (description string, ok bool, err error)

func skillCanonicalize(lookup SkillLookup) func(context.Context, nr.ValidationRequest) (any, *nr.Rejection, error) {
	return func(ctx context.Context, req nr.ValidationRequest) (any, *nr.Rejection, error) {
		dec := json.NewDecoder(bytes.NewReader(req.Payload))
		dec.DisallowUnknownFields()
		var p struct {
			Resource string `json:"resource"`
			Skill    string `json:"skill"`
		}
		if dec.Decode(&p) != nil || p.Resource != ServiceID || !skillKeyRe.MatchString(p.Skill) {
			return nil, nil, nil
		}
		if _, ok, err := lookup(ctx, p.Skill); err != nil {
			return nil, nil, err
		} else if !ok {
			return nil, nil, nil
		}
		return SkillPayload(p.Skill), nil, nil
	}
}

func skillDisplay(lookup SkillLookup, title, summary string) func(nr.ValidationRequest, any) nr.Display {
	return func(_ nr.ValidationRequest, canonical any) nr.Display {
		skill := canonical.(map[string]string)["skill"]
		desc, _, _ := lookup(context.Background(), skill)
		t := fmt.Sprintf(title, skill)
		t = clipUTF8(t, 160, "")
		s := fmt.Sprintf(summary, skill)
		if desc != "" {
			s += " Skill description: " + desc
		}
		s = clipUTF8(s, 1000, "...")
		return nr.Display{Title: t, Summary: s}
	}
}

func skillReadPolicy(lookup SkillLookup) nr.GrantPolicy {
	return nr.GrantPolicy{
		Canonicalize: skillCanonicalize(lookup),
		Describe:     skillDisplay(lookup, "Try the skill %s", "Read every file of the skill %s, in this session only, to try it. It is not assigned; to keep it the agent asks for a separate grant."),
		Scopes:       []string{nr.ScopeSession}, Standing: nr.StandingForbidden, MaxTTLSeconds: MaxSkillReadTTL,
		ApprovalOptions: []nr.ApprovalOption{
			{Label: "1 hour", GrantOption: nr.FiniteOption(nr.ScopeSession, 3600)},
			{Label: "4 hours", GrantOption: nr.FiniteOption(nr.ScopeSession, 4*3600)},
			{Label: "24 hours", GrantOption: nr.FiniteOption(nr.ScopeSession, 24*3600)},
			{Label: "7 days", GrantOption: nr.FiniteOption(nr.ScopeSession, MaxSkillReadTTL)},
		},
	}
}

func skillAssignPolicy(lookup SkillLookup) nr.GrantPolicy {
	return nr.GrantPolicy{
		Canonicalize: skillCanonicalize(lookup),
		Describe:     skillDisplay(lookup, "Keep the skill %s", "Let the agent assign the skill %s to itself, from this session, permanently: it then arrives in every session of that agent (or of the profile the session uses). The grant works for this one skill only. Unassign it at https://skills.example.com."),
		Scopes:       []string{nr.ScopeSession}, Standing: nr.StandingForbidden, MaxTTLSeconds: MaxSkillAssignTTL,
		ApprovalOptions: []nr.ApprovalOption{
			{Label: "1 hour", GrantOption: nr.FiniteOption(nr.ScopeSession, 3600)},
			{Label: "24 hours", GrantOption: nr.FiniteOption(nr.ScopeSession, MaxSkillAssignTTL)},
		},
	}
}

// clipUTF8 shortens s to at most n bytes, ending with suffix when cut,
// without splitting a UTF-8 character.
func clipUTF8(s string, n int, suffix string) string {
	if len(s) <= n {
		return s
	}
	n -= len(suffix)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + suffix
}
