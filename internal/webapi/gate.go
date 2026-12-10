// Package webapi is the browser side: the admin UI (embedded static files)
// and its JSON API under /api, behind a forward-auth
// gateway (gateway identity, allowed groups,
// CSRF).
package webapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CSRFHeader carries the CSRF token on writes.
const CSRFHeader = "X-Skills-CSRF"

var (
	groupName  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	identValue = regexp.MustCompile(`^[\x21-\x7e]{1,512}$`)
)

var machineCredentialHeaders = []string{"Authorization", "Agent-Session", "Nebartva-Request"}

// AgentIssuer is the issuer the gateway asserts for an agent's isolated
// browser holding an approved proxy.domain_access grant (kind "agent", the
// agent ID as subject). Such a session may read everything a person in the
// same groups can, and change nothing: changes go
// through the admin MCP under a finite skills-mcp.admin grant, and only
// people approve flagged commits.
const AgentIssuer = "nebartva"

// Gate checks the gateway identity of browser requests.
type Gate struct {
	Issuer        string
	Origin        string
	Proxies       []netip.Addr
	AllowedGroups []string
	CSRFKey       []byte
	// InstructionAdmins is the (issuer, subject) allow list for the composed
	// instruction routes (D25). It is required by config, so an empty list
	// here means a caller built a Gate by hand: IsInstructionAdmin admits
	// nobody in that case.
	InstructionAdmins []InstructionAdmin
}

// InstructionAdmin is one gateway identity allowed to edit composed agent
// instructions (D25).
type InstructionAdmin struct {
	Issuer, Subject string
}

// IsInstructionAdmin reports whether h may use the instruction routes: a
// person (never an agent browser session, even on a GET) whose issuer and
// subject are both listed. The comparison is exact and constant-time enough
// for a short allow list of fixed strings.
func (g *Gate) IsInstructionAdmin(h Human) bool {
	if h.Kind != "human" {
		return false
	}
	for _, a := range g.InstructionAdmins {
		if a.Issuer == h.Issuer && a.Subject == h.Subject {
			return true
		}
	}
	return false
}

// Human is a verified browser user: a person (kind "human") or an agent's
// read-only browser session (kind "agent").
type Human struct {
	Kind, Issuer, Subject, Session, Name string
}

// Principal is the audit identity: "human:<sub>" or "agent:<id>".
func (h Human) Principal() string {
	if h.Kind == "agent" {
		return "agent:" + h.Subject
	}
	return "human:" + h.Subject
}

type humanKey struct{}

func humanOf(ctx context.Context) Human {
	h, _ := ctx.Value(humanKey{}).(Human)
	return h
}

func single(h http.Header, name string) string {
	v := h.Values(name)
	if len(v) != 1 || !identValue.MatchString(v[0]) {
		return ""
	}
	return v[0]
}

func parseGroups(h http.Header) ([]string, bool) {
	v := h.Values("Remote-Groups")
	if len(v) != 1 || len(v[0]) > 4096 {
		return nil, false
	}
	if v[0] == "" {
		return []string{}, true
	}
	gs := strings.Split(v[0], ",")
	if len(gs) > 32 {
		return nil, false
	}
	for i, g := range gs {
		if !groupName.MatchString(g) || slices.Contains(gs[:i], g) {
			return nil, false
		}
	}
	return gs, true
}

func displayName(h http.Header) string {
	v := h.Values("Remote-Name")
	if len(v) != 1 || len(v[0]) > 256 || !identValue.MatchString(v[0]) {
		return ""
	}
	n, err := url.PathUnescape(v[0])
	if err != nil || n == "" || !utf8.ValidString(n) || n != strings.TrimSpace(n) {
		return ""
	}
	if strings.ContainsFunc(n, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return ""
	}
	return n
}

// Check returns the verified user, or the status to answer (401 for a
// broken gateway contract, 403 for a user in no allowed group).
func (g *Gate) Check(r *http.Request) (Human, int) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || ap.Addr().Zone() != "" {
		return Human{}, http.StatusUnauthorized
	}
	// Trust is the exact proxy socket peer, never the Host header: the service is
	// reachable only through the reverse proxy, so a Host comparison adds aliases, internal
	// names and ports as failure modes without adding any trust. A zoned peer is
	// refused before Unmap, which would drop the zone.
	if !slices.Contains(g.Proxies, ap.Addr().Unmap()) {
		return Human{}, http.StatusUnauthorized
	}
	for _, n := range machineCredentialHeaders {
		if len(r.Header.Values(n)) > 0 {
			return Human{}, http.StatusUnauthorized
		}
	}
	kind, issuer := single(r.Header, "Remote-Kind"), single(r.Header, "Remote-Issuer")
	if !(kind == "human" && issuer == g.Issuer) && !(kind == "agent" && issuer == AgentIssuer) {
		return Human{}, http.StatusUnauthorized
	}
	h := Human{Kind: kind, Issuer: issuer, Subject: single(r.Header, "Remote-User"), Session: single(r.Header, "Remote-Session")}
	if h.Subject == "" || h.Session == "" {
		return Human{}, http.StatusUnauthorized
	}
	groups, ok := parseGroups(r.Header)
	if !ok {
		return Human{}, http.StatusUnauthorized
	}
	if !slices.ContainsFunc(groups, func(x string) bool { return slices.Contains(g.AllowedGroups, x) }) {
		return Human{Kind: kind, Subject: h.Subject}, http.StatusForbidden
	}
	h.Name = displayName(r.Header)
	return h, 0
}

// Token is the CSRF token bound to origin, issuer, subject and session.
func (g *Gate) Token(h Human) string {
	m := hmac.New(sha256.New, g.CSRFKey)
	m.Write([]byte("skills-mcp-csrf/v2\x00" + g.Origin + "\x00" + h.Kind + "\x00" + h.Issuer + "\x00" + h.Subject + "\x00" + h.Session))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// ValidWrite checks Origin, Fetch Metadata and the CSRF header.
func (g *Gate) ValidWrite(r *http.Request, h Human) bool {
	o := r.Header.Values("Origin")
	if len(o) != 1 || o[0] != g.Origin {
		return false
	}
	if s := r.Header.Values("Sec-Fetch-Site"); len(s) > 1 || (len(s) == 1 && s[0] != "same-origin") {
		return false
	}
	t := r.Header.Get(CSRFHeader)
	return t != "" && hmac.Equal([]byte(t), []byte(g.Token(h)))
}

// Wrap guards next: identity on every request, no writes from agent
// sessions, CSRF on every other write, and no-store plus security headers on
// every response.
func (g *Gate) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Cache-Control", "no-store")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h, status := g.Check(r)
		switch status {
		case 0:
		case http.StatusForbidden:
			writeError(w, http.StatusForbidden, "group_not_allowed", "This account is not in a group allowed to use skills-mcp.")
			return
		default:
			writeError(w, http.StatusUnauthorized, "authentication_required", "Sign in through the gateway.")
			return
		}
		write := r.Method != http.MethodGet && r.Method != http.MethodHead
		if write && h.Kind == "agent" {
			writeError(w, http.StatusForbidden, "read_only", "An agent's browser session can only read. Make changes through the skills-mcp admin tools.")
			return
		}
		if write && !g.ValidWrite(r, h) {
			writeError(w, http.StatusForbidden, "csrf_failed", "The request failed the CSRF or origin check. Reload the page and try again.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), humanKey{}, h)))
	})
}
