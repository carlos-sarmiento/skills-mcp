package auth

import (
	"testing"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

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
	if _, err := ValidationPolicy(); err != nil {
		t.Fatalf("policy: %v", err)
	}
}
