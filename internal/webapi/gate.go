// Package webapi is the browser side: the admin UI (embedded static files)
// and its JSON API under /api, behind a forward-auth gateway (configurable
// identity headers from a trusted proxy, allowed groups, CSRF).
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

// Headers names the forward-auth gateway's identity headers. An empty Email
// or Name is not read. GroupSeparator splits the groups header.
type Headers struct {
	User, Email, Name, Groups string
	GroupSeparator            string
}

// DefaultHeaders are the names Authelia sends.
var DefaultHeaders = Headers{User: "Remote-User", Email: "Remote-Email", Name: "Remote-Name", Groups: "Remote-Groups", GroupSeparator: ","}

// Gate checks the gateway identity of browser requests. The browser surface
// is for people only: agents use the MCP endpoints with Nebartva attestations
// and never reach the admin UI.
type Gate struct {
	Headers       Headers
	Origin        string
	Proxies       []netip.Addr
	AllowedGroups []string
	CSRFKey       []byte
	// InstructionAdminGroups are the gateway groups allowed on the composed
	// instruction routes. Access is by group, never by subject. It is
	// required by config, so an empty list here means a caller built a Gate
	// by hand: IsInstructionAdmin admits nobody in that case.
	InstructionAdminGroups []string
}

// IsInstructionAdmin reports whether h may use the instruction routes: a
// person who carries at least one of the instruction admin groups. Check has
// already admitted h through allowed_groups, so this only narrows that set.
func (g *Gate) IsInstructionAdmin(h Human) bool {
	if h.Subject == "" {
		return false
	}
	return slices.ContainsFunc(h.Groups, func(x string) bool { return slices.Contains(g.InstructionAdminGroups, x) })
}

// Human is a browser user verified by the gateway.
type Human struct {
	Subject, Email, Name string
	// Groups are the gateway groups the request carried, already validated.
	Groups []string
}

// Principal is the audit identity: "human:<sub>".
func (h Human) Principal() string {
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

func parseGroups(h http.Header, name, sep string) ([]string, bool) {
	if sep == "" {
		sep = ","
	}
	v := h.Values(name)
	if len(v) != 1 || len(v[0]) > 4096 {
		return nil, false
	}
	if strings.TrimSpace(v[0]) == "" {
		return []string{}, true
	}
	gs := strings.Split(v[0], sep)
	if len(gs) > 32 {
		return nil, false
	}
	out := make([]string, 0, len(gs))
	for _, g := range gs {
		g = strings.TrimSpace(g)
		if !groupName.MatchString(g) {
			return nil, false
		}
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out, true
}

func displayName(h http.Header, name string) string {
	v := h.Values(name)
	if len(v) != 1 || len(v[0]) > 256 {
		return ""
	}
	// Plain UTF-8 ("Alice Smith") or percent-encoded, as gateways differ.
	n := v[0]
	if strings.Contains(n, "%") {
		if u, err := url.PathUnescape(n); err == nil {
			n = u
		}
	}
	if n == "" || !utf8.ValidString(n) || n != strings.TrimSpace(n) {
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
	h := Human{Subject: single(r.Header, g.Headers.User)}
	if h.Subject == "" {
		return Human{}, http.StatusUnauthorized
	}
	if g.Headers.Email != "" {
		h.Email = single(r.Header, g.Headers.Email)
	}
	groups, ok := parseGroups(r.Header, g.Headers.Groups, g.Headers.GroupSeparator)
	if !ok {
		return Human{}, http.StatusUnauthorized
	}
	if !slices.ContainsFunc(groups, func(x string) bool { return slices.Contains(g.AllowedGroups, x) }) {
		return Human{Subject: h.Subject}, http.StatusForbidden
	}
	if g.Headers.Name != "" {
		h.Name = displayName(r.Header, g.Headers.Name)
	}
	h.Groups = groups
	return h, 0
}

// Token is the CSRF token bound to origin and subject.
func (g *Gate) Token(h Human) string {
	m := hmac.New(sha256.New, g.CSRFKey)
	m.Write([]byte("skills-mcp-csrf/v3\x00" + g.Origin + "\x00" + h.Subject))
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

// Wrap guards next: identity on every request, CSRF on every write, and no-store plus security headers on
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
		if write && !g.ValidWrite(r, h) {
			writeError(w, http.StatusForbidden, "csrf_failed", "The request failed the CSRF or origin check. Reload the page and try again.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), humanKey{}, h)))
	})
}
