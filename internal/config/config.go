// Package config loads skills-mcp's configuration: one YAML file that Kalip
// installs before the service starts. Every key is required unless marked
// optional below; any missing or invalid value stops startup.
package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
	"github.com/carlos-sarmiento/skills-mcp/internal/origin"
	"gopkg.in/yaml.v3"
)

// File is the top level of the Kalip file.
type File struct {
	SkillsMCP *Config `yaml:"skills_mcp"`
}

// Config is the skills_mcp block.
type Config struct {
	Listen       string `yaml:"listen"`
	PublicOrigin string `yaml:"public_origin"`
	DataDir      string `yaml:"data_dir"`
	CacheDir     string `yaml:"cache_dir"`
	// TokenKey encrypts source tokens at rest: base64 of 32 random bytes,
	// from the SOPS overlay.
	TokenKey string `yaml:"token_key"`
	// CSRFKey signs browser CSRF tokens: base64 of 32 random bytes (SOPS).
	CSRFKey string `yaml:"csrf_key"`
	// InternalHosts are the git hosts allowed for internal sources.
	InternalHosts []string                 `yaml:"internal_hosts"`
	Poll          Poll                     `yaml:"poll"`
	Browser       Browser                  `yaml:"browser"`
	Scan          Scan                     `yaml:"scan"`
	Herald        Herald                   `yaml:"herald"`
	Nebartva      *nebartvaresource.Config `yaml:"nebartva"`

	// proxies and origin are the validated forms of the fields above, filled by
	// validate() and read through TrustedProxies and CanonicalOrigin. They are
	// unexported so no YAML key can reach them.
	proxies []netip.Addr
	origin  string
}

// Poll intervals per source kind (internal 5m, GitHub 6h).
type Poll struct {
	Internal Duration `yaml:"internal"`
	GitHub   Duration `yaml:"github"`
}

// Browser is the forward-auth gateway browser contract.
type Browser struct {
	// InstructionAdmins is the allow list for every /api/segments*,
	// /api/compositions* and /api/instructions* route (D25). Each entry is one
	// gateway identity: the issuer the gateway asserts plus the subject it
	// carries. The list is required and may not be empty, so the instruction
	// surface can never come up open; typically this is the owner alone.
	InstructionAdmins []InstructionAdmin `yaml:"instruction_admins"`
	// Host is retained for compatibility with deployed configuration and is still
	// validated: it must name the host public_origin carries. It no longer accepts
	// or refuses a request: behind the reverse proxy the trusted proxy socket peer is the
	// whole trust boundary, and a Host comparison only adds aliases, internal
	// names and ports as failure modes without adding any trust.
	Host            string   `yaml:"host"`
	Issuer          string   `yaml:"issuer"`
	TrustedProxyIPs []string `yaml:"trusted_proxy_ips"`
	AllowedGroups   []string `yaml:"allowed_groups"`
}

// InstructionAdmin is one (issuer, subject) pair allowed to edit composed
// agent instructions (D25).
type InstructionAdmin struct {
	Issuer  string `yaml:"issuer"`
	Subject string `yaml:"subject"`
}

// Scan is the the model gateway (OpenAI-compatible) client used to review GitHub skills.
type Scan struct {
	BaseURL string   `yaml:"base_url"`
	APIKey  string   `yaml:"api_key"`
	Model   string   `yaml:"model"`
	Timeout Duration `yaml:"timeout"`
}

// Herald is the provider client for flag events.
type Herald struct {
	BaseURL string `yaml:"base_url"`
	Token   string `yaml:"token"`
}

// Duration is a YAML unit string such as "5m" or "6h".
type Duration struct{ time.Duration }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return fmt.Errorf("duration must be a string like \"5m\"")
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("duration %q: %w", s, err)
	}
	d.Duration = v
	return nil
}

var groupName = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// Load reads, decodes (unknown keys rejected) and validates path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(raw)
}

// Parse decodes and validates raw YAML.
func Parse(raw []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if f.SkillsMCP == nil {
		return nil, errors.New("config: skills_mcp block is required")
	}
	if err := f.SkillsMCP.validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return f.SkillsMCP, nil
}

func (c *Config) validate() error {
	var errs []error
	req := func(name, v string) {
		if strings.TrimSpace(v) == "" {
			errs = append(errs, fmt.Errorf("%s is required", name))
		}
	}
	req("listen", c.Listen)
	req("data_dir", c.DataDir)
	req("cache_dir", c.CacheDir)
	// public_origin is compared byte-for-byte with the Origin header a browser or
	// MCP client sends, so startup accepts only the one spelling a browser emits
	// and stores it in that serialization (slashless). The configured value is
	// never echoed back: it can be a pasted URL holding credentials, and startup
	// errors reach the container logs.
	canonical, cerr := origin.Canonical(c.PublicOrigin)
	if cerr != nil {
		errs = append(errs, cerr)
	} else {
		c.origin = canonical
		c.PublicOrigin = canonical
	}
	if k, err := base64.StdEncoding.DecodeString(c.TokenKey); err != nil || len(k) != 32 {
		errs = append(errs, errors.New("token_key must be base64 of exactly 32 bytes"))
	}
	if k, err := base64.StdEncoding.DecodeString(c.CSRFKey); err != nil || len(k) != 32 {
		errs = append(errs, errors.New("csrf_key must be base64 of exactly 32 bytes"))
	}
	if len(c.InternalHosts) == 0 {
		errs = append(errs, errors.New("internal_hosts must list at least one host"))
	}
	for _, h := range c.InternalHosts {
		if h == "" || strings.ContainsAny(h, "/:@ ") {
			errs = append(errs, fmt.Errorf("internal_hosts: %q is not a host name", h))
		}
	}
	if c.Poll.Internal.Duration < time.Minute {
		errs = append(errs, errors.New("poll.internal must be at least 1m"))
	}
	if c.Poll.GitHub.Duration < time.Minute {
		errs = append(errs, errors.New("poll.github must be at least 1m"))
	}
	if len(c.Browser.TrustedProxyIPs) == 0 {
		errs = append(errs, errors.New("browser.trusted_proxy_ips is required"))
	}
	for _, ip := range c.Browser.TrustedProxyIPs {
		// A zoned entry is refused before Unmap, which would drop the zone and
		// leave an entry that silently never matches a peer; a zoneless
		// IPv4-mapped entry is accepted and stored unmapped.
		addr, err := origin.TrustedProxy(ip)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		c.proxies = append(c.proxies, addr)
	}
	// browser.host no longer admits a request, but it stays required and is
	// validated against public_origin's host in the same browser serialization,
	// so both keys name one host and no typo hides behind an unused field.
	req("browser.host", c.Browser.Host)
	if strings.TrimSpace(c.Browser.Host) != "" && c.origin != "" {
		host, err := origin.CanonicalHost(c.Browser.Host)
		if err != nil {
			errs = append(errs, err)
		} else if host != origin.HostOf(c.origin) {
			errs = append(errs, errors.New("browser.host: must be the host of public_origin"))
		}
	}
	req("browser.issuer", c.Browser.Issuer)
	if len(c.Browser.AllowedGroups) == 0 {
		errs = append(errs, errors.New("browser.allowed_groups must list at least one group"))
	}
	for _, g := range c.Browser.AllowedGroups {
		if !groupName.MatchString(g) {
			errs = append(errs, fmt.Errorf("browser.allowed_groups: %q is not a valid group name", g))
		}
	}
	// D25: the instruction surface is owner-only, so it needs an explicit
	// allow list. An empty or missing list stops startup rather than leaving
	// the routes open to everyone in allowed_groups.
	if len(c.Browser.InstructionAdmins) == 0 {
		errs = append(errs, errors.New("browser.instruction_admins must list at least one {issuer, subject}"))
	}
	seenAdmin := map[string]bool{}
	for _, a := range c.Browser.InstructionAdmins {
		if !httpsURL(a.Issuer) {
			errs = append(errs, fmt.Errorf("browser.instruction_admins: issuer %q must be an https URL", a.Issuer))
		}
		// The gate admits a human only when the gateway's issuer header equals
		// browser.issuer, so an entry naming any other issuer can never match a
		// session. Reject it here rather than ship a list that reads like access
		// control and is dead.
		if a.Issuer != c.Browser.Issuer {
			errs = append(errs, fmt.Errorf("browser.instruction_admins: issuer %q must equal browser.issuer (%s), or the entry can never match a session", a.Issuer, c.Browser.Issuer))
		}
		if a.Subject == "" || !groupName.MatchString(a.Subject) {
			errs = append(errs, fmt.Errorf("browser.instruction_admins: subject %q is not a valid subject", a.Subject))
		}
		k := a.Issuer + "\x00" + a.Subject
		if seenAdmin[k] {
			errs = append(errs, fmt.Errorf("browser.instruction_admins: %s is listed twice", a.Subject))
		}
		seenAdmin[k] = true
	}
	if !httpsURL(c.Scan.BaseURL) {
		errs = append(errs, errors.New("scan.base_url must be an https URL"))
	}
	req("scan.api_key", c.Scan.APIKey)
	req("scan.model", c.Scan.Model)
	if c.Scan.Timeout.Duration <= 0 {
		errs = append(errs, errors.New("scan.timeout is required"))
	}
	if !httpsURL(c.Herald.BaseURL) {
		errs = append(errs, errors.New("herald.base_url must be an https URL"))
	}
	req("herald.token", c.Herald.Token)
	if c.Nebartva == nil {
		errs = append(errs, errors.New("nebartva block is required"))
	}
	return errors.Join(errs...)
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.RawQuery == "" && u.Fragment == ""
}

// TrustedProxies is the validated browser.trusted_proxy_ips set: exact proxy
// socket peers, IPv4-mapped entries already unmapped and no zone IDs. Valid
// configuration always lists at least one; an empty list admits nobody.
func (c *Config) TrustedProxies() []netip.Addr { return c.proxies }

// CanonicalOrigin is public_origin in the one serialization a browser sends:
// lowercase host, no default :443, no trailing slash. It is the only value an
// Origin header is ever compared against, byte-for-byte.
func (c *Config) CanonicalOrigin() string { return c.origin }
