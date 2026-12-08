package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/skills-mcp/internal/auth"
	"github.com/carlos-sarmiento/skills-mcp/internal/delivery"
	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/gitsync"
	"github.com/carlos-sarmiento/skills-mcp/internal/secret"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// mainAuthority answers one endpoint for the agent an attestation names,
// trusting it the way the real authority trusts a verified signature. It
// validates the mounting, not Nebartva.
type mainAuthority struct{ authentications int }

func (a *mainAuthority) RoundTrip(r *http.Request) (*http.Response, error) {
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
	agent, known := map[string]string{"agent": "felix", "service": "service.worker"}[in.Attestation]
	answer := map[string]any{"retry": false}
	if !known || r.URL.Path != "/v1/request-authenticate" {
		answer["version"] = "nebartva.request-authentication.v1"
		answer["authenticated"] = false
		answer["reason"] = "request_attestation_invalid"
	} else {
		a.authentications++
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

func mainAuthorizer(t *testing.T, authority http.RoundTripper) *nr.Authorizer {
	t.Helper()
	config, err := nr.LoadConfig(map[string]any{
		"authority_url":    "https://nebartva.test",
		"service_id":       auth.ServiceID,
		"service_token":    "service-token-0123456789abcdef0123456789",
		"validation_token": "validation-token-0123456789abcdef01234567",
	})
	if err != nil {
		t.Fatal(err)
	}
	return nr.NewAuthorizer(config, nr.WithTransport(authority))
}

// newMounts builds the real mounts over a real delivery endpoint. The
// authority is the fake above; clients reach the server with an attestation.
func newMounts(t *testing.T) (*httptest.Server, *mainAuthority) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/skills-mcp.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	git, err := gitsync.New(t.TempDir(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secret.New("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &engine.Engine{Store: st, Git: git, Box: box, Log: log}
	deliv := delivery.New(e, auth.ProfileAgent, "test", log)
	fake := &mainAuthority{}
	mux := http.NewServeMux()
	mcpMounts(mux, mainAuthorizer(t, fake), deliv, http.NotFoundHandler())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, fake
}

// attestingTransport stamps the attestation the fake authority understands.
type attestingTransport struct{ attestation string }

func (a attestingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(nr.AttestationHeader, a.attestation)
	return http.DefaultTransport.RoundTrip(r)
}

// TestProfileTransportSurvivesRequests is the regression check on the profile
// mount. A streamable MCP transport owns the session map, so it must be built
// once for the surface, not per request: rebuilt per request, initialize
// succeeds and the next call on the returned Mcp-Session-Id is 404 session not
// found, because that call lands on a different transport with an empty map.
// The middleware above it is stateless and may vary per request.
func TestProfileTransportSurvivesRequests(t *testing.T) {
	srv, fake := newMounts(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp/p/doc-review",
		HTTPClient: &http.Client{Transport: attestingTransport{attestation: "agent"}},
	}, nil)
	if err != nil {
		t.Fatalf("initialize on the profile transport: %v", err)
	}
	defer session.Close()
	if session.ID() == "" {
		t.Fatal("initialize returned no session ID")
	}
	// The second request reuses that session over the same transport.
	if _, err := session.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("request after initialize on the same profile transport: %v", err)
	}
	if fake.authentications < 2 {
		t.Fatalf("authority saw %d authentications, want at least 2 (both requests were verified)", fake.authentications)
	}
}

// TestProfileRefusesServiceIdentityOnEveryProfilePath pairs the transport
// check: naming the request's own path is what makes the 1.4.0 refusal apply
// to /mcp/p/{profile} at all, and it must hold for more than one profile.
func TestProfileRefusesServiceIdentityOnEveryProfilePath(t *testing.T) {
	srv, _ := newMounts(t)
	for _, profile := range []string{"doc-review", "default"} {
		resp, err := (&http.Client{Transport: attestingTransport{attestation: "service"}}).Post(
			srv.URL+"/mcp/p/"+profile, "application/json",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("profile %q as service identity: status %d, want 403 (body %s)", profile, resp.StatusCode, data)
			continue
		}
		if !strings.Contains(string(data), nr.CategoryServiceIdentityHTTPOnly) {
			t.Errorf("profile %q as service identity: want category %q, got %s", profile, nr.CategoryServiceIdentityHTTPOnly, data)
		}
	}
}
