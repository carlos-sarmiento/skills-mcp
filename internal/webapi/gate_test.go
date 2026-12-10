package webapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/carlos-sarmiento/skills-mcp/internal/admin"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// testStore opens an empty store; every browser request may record the
// caller's name in it.
func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func gate() *Gate {
	return &Gate{Issuer: "https://id.example", Origin: "https://skills.example.com",
		Proxies: []netip.Addr{netip.MustParseAddr("192.0.2.11")}, AllowedGroups: []string{"admins"}, CSRFKey: make([]byte, 32)}
}

func req(method, path string, mut func(*http.Request)) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.RemoteAddr = "192.0.2.11:5555"
	r.Host = "skills.example.com"
	r.Header.Set("Remote-Kind", "human")
	r.Header.Set("Remote-Issuer", "https://id.example")
	r.Header.Set("Remote-User", "carlos-sub")
	r.Header.Set("Remote-Session", "sess-1")
	r.Header.Set("Remote-Groups", "admins,staff,instruction-admins")
	r.Header.Set("Remote-Name", "Carlos%20G")
	if mut != nil {
		mut(r)
	}
	return r
}

func TestGateCheck(t *testing.T) {
	g := gate()
	if h, st := g.Check(req("GET", "/", nil)); st != 0 || h.Principal() != "human:carlos-sub" || h.Name != "Carlos G" ||
		!slices.Equal(h.Groups, []string{"admins", "staff", "instruction-admins"}) {
		t.Fatalf("good = %+v %d", h, st)
	}
	cases := map[string]struct {
		mut  func(*http.Request)
		want int
	}{
		"untrusted peer":    {func(r *http.Request) { r.RemoteAddr = "192.0.2.19:1" }, 401},
		"zoned mapped peer": {func(r *http.Request) { r.RemoteAddr = "[::ffff:192.0.2.11%eth0]:1" }, 401},
		"forwarded for":     {func(r *http.Request) { r.RemoteAddr = "192.0.2.19:1"; r.Header.Set("X-Forwarded-For", "192.0.2.11") }, 401},
		"agent, oidc iss":   {func(r *http.Request) { r.Header.Set("Remote-Kind", "agent") }, 401},
		"human, agent iss":  {func(r *http.Request) { r.Header.Set("Remote-Issuer", AgentIssuer) }, 401},
		"service kind":      {func(r *http.Request) { r.Header.Set("Remote-Kind", "service") }, 401},
		"wrong issuer":      {func(r *http.Request) { r.Header.Set("Remote-Issuer", "https://other") }, 401},
		"no session":        {func(r *http.Request) { r.Header.Del("Remote-Session") }, 401},
		"bearer present":    {func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }, 401},
		"attestation":       {func(r *http.Request) { r.Header.Set("Nebartva-Request", "x") }, 401},
		"missing groups":    {func(r *http.Request) { r.Header.Del("Remote-Groups") }, 401},
		"dup groups":        {func(r *http.Request) { r.Header.Add("Remote-Groups", "admins") }, 401},
		"empty group item":  {func(r *http.Request) { r.Header.Set("Remote-Groups", "admins,") }, 401},
		"no allowed group":  {func(r *http.Request) { r.Header.Set("Remote-Groups", "staff") }, 403},
		"empty groups":      {func(r *http.Request) { r.Header.Set("Remote-Groups", "") }, 403},
	}
	for name, c := range cases {
		if _, st := g.Check(req("GET", "/", c.mut)); st != c.want {
			t.Errorf("%s: status %d want %d", name, st, c.want)
		}
	}
}

// Behind the reverse proxy the proxy's socket peer is the trust boundary, not the Host
//: the reverse proxy has already routed on Host, so an alias, an
// internal name, a port or a different case from the proxy is the same human.
func TestGateTrustsThePeerWhateverTheHost(t *testing.T) {
	g := gate()
	for _, host := range []string{"skills.example.com", "SKILLS.example.com", "skills.example.com:443", "skills-mcp:8080", "192.0.2.17", "evil.example", ""} {
		if h, st := g.Check(req("GET", "/", func(r *http.Request) { r.Host = host })); st != 0 || h.Principal() != "human:carlos-sub" {
			t.Errorf("host %q from the proxy: status %d", host, st)
		}
		if _, st := g.Check(req("GET", "/", func(r *http.Request) { r.Host = host; r.RemoteAddr = "192.0.2.19:1" })); st != 401 {
			t.Errorf("host %q from another peer: status %d want 401", host, st)
		}
	}
	if _, st := g.Check(req("GET", "/", func(r *http.Request) { r.RemoteAddr = "[::ffff:192.0.2.11]:1" })); st != 0 {
		t.Errorf("IPv4-mapped proxy peer: status %d want 0", st)
	}
}

// agentReq is what the gateway sends for an agent's isolated browser with an
// approved proxy.domain_access grant.
func agentReq(method, path string, mut func(*http.Request)) *http.Request {
	return req(method, path, func(r *http.Request) {
		r.Header.Set("Remote-Kind", "agent")
		r.Header.Set("Remote-Issuer", AgentIssuer)
		r.Header.Set("Remote-User", "felix")
		r.Header.Set("Remote-Session", "agent-sess")
		r.Header.Set("Remote-Groups", "admins")
		r.Header.Del("Remote-Name")
		if mut != nil {
			mut(r)
		}
	})
}

// An agent browser session reads like a person (same groups rule, its own
// audit identity) and can change nothing, even with a valid token.
func TestAgentBrowserReadsOnly(t *testing.T) {
	g := gate()
	h, st := g.Check(agentReq("GET", "/", nil))
	if st != 0 || h.Principal() != "agent:felix" {
		t.Fatalf("agent = %+v %d", h, st)
	}
	if _, st := g.Check(agentReq("GET", "/", func(r *http.Request) { r.Header.Set("Remote-Groups", "staff") })); st != 403 {
		t.Fatalf("agent outside allowed groups = %d", st)
	}
	if _, st := g.Check(agentReq("GET", "/", func(r *http.Request) { r.Header.Set("Agent-Session", "x") })); st != 401 {
		t.Fatalf("agent with a machine credential = %d", st)
	}
	person := Human{Kind: "human", Issuer: g.Issuer, Subject: "felix", Session: "agent-sess"}
	if g.Token(h) == g.Token(person) {
		t.Fatal("agent and person with the same subject and session share a CSRF token")
	}
	api := &API{Admin: &admin.Service{Store: testStore(t)}, Gate: g, UI: fstest.MapFS{"index.html": {Data: []byte("<html>")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := api.Handler()
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, agentReq("GET", "/api/session", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), g.Token(h)) {
		t.Fatalf("agent session = %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, agentReq("HEAD", "/api/session", nil))
	if w.Code != 200 {
		t.Fatalf("agent HEAD = %d", w.Code)
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		for _, p := range []string{"/api/agents", "/api/sources/kit/approve", "/api/sources/kit"} {
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, agentReq(m, p, func(r *http.Request) {
				r.Header.Set("Origin", "https://skills.example.com")
				r.Header.Set(CSRFHeader, g.Token(h))
			}))
			if w.Code != 403 || !strings.Contains(w.Body.String(), "read_only") {
				t.Errorf("agent %s %s = %d %s", m, p, w.Code, w.Body)
			}
		}
	}
	// The same write from a person with a valid token reaches the handler
	// (empty agent ID is a 400), so the 403 above is the agent rule.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req("POST", "/api/agents", func(r *http.Request) {
		r.Header.Set("Origin", "https://skills.example.com")
		r.Header.Set(CSRFHeader, g.Token(Human{Kind: "human", Issuer: g.Issuer, Subject: "carlos-sub", Session: "sess-1"}))
	}))
	if w.Code != 400 {
		t.Fatalf("person write = %d", w.Code)
	}
}

func TestWritesNeedCSRFAndOrigin(t *testing.T) {
	g := gate()
	api := &API{Admin: &admin.Service{Store: testStore(t)}, Gate: g, UI: fstest.MapFS{"index.html": {Data: []byte("<html>")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := api.Handler()
	tok := g.Token(Human{Kind: "human", Issuer: g.Issuer, Subject: "carlos-sub", Session: "sess-1"})
	do := func(mut func(*http.Request)) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req("POST", "/api/agents", mut))
		return w.Code
	}
	if c := do(func(r *http.Request) { r.Header.Set("Origin", "https://skills.example.com") }); c != 403 {
		t.Fatalf("no csrf = %d", c)
	}
	if c := do(func(r *http.Request) { r.Header.Set(CSRFHeader, tok) }); c != 403 {
		t.Fatalf("no origin = %d", c)
	}
	if c := do(func(r *http.Request) {
		r.Header.Set("Origin", "https://skills.example.com")
		r.Header.Set(CSRFHeader, tok)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	}); c != 403 {
		t.Fatalf("cross-site = %d", c)
	}
	other := g.Token(Human{Kind: "human", Issuer: g.Issuer, Subject: "carlos-sub", Session: "sess-2"})
	if c := do(func(r *http.Request) {
		r.Header.Set("Origin", "https://skills.example.com")
		r.Header.Set(CSRFHeader, other)
	}); c != 403 {
		t.Fatalf("other session token = %d", c)
	}
	// Valid CSRF reaches the handler: an empty agent ID is a 400, not 403.
	if c := do(func(r *http.Request) {
		r.Header.Set("Origin", "https://skills.example.com")
		r.Header.Set(CSRFHeader, tok)
	}); c != 400 {
		t.Fatalf("valid csrf = %d", c)
	}
	// Session endpoint and UI fallback.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req("GET", "/api/session", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), tok) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("session = %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req("GET", "/sources/x", nil))
	if w.Code != 200 || w.Body.String() != "<html>" {
		t.Fatalf("spa fallback = %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req("GET", "/api/nope", nil))
	if w.Code != 404 {
		t.Fatalf("unknown api = %d", w.Code)
	}
}
