package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

func TestProfileAgent(t *testing.T) {
	mux := http.NewServeMux()
	got := map[string]string{}
	mux.HandleFunc("/mcp/p/{profile}", func(w http.ResponseWriter, r *http.Request) { got[r.URL.Path] = ProfileAgent(r) })
	call := func(path, agent string) string {
		r := httptest.NewRequest("POST", path, nil)
		if agent != "" {
			r = r.WithContext(nr.ContextWithVerified(r.Context(), &nr.Verified{Principal: nr.Principal{AgentID: agent}}))
		}
		mux.ServeHTTP(httptest.NewRecorder(), r)
		return got[path]
	}
	if a := call("/mcp/p/doc-review", "adrianne"); a != "adrianne@doc-review" {
		t.Fatalf("profile agent = %q", a)
	}
	if a := call("/mcp/p/Bad_Name", "adrianne"); a != "" {
		t.Fatalf("invalid profile accepted: %q", a)
	}
	if a := call("/mcp/p/ok", ""); a != "" {
		t.Fatalf("unauthenticated accepted: %q", a)
	}
}

func TestAdminRoute(t *testing.T) {
	cases := map[string]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`:                                                   "",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_sources","arguments":{}}}`:   CapRead,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"assign_skills","arguments":{}}}`:  CapAdmin,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"approve_commit","arguments":{}}}`: CapAdmin,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"made_up","arguments":{}}}`:        CapAdmin,
	}
	for body, want := range cases {
		r, err := AdminRoute(nil, nr.ParseRPCCall([]byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if r.Capability != nil {
			got = r.Capability.Type
		} else if r.Mode != nr.DiscoveryAuthenticate {
			t.Errorf("%s: discovery without authentication", body)
		}
		if got != want {
			t.Errorf("%s: capability %q want %q", body, got, want)
		}
	}
	if _, err := ValidationPolicy(func(context.Context, string) (string, bool, error) { return "", false, nil }); err != nil {
		t.Fatalf("policy: %v", err)
	}
}
