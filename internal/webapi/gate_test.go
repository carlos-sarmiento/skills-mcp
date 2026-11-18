package webapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/carlos-sarmiento/skills-mcp/internal/admin"
)

func gate() *Gate {
	return &Gate{Host: "skills.example.com", Issuer: "https://id.example", Origin: "https://skills.example.com",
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
	r.Header.Set("Remote-Groups", "admins,staff")
	r.Header.Set("Remote-Name", "Carlos%20G")
	if mut != nil {
		mut(r)
	}
	return r
}

func TestGateCheck(t *testing.T) {
	g := gate()
	if h, st := g.Check(req("GET", "/", nil)); st != 0 || h.Principal() != "human:carlos-sub" || h.Name != "Carlos G" {
		t.Fatalf("good = %+v %d", h, st)
	}
	cases := map[string]struct {
		mut  func(*http.Request)
		want int
	}{
		"untrusted peer":   {func(r *http.Request) { r.RemoteAddr = "192.0.2.19:1" }, 401},
		"wrong host":       {func(r *http.Request) { r.Host = "evil.example" }, 401},
		"agent kind":       {func(r *http.Request) { r.Header.Set("Remote-Kind", "agent") }, 401},
		"wrong issuer":     {func(r *http.Request) { r.Header.Set("Remote-Issuer", "https://other") }, 401},
		"no session":       {func(r *http.Request) { r.Header.Del("Remote-Session") }, 401},
		"bearer present":   {func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }, 401},
		"attestation":      {func(r *http.Request) { r.Header.Set("Nebartva-Request", "x") }, 401},
		"missing groups":   {func(r *http.Request) { r.Header.Del("Remote-Groups") }, 401},
		"dup groups":       {func(r *http.Request) { r.Header.Add("Remote-Groups", "admins") }, 401},
		"empty group item": {func(r *http.Request) { r.Header.Set("Remote-Groups", "admins,") }, 401},
		"no allowed group": {func(r *http.Request) { r.Header.Set("Remote-Groups", "staff") }, 403},
		"empty groups":     {func(r *http.Request) { r.Header.Set("Remote-Groups", "") }, 403},
	}
	for name, c := range cases {
		if _, st := g.Check(req("GET", "/", c.mut)); st != c.want {
			t.Errorf("%s: status %d want %d", name, st, c.want)
		}
	}
}

func TestWritesNeedCSRFAndOrigin(t *testing.T) {
	g := gate()
	api := &API{Admin: &admin.Service{}, Gate: g, UI: fstest.MapFS{"index.html": {Data: []byte("<html>")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := api.Handler()
	tok := g.Token(Human{Subject: "carlos-sub", Session: "sess-1"})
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
	other := g.Token(Human{Subject: "carlos-sub", Session: "sess-2"})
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
