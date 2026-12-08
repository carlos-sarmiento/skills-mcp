package auth

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
)

// authorityRoundTripper stands in for Nebartva: it authenticates the agent an
// attestation names ("agent" or "service"), trusting it the way the real
// authority trusts a verified signature. This validates skills-mcp's routing,
// not Nebartva.
type authorityRoundTripper struct{ calls int }

func (a *authorityRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var in struct {
		Attestation string `json:"request_attestation"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	a.calls++
	agent, known := map[string]string{"agent": "felix", "service": "service.worker"}[in.Attestation]
	answer := map[string]any{"retry": false}
	if !known || r.URL.Path != "/v1/request-authenticate" {
		answer["version"] = "nebartva.request-authentication.v1"
		answer["authenticated"] = false
		answer["reason"] = "request_attestation_invalid"
	} else {
		answer["version"] = "nebartva.request-authentication.v1"
		answer["authenticated"] = true
		answer["agent_id"] = agent
		answer["expires_at"] = time.Now().Add(time.Minute).Unix()
		answer["principal"] = map[string]any{"agent_id": agent, "runtime_id": "runtime-1", "session_fingerprint": "fp-" + agent}
	}
	encoded, _ := json.Marshal(answer)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(encoded))), Request: r}, nil
}

func discoveryAuthorizer(t *testing.T) *nr.Authorizer {
	t.Helper()
	config, err := nr.LoadConfig(map[string]any{
		"authority_url":    "https://nebartva.test",
		"service_id":       ServiceID,
		"service_token":    "service-token-0123456789abcdef0123456789",
		"validation_token": "validation-token-0123456789abcdef01234567",
	})
	if err != nil {
		t.Fatal(err)
	}
	return nr.NewAuthorizer(config, nr.WithTransport(&authorityRoundTripper{}))
}

// TestServiceIdentityRefusedOnEveryMCPSurface is the 1.4.0 coverage check.
// skills-mcp serves MCP on /mcp/admin and /mcp/p/{profile} as well as /mcp,
// and the resource package refuses a Nebartva service identity only on the
// paths its DiscoveryOptions names. Each surface must therefore name its own
// path, or a service identity reaches that admin or profile endpoint while
// /mcp correctly refuses it. The agent rows prove the same route still admits
// a real agent, so the naming is not simply a wider denial.
func TestServiceIdentityRefusedOnEveryMCPSurface(t *testing.T) {
	authorizer := discoveryAuthorizer(t)
	const discoveryBody = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	surfaces := []struct {
		name  string
		path  string   // the path as the server receives it
		named []string // extra paths this surface names, as cmd/skills-mcp does
	}{
		{"delivery", "/mcp", nil},
		{"admin", "/mcp/admin", []string{"/mcp/admin"}},
		{"profile", "/mcp/p/doc-review", []string{"/mcp/p/doc-review"}},
	}
	for _, surface := range surfaces {
		for _, caller := range []struct {
			attestation string
			status      int
			category    string
		}{
			{"service", http.StatusForbidden, nr.CategoryServiceIdentityHTTPOnly},
			{"agent", http.StatusOK, ""},
		} {
			handler := nr.Middleware(authorizer, nr.MiddlewareOptions{
				Resolve:                AdminRoute,
				RejectOtherCredentials: true,
				Render:                 nr.JSONRPCRenderer,
				Discovery:              DiscoveryOptions(surface.named...),
			})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, ok := nr.VerifiedFrom(r.Context()); !ok {
					t.Errorf("%s as %s: handler reached with no verified caller", surface.name, caller.attestation)
				}
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodPost, "https://skills-mcp.test"+surface.path, strings.NewReader(discoveryBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(nr.AttestationHeader, caller.attestation)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != caller.status {
				t.Errorf("%s as %s: status %d, want %d (body %s)", surface.name, caller.attestation, recorder.Code, caller.status, recorder.Body.String())
				continue
			}
			if caller.category != "" && !strings.Contains(recorder.Body.String(), caller.category) {
				t.Errorf("%s as service identity: want category %s, got %s", surface.name, caller.category, recorder.Body.String())
			}
		}
	}
}

// TestDiscoveryOptionsKeepsDefaults pins why the helper copies
// [nr.DefaultDiscoveryPaths]: Paths replaces the defaults rather than
// extending them, so a surface that named only its own path would lose
// grant-free discovery on /mcp.
func TestDiscoveryOptionsKeepsDefaults(t *testing.T) {
	options := DiscoveryOptions("/mcp/admin")
	if options.ExtraMethods != nil || options.GetIsDiscovery {
		t.Fatalf("unexpected discovery extensions: %+v", options)
	}
	want := map[string]bool{"/mcp": true, "/mcp/": true, "/mcp/admin": true}
	if len(options.Paths) != len(want) {
		t.Fatalf("paths %v, want %d entries", options.Paths, len(want))
	}
	for _, path := range options.Paths {
		if !want[path] {
			t.Fatalf("unexpected path %q in %v", path, options.Paths)
		}
	}
}
