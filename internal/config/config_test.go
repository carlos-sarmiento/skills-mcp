package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const valid = `
skills_mcp:
  listen: 0.0.0.0:8700
  public_origin: https://skills.example.com
  data_dir: /var/lib/skills-mcp
  cache_dir: /var/cache/skills-mcp
  token_key: AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=
  csrf_key: HyAhIiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4=
  internal_hosts: [git.example.com]
  poll:
    internal: 5m
    github: 6h
  browser:
    trusted_proxy_ips: [192.0.2.2]
    allowed_groups: [admins]
    instruction_admin_groups: [instruction-admins]
  scan:
    base_url: https://llm.example.com/v1
    api_key: test-key
    model: claude-test
    timeout: 120s
  herald:
    base_url: https://events.example.com
    token: test-token
  nebartva:
    authority_url: https://nebartva.example.com
    service_id: skills-mcp
    service_token: test-service-token-0123456789abcdefghij
    validation_token: test-validation-token-0123456789abcdefg
`

func TestParseValid(t *testing.T) {
	c, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if c.Poll.Internal.Duration != 5*time.Minute || c.Poll.GitHub.Duration != 6*time.Hour {
		t.Fatalf("poll = %v %v", c.Poll.Internal, c.Poll.GitHub)
	}
	if c.Nebartva == nil || c.Nebartva.ServiceID != "skills-mcp" {
		t.Fatal("nebartva block not decoded")
	}
	if h := c.Browser.Headers; h != (BrowserHeaders{User: "Remote-User", Email: "Remote-Email", Name: "Remote-Name", Groups: "Remote-Groups", GroupSeparator: ","}) {
		t.Fatalf("default headers = %+v", h)
	}
	if len(c.Browser.InstructionAdminGroups) != 1 || c.Browser.InstructionAdminGroups[0] != "instruction-admins" {
		t.Fatalf("instruction_admin_groups = %+v", c.Browser.InstructionAdminGroups)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string][2]string{
		"unknown key":        {"  listen: 0.0.0.0:8700\n", "  listen: 0.0.0.0:8700\n  bogus: 1\n"},
		"bad token key":      {"token_key: AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", "token_key: c2hvcnQ="},
		"http origin":        {"public_origin: https://skills.example.com", "public_origin: http://skills.example.com"},
		"no groups":          {"allowed_groups: [admins]", "allowed_groups: []"},
		"no admin groups":    {"    instruction_admin_groups: [instruction-admins]\n", ""},
		"empty admin groups": {"instruction_admin_groups: [instruction-admins]", "instruction_admin_groups: []"},
		"bad admin group":    {"instruction_admin_groups: [instruction-admins]", "instruction_admin_groups: [\"a b\"]"},
		"dup admin group":    {"instruction_admin_groups: [instruction-admins]", "instruction_admin_groups: [instruction-admins, instruction-admins]"},
		// The old subject allowlist is gone; KnownFields
		// rejects it rather than silently ignoring it.
		"old subject list": {"    instruction_admin_groups: [instruction-admins]\n", "    instruction_admin_groups: [instruction-admins]\n    instruction_admins:\n      - {issuer: https://id.example.com, subject: carlos}\n"},
		"bad group":        {"allowed_groups: [admins]", "allowed_groups: [\"a b\"]"},
		"bad proxy ip":     {"trusted_proxy_ips: [192.0.2.2]", "trusted_proxy_ips: [proxy]"},
		"short poll":       {"internal: 5m", "internal: 10s"},
		"bad duration":     {"github: 6h", "github: soon"},
		"missing model":    {"model: claude-test", "model: \"\""},
		"http scan url":    {"base_url: https://llm.example.com/v1", "base_url: http://llm.example.com/v1"},
		"missing herald":   {"token: test-token", "token: \"\""},
		"old issuer key":   {"allowed_groups: [admins]", "allowed_groups: [admins]\n    issuer: https://id.example.com"},
		"old host key":     {"allowed_groups: [admins]", "allowed_groups: [admins]\n    host: skills.example.com"},
		"bad header name":  {"allowed_groups: [admins]", "allowed_groups: [admins]\n    headers: {user: \"X User\"}"},
		"user none":        {"allowed_groups: [admins]", "allowed_groups: [admins]\n    headers: {user: none}"},
		"groups none":      {"allowed_groups: [admins]", "allowed_groups: [admins]\n    headers: {groups: none}"},
		"bad separator":    {"allowed_groups: [admins]", "allowed_groups: [admins]\n    headers: {group_separator: \"/\"}"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			raw := strings.Replace(valid, c[0], c[1], 1)
			if raw == valid {
				t.Fatalf("replacement %q not found", c[0])
			}
			if _, err := Parse([]byte(raw)); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
	if _, err := Parse([]byte("other: {}\n")); err == nil {
		t.Fatal("accepted file without skills_mcp")
	}
}

// browser.headers renames every identity header; "none" turns email and name
// off.
func TestBrowserHeaders(t *testing.T) {
	raw := strings.Replace(valid, "allowed_groups: [admins]", "allowed_groups: [admins]\n    headers: {user: X-Forwarded-User, email: none, name: none, groups: X-Forwarded-Groups, group_separator: \"|\"}", 1)
	c, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Browser.Headers; h != (BrowserHeaders{User: "X-Forwarded-User", Groups: "X-Forwarded-Groups", GroupSeparator: "|"}) {
		t.Fatalf("headers = %+v", h)
	}
}

// A complete configuration for an IPv6 public_origin loads.
func TestIPv6PublicOriginLoads(t *testing.T) {
	raw := strings.Replace(valid, "public_origin: https://skills.example.com", "public_origin: https://[2001:db8::1]", 1)
	c, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if c.CanonicalOrigin() != "https://[2001:db8::1]" {
		t.Errorf("CanonicalOrigin = %q", c.CanonicalOrigin())
	}
}

// Negative control beside TestIPv6PublicOriginLoads: an escaped "[" never
// yields an IPv6 suggestion.
func TestIPv6LookalikesDoNotLoad(t *testing.T) {
	for _, origin := range []string{"https://%5B2001:db8::1%5D", "https://%5B2001:db8%3A%3A1%5D", "https://[2001:db8%3A%3A1]", "https://[2001:db8::1%5D"} {
		escaped := strings.Replace(valid, "public_origin: https://skills.example.com", "public_origin: "+origin, 1)
		if _, err := Parse([]byte(escaped)); err == nil || strings.Contains(err.Error(), "2001:db8") || strings.Contains(err.Error(), "use ") {
			t.Errorf("escaped %s: err = %v; want a refusal with no IPv6 suggestion", origin, err)
		}
	}
}

// An escaped ":" is not a port: startup refuses it and suggests nothing.
func TestEscapedColonInPublicOriginSuggestsNoPort(t *testing.T) {
	raw := strings.Replace(valid, "public_origin: https://skills.example.com", "public_origin: https://skills.example.com%3A8443", 1)
	_, err := Parse([]byte(raw))
	if err == nil || strings.Contains(err.Error(), "8443") || strings.Contains(err.Error(), "use ") {
		t.Fatalf("err = %v; want a refusal with no suggested port", err)
	}
}

func TestValidatedProxiesAndOrigin(t *testing.T) {
	raw := strings.Replace(valid, "trusted_proxy_ips: [192.0.2.2]", "trusted_proxy_ips: [\"::ffff:192.0.2.2\", 2001:db8::2]", 1)
	raw = strings.Replace(raw, "public_origin: https://skills.example.com", "public_origin: https://skills.example.com/", 1)
	c, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(c.TrustedProxies()); got != "[192.0.2.2 2001:db8::2]" {
		t.Errorf("TrustedProxies = %s", got)
	}
	if c.CanonicalOrigin() != "https://skills.example.com" {
		t.Errorf("CanonicalOrigin = %q", c.CanonicalOrigin())
	}
}

// Startup errors reach the container logs, so they never repeat a value.
func TestConfigErrorsNeverRepeatTheValue(t *testing.T) {
	const marker = "MARKER-5k"
	for name, c := range map[string][2]string{
		"origin":   {"public_origin: https://skills.example.com", "public_origin: https://u:" + marker + "@skills.example.com"},
		"origin 2": {"public_origin: https://skills.example.com", "public_origin: \"https://" + marker + "\\uff0fx\""},
		"header":   {"allowed_groups: [admins]", "allowed_groups: [admins]\n    headers: {user: \"" + marker + " x\"}"},
		"proxy":    {"trusted_proxy_ips: [192.0.2.2]", "trusted_proxy_ips: [" + marker + "]"},
		"zone":     {"trusted_proxy_ips: [192.0.2.2]", "trusted_proxy_ips: [\"fe80::1%" + marker + "\"]"},
	} {
		raw := strings.Replace(valid, c[0], c[1], 1)
		if raw == valid {
			t.Fatalf("%s: replacement not found", name)
		}
		_, err := Parse([]byte(raw))
		if err == nil || strings.Contains(err.Error(), marker) {
			t.Errorf("%s: err = %v; want a refusal without the value", name, err)
		}
	}
}
