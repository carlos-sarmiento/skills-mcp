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
	return &Gate{Headers: DefaultHeaders, Origin: "https://skills.example.com",
		Proxies: []netip.Addr{netip.MustParseAddr("192.0.2.11")}, AllowedGroups: []string{"admins"}, CSRFKey: make([]byte, 32)}
}

func req(method, path string, mut func(*http.Request)) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.RemoteAddr = "192.0.2.11:5555"
	r.Host = "skills.example.com"
	r.Header.Set("Remote-User", "carlos-sub")
	r.Header.Set("Remote-Groups", "admins,staff,instruction-admins")
	r.Header.Set("Remote-Name", "Carlos%20G")
	r.Header.Set("Remote-Email", "carlos@example.com")
	if mut != nil {
		mut(r)
	}
	return r
}

func TestGateCheck(t *testing.T) {
	g := gate()
	if h, st := g.Check(req("GET", "/", nil)); st != 0 || h.Principal() != "human:carlos-sub" || h.Name != "Carlos G" || h.Email != "carlos@example.com" ||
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
		"no user":           {func(r *http.Request) { r.Header.Del("Remote-User") }, 401},
		"two users":         {func(r *http.Request) { r.Header.Add("Remote-User", "other") }, 401},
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
// : the reverse proxy has already routed on Host, so an alias, an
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

// TestGateCustomHeaders: the header names and group separator come from
// config, "none" (an empty name here) turns off email and name, and the
// default names mean nothing once others are configured.
func TestGateCustomHeaders(t *testing.T) {
	g := gate()
	g.Headers = Headers{User: "X-Forwarded-User", Groups: "X-Forwarded-Groups", GroupSeparator: "|"}
	mk := func(mut func(*http.Request)) *http.Request {
		return req("GET", "/", func(r *http.Request) {
			r.Header.Del("Remote-User")
			r.Header.Del("Remote-Groups")
			r.Header.Set("X-Forwarded-User", "ana")
			r.Header.Set("X-Forwarded-Groups", "staff| admins")
			if mut != nil {
				mut(r)
			}
		})
	}
	h, st := g.Check(mk(nil))
	if st != 0 || h.Principal() != "human:ana" || h.Name != "" || h.Email != "" || !slices.Equal(h.Groups, []string{"staff", "admins"}) {
		t.Fatalf("custom = %+v %d", h, st)
	}
	if _, st := g.Check(mk(func(r *http.Request) { r.Header.Set("X-Forwarded-Groups", "staff,admins") })); st != 401 {
		t.Fatalf("wrong separator = %d want 401", st)
	}
	if _, st := g.Check(mk(func(r *http.Request) { r.Header.Del("X-Forwarded-User"); r.Header.Set("Remote-User", "ana") })); st != 401 {
		t.Fatalf("default user header honoured = %d want 401", st)
	}
	// A plain UTF-8 display name is read as is.
	g.Headers.Name = "X-Name"
	if h, _ := g.Check(mk(func(r *http.Request) { r.Header.Set("X-Name", "Ana Pérez") })); h.Name != "Ana Pérez" {
		t.Fatalf("name = %q", h.Name)
	}
}

func TestWritesNeedCSRFAndOrigin(t *testing.T) {
	g := gate()
	api := &API{Admin: &admin.Service{Store: testStore(t)}, Gate: g, UI: fstest.MapFS{"index.html": {Data: []byte("<html>")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := api.Handler()
	tok := g.Token(Human{Subject: "carlos-sub"})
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
	other := g.Token(Human{Subject: "other-sub"})
	if c := do(func(r *http.Request) {
		r.Header.Set("Origin", "https://skills.example.com")
		r.Header.Set(CSRFHeader, other)
	}); c != 403 {
		t.Fatalf("other user token = %d", c)
	}
	elsewhere := *g
	elsewhere.Origin = "https://other.example.com"
	if elsewhere.Token(Human{Subject: "carlos-sub"}) == tok {
		t.Fatal("the CSRF token is not bound to the origin")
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
