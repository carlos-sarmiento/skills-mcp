package config

import (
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
    host: skills.example.com
    issuer: https://id.example.com
    trusted_proxy_ips: [192.0.2.2]
    allowed_groups: [admins]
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
}

func TestParseRejects(t *testing.T) {
	cases := map[string][2]string{
		"unknown key":    {"  listen: 0.0.0.0:8700\n", "  listen: 0.0.0.0:8700\n  bogus: 1\n"},
		"bad token key":  {"token_key: AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", "token_key: c2hvcnQ="},
		"http origin":    {"public_origin: https://skills.example.com", "public_origin: http://skills.example.com"},
		"no groups":      {"allowed_groups: [admins]", "allowed_groups: []"},
		"bad group":      {"allowed_groups: [admins]", "allowed_groups: [\"a b\"]"},
		"bad proxy ip":   {"trusted_proxy_ips: [192.0.2.2]", "trusted_proxy_ips: [proxy]"},
		"short poll":     {"internal: 5m", "internal: 10s"},
		"bad duration":   {"github: 6h", "github: soon"},
		"missing model":  {"model: claude-test", "model: \"\""},
		"http scan url":  {"base_url: https://llm.example.com/v1", "base_url: http://llm.example.com/v1"},
		"missing herald": {"token: test-token", "token: \"\""},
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
