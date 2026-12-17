package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

func TestDeliveryRoute(t *testing.T) {
	call := func(body string) (nr.Route, error) { return DeliveryRoute(nil, nr.ParseRPCCall([]byte(body))) }
	ra, err := call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"assign_skill","arguments":{"skill":"kit/pg"}}}`)
	if err != nil || ra.Capability == nil || ra.Capability.Type != CapSkillAssign || !ra.Policy.RequireSessionScope {
		t.Fatalf("assign route = %+v %v", ra, err)
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"skill://kit/a/SKILL.md"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"instructions://compose/manifest.json"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_skills","arguments":{"query":"x"}}}`,
		// Each instruction tool can act on nothing but the verified principal of
		// its own request, so it needs no capability. A grant
		// would only add an approval for an agent editing its own instructions.
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_agent_instructions","arguments":{"doc":"agents"}}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_agent_instructions","arguments":{"doc":"agents","comp_rev":1,"note":"x","ops":[]}}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"import_agent_instructions","arguments":{"doc":"agents","text":"## A"}}}`,
	} {
		r, err := call(body)
		if err != nil || r.Capability != nil || r.Mode != nr.DiscoveryAuthenticate {
			t.Errorf("%s: %+v %v", body, r, err)
		}
	}
	// share_instruction reaches every agent's AGENTS.md, so it needs the
	// finite, session-scoped share grant whatever its arguments.
	rs, err := call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"share_instruction","arguments":{"segment":"x"}}}`)
	if err != nil || rs.Capability == nil || rs.Capability.Type != CapShareInstructions || !rs.Policy.RequireSessionScope || !rs.Policy.RefuseStanding {
		t.Fatalf("share route = %+v %v", rs, err)
	}
	if p := rs.Capability.Payload.(map[string]string); p["resource"] != ServiceID || len(p) != 1 {
		t.Fatalf("share payload = %v", p)
	}
	r, err := call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_skill","arguments":{"skill":"kit/pg-backup"}}}`)
	if err != nil || r.Capability == nil || r.Capability.Type != CapSkillRead || !r.Policy.RequireSessionScope || !r.Policy.RefuseStanding {
		t.Fatalf("read route = %+v %v", r, err)
	}
	if p := r.Capability.Payload.(map[string]string); p["skill"] != "kit/pg-backup" || p["resource"] != ServiceID || len(p) != 2 {
		t.Fatalf("payload = %v", p)
	}
	for _, args := range []string{`{}`, `{"skill":"../x"}`, `{"skill":"Kit/A"}`, `{"skill":5}`} {
		_, err := call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_skill","arguments":` + args + `}}`)
		var e *nr.Error
		if !errors.As(err, &e) || e.Status != http.StatusBadRequest {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestGrantedSkill(t *testing.T) {
	req := func(v *nr.Verified) *http.Request {
		r, _ := http.NewRequest("POST", "/mcp", nil)
		if v != nil {
			r = r.WithContext(nr.ContextWithVerified(r.Context(), v))
		}
		return r
	}
	authz := func(typ string, p any) *nr.Verified {
		return &nr.Verified{Authorization: &nr.Authorization{Capability: nr.Capability{Type: typ, Payload: p}}}
	}
	if s := GrantedSkill(req(authz(CapSkillRead, SkillPayload("kit/a"))), CapSkillRead); s != "kit/a" {
		t.Fatalf("granted = %q", s)
	}
	if s := GrantedSkill(req(authz(CapSkillAssign, SkillPayload("kit/a"))), CapSkillRead); s != "" {
		t.Fatalf("assign grant counted as read: %q", s)
	}
	for _, v := range []*nr.Verified{nil, {}, authz(CapAdmin, Payload()), authz(CapSkillRead, map[string]string{"resource": "other", "skill": "kit/a"}),
		authz(CapSkillRead, map[string]string{"resource": ServiceID, "skill": "kit/a", "extra": "x"})} {
		if s := GrantedSkill(req(v), CapSkillRead); s != "" {
			t.Errorf("%+v granted %q", v, s)
		}
	}
}

func TestSkillReadValidation(t *testing.T) {
	lookup := func(_ context.Context, key string) (string, bool, error) {
		if key == "kit/pg" {
			return "Postgres backups.", true, nil
		}
		return "", false, nil
	}
	policy, err := ValidationPolicy(lookup)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(payload string, opt nr.GrantOption) nr.ValidationResult {
		res, err := policy(context.Background(), nr.ValidationRequest{AgentID: "oli", Type: CapSkillRead, Payload: json.RawMessage(payload), Requested: opt})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	hour := nr.FiniteOption(nr.ScopeSession, 3600)
	res := ask(`{"resource":"skills-mcp","skill":"kit/pg"}`, hour)
	if res.Accept == nil || res.Accept.Display.Title != "Try the skill kit/pg" || !strings.HasSuffix(res.Accept.Display.Summary, " Skill description: Postgres backups.") {
		t.Fatalf("accept = %+v", res)
	}
	b, _ := json.Marshal(res.Accept.CanonicalPayload)
	if string(b) != `{"resource":"skills-mcp","skill":"kit/pg"}` {
		t.Fatalf("canonical = %s", b)
	}
	for _, p := range []string{`{"resource":"skills-mcp","skill":"kit/gone"}`, `{"resource":"skills-mcp"}`, `{"resource":"skills-mcp","skill":"kit/pg","x":1}`, `{"resource":"other","skill":"kit/pg"}`} {
		if r := ask(p, hour); r.Accept != nil {
			t.Errorf("%s accepted", p)
		}
	}
	if r := ask(`{"resource":"skills-mcp","skill":"kit/pg"}`, nr.StandingOption()); r.Accept != nil {
		t.Error("standing trial accepted")
	}
	if r := ask(`{"resource":"skills-mcp","skill":"kit/pg"}`, nr.FiniteOption(nr.ScopeAgent, 3600)); r.Accept != nil {
		t.Error("agent-scope trial accepted")
	}
	if r := ask(`{"resource":"skills-mcp","skill":"kit/pg"}`, nr.FiniteOption(nr.ScopeSession, 7*86400)); r.Accept == nil {
		t.Error("7-day trial refused")
	}
	if r := ask(`{"resource":"skills-mcp","skill":"kit/pg"}`, nr.FiniteOption(nr.ScopeSession, 8*86400)); r.Accept != nil {
		t.Error("8-day trial accepted")
	}
	assign := func(payload string, opt nr.GrantOption) nr.ValidationResult {
		res, err := policy(context.Background(), nr.ValidationRequest{AgentID: "oli", Type: CapSkillAssign, Payload: json.RawMessage(payload), Requested: opt})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if r := assign(`{"resource":"skills-mcp","skill":"kit/pg"}`, hour); r.Accept == nil || r.Accept.Display.Title != "Keep the skill kit/pg" {
		t.Fatalf("assign = %+v", r)
	}
	if r := assign(`{"resource":"skills-mcp","skill":"kit/gone"}`, hour); r.Accept != nil {
		t.Error("assign of unknown skill accepted")
	}
	if r := assign(`{"resource":"skills-mcp","skill":"kit/pg"}`, nr.FiniteOption(nr.ScopeSession, 2*86400)); r.Accept != nil {
		t.Error("48h assign grant accepted")
	}
}
func TestClipUTF8(t *testing.T) {
	s := strings.Repeat("é", 600) // 1200 bytes
	got := clipUTF8(s, 1000, "...")
	if len(got) > 1000 || !utf8.ValidString(got) || !strings.HasSuffix(got, "...") {
		t.Fatalf("clipped = %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	if clipUTF8("short", 160, "") != "short" {
		t.Fatal("short string changed")
	}
}
