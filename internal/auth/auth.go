// Package auth is skills-mcp's Nebartva policy. /mcp authenticates the
// agent (relayed through Ilekun); read_skill and assign_skill also need a
// session-scoped grant for that one skill. /mcp/admin
// tools need skills-mcp.read (read-only tools) or skills-mcp.admin
// (changes).
package auth

import (
	"encoding/json"
	"net/http"
	"regexp"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

// Capabilities.
const (
	ServiceID = "skills-mcp"
	CapRead   = "skills-mcp.read"
	CapAdmin  = "skills-mcp.admin"
	// CapShareInstructions lets an agent add or edit a shared rule in every
	// agent's AGENTS.md through share_instruction on /mcp (a finite time window, not per-text approval).
	CapShareInstructions = "skills-mcp.instructions.share"
	// MaxAdminTTL bounds finite grants.
	MaxAdminTTL int64 = 24 * 60 * 60
)

// HasGrant reports whether the request carries a verified grant of capType
// with exactly the service payload {"resource":"skills-mcp"}.
func HasGrant(r *http.Request, capType string) bool {
	v, ok := nr.VerifiedFrom(r.Context())
	if !ok || v.Authorization == nil || v.Authorization.Capability.Type != capType {
		return false
	}
	b, err := json.Marshal(v.Authorization.Capability.Payload)
	if err != nil {
		return false
	}
	var p map[string]string
	return json.Unmarshal(b, &p) == nil && len(p) == 1 && p["resource"] == ServiceID
}

// Payload is the payload of both capabilities.
func Payload() map[string]string { return map[string]string{"resource": ServiceID} }

// DiscoveryOptions names every path of one MCP surface: the package's own
// defaults plus the surface's own path. From resource package 1.4.0 the
// package refuses a Nebartva service identity (IsServiceIdentityID, 403
// service_identity_http_only) on exactly the paths it is told about, so a
// surface that is not named here would stay open to a service identity while
// /mcp is closed. Matching is exact, so a surface whose path varies per
// request (the profile surface) names the request's own path. Paths replaces
// the defaults rather than extending them, hence the copy of
// [nr.DefaultDiscoveryPaths]; the routes classify discovery by an explicit
// [nr.Route.Mode], so naming more paths changes no authorization.
func DiscoveryOptions(paths ...string) nr.DiscoveryOptions {
	return nr.DiscoveryOptions{Paths: append(append([]string{}, nr.DefaultDiscoveryPaths...), paths...)}
}

func capability(t string) *nr.Capability { return &nr.Capability{Type: t, Payload: Payload()} }

// ReadOnlyTools are the admin tools that need only skills-mcp.read.
var ReadOnlyTools = map[string]bool{
	"list_sources": true, "get_source": true, "list_skills": true, "read_skill_file": true,
	"list_agents": true, "get_agent_skills": true, "recent_activity": true,
}

// AdminRoute picks the capability for /mcp/admin.
func AdminRoute(_ *http.Request, call *nr.RPCCall) (nr.Route, error) {
	if call == nil || call.Method != "tools/call" {
		return nr.Route{Mode: nr.DiscoveryAuthenticate}, nil
	}
	t := CapAdmin
	if name, _, ok := call.ToolCall(); ok && ReadOnlyTools[name] {
		t = CapRead
	}
	return nr.Route{Capability: capability(t)}, nil
}

// ValidationPolicy validates grant requests; lookup checks skill grants
// against the skills agents can be given now.
func ValidationPolicy(lookup SkillLookup) (nr.ValidationPolicy, error) {
	return nr.GrantTablePolicy(map[string]nr.GrantPolicy{
		CapSkillRead:   skillReadPolicy(lookup),
		CapSkillAssign: skillAssignPolicy(lookup),
		CapRead: {
			Payload: Payload(), Title: "Read skills-mcp configuration",
			Summary:  "See skill sources, skills and their files, scan results, agents and which skills each agent is assigned.",
			Standing: nr.StandingAllowed, MaxTTLSeconds: 7 * 24 * 60 * 60,
			ApprovalOptions: []nr.ApprovalOption{
				{Label: "1 hour", GrantOption: nr.FiniteOption(nr.ScopeSession, 3600)},
				{Label: "Always", GrantOption: nr.StandingOption()},
			},
		},
		CapShareInstructions: {
			Payload: Payload(), Title: "Add rules to every agent's AGENTS.md",
			Summary: "Create and edit shared rules that skills-mcp adds to every agent's AGENTS.md, now and for agents added later, until this grant expires. Each change is applied at once and appears in the Review queue at https://skills.example.com.",
			Scopes:  []string{nr.ScopeSession}, Standing: nr.StandingForbidden, MaxTTLSeconds: MaxAdminTTL,
			ApprovalOptions: []nr.ApprovalOption{
				{Label: "1 hour", GrantOption: nr.FiniteOption(nr.ScopeSession, 3600)},
				{Label: "24 hours", GrantOption: nr.FiniteOption(nr.ScopeSession, MaxAdminTTL)},
			},
		},
		CapAdmin: {
			Payload: Payload(), Title: "Manage skills-mcp",
			Summary: "Add, change and remove skill sources, assign and unassign skills to agents and their profiles, approve flagged commits and refresh sources. Changes reach agents immediately.",
			Scopes:  []string{nr.ScopeSession}, Standing: nr.StandingForbidden, MaxTTLSeconds: MaxAdminTTL,
			ApprovalOptions: []nr.ApprovalOption{
				{Label: "1 hour", GrantOption: nr.FiniteOption(nr.ScopeSession, 3600)},
				{Label: "24 hours", GrantOption: nr.FiniteOption(nr.ScopeSession, MaxAdminTTL)},
			},
		},
	})
}

// Agent returns the verified agent of a request, "" when absent.
func Agent(r *http.Request) string {
	v, ok := nr.VerifiedFrom(r.Context())
	if !ok || v.Principal.AgentID == "" {
		return ""
	}
	return v.Principal.AgentID
}

// ProfileRe is Ilekun's profile name grammar.
var ProfileRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ProfileAgent returns "<agent>@<profile>" for /mcp/p/{profile}: the
// verified agent plus the profile from the path. The path is part of the
// request target the agent (or Ilekun relaying for it) signed, so a caller
// can only reach its own profiles. "" when unauthenticated or the profile
// name is invalid.
func ProfileAgent(r *http.Request) string {
	agent, profile := Agent(r), r.PathValue("profile")
	if agent == "" || !ProfileRe.MatchString(profile) {
		return ""
	}
	return agent + "@" + profile
}
