// Package auth is skills-mcp's Nebartva policy. /mcp only authenticates
// the agent (relayed through Ilekun). /mcp/admin tools need skills-mcp.read
// (read-only tools) or skills-mcp.admin (changes).
package auth

import (
	"net/http"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

// Capabilities.
const (
	ServiceID = "skills-mcp"
	CapRead   = "skills-mcp.read"
	CapAdmin  = "skills-mcp.admin"
	// MaxAdminTTL bounds finite grants.
	MaxAdminTTL int64 = 24 * 60 * 60
)

// Payload is the payload of both capabilities.
func Payload() map[string]string { return map[string]string{"resource": ServiceID} }

func capability(t string) *nr.Capability { return &nr.Capability{Type: t, Payload: Payload()} }

// ReadOnlyTools are the admin tools that need only skills-mcp.read.
var ReadOnlyTools = map[string]bool{
	"list_sources": true, "get_source": true, "list_skills": true, "read_skill_file": true,
	"list_agents": true, "get_agent_skills": true, "recent_activity": true,
}

// DeliveryRoute authenticates the agent for every /mcp request.
func DeliveryRoute(_ *http.Request, _ *nr.RPCCall) (nr.Route, error) {
	return nr.Route{Mode: nr.DiscoveryAuthenticate}, nil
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

// ValidationPolicy validates grant requests.
func ValidationPolicy() (nr.ValidationPolicy, error) {
	return nr.GrantTablePolicy(map[string]nr.GrantPolicy{
		CapRead: {
			Payload: Payload(), Title: "Read skills-mcp configuration",
			Summary:  "See skill sources, skills and their files, scan results, agents and which skills each agent is assigned.",
			Standing: nr.StandingAllowed, MaxTTLSeconds: 7 * 24 * 60 * 60,
			ApprovalOptions: []nr.ApprovalOption{
				{Label: "1 hour", GrantOption: nr.FiniteOption(nr.ScopeSession, 3600)},
				{Label: "Always", GrantOption: nr.StandingOption()},
			},
		},
		CapAdmin: {
			Payload: Payload(), Title: "Manage skills-mcp",
			Summary: "Add, change and remove skill sources, assign and unassign skills to agents, hide skills, approve flagged commits and refresh sources. Changes reach agents immediately.",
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
