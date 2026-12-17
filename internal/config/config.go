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
	"slices"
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

// Browser is the forward-auth gateway's identity-header contract. The
// gateway (Authelia, Authentik, oauth2-proxy, ...) signs the user in and sets
// the identity headers; skills-mcp trusts them only from TrustedProxyIPs.
type Browser struct {
	// InstructionAdminGroups are the gateway groups allowed on every
	// /api/segments*, /api/compositions* and /api/instructions* route.
	// Access is by group, never by subject. The list is
	// required and may not be empty, so the instruction surface can never come
	// up open to everyone in allowed_groups.
	InstructionAdminGroups []string `yaml:"instruction_admin_groups"`
	TrustedProxyIPs        []string `yaml:"trusted_proxy_ips"`
	AllowedGroups          []string `yaml:"allowed_groups"`
	// Headers is optional; each unset name takes its default.
	Headers BrowserHeaders `yaml:"headers"`
}

// BrowserHeaders names the identity headers. User and Groups must be on every
// request; Email and Name are read when present, and "none" turns either off.
type BrowserHeaders struct {
	User           string `yaml:"user"`            // default Remote-User
	Email          string `yaml:"email"`           // default Remote-Email
	Name           string `yaml:"name"`            // default Remote-Name
	Groups         string `yaml:"groups"`          // default Remote-Groups
	GroupSeparator string `yaml:"group_separator"` // default ","
}

// Scan is the model gateway (OpenAI-compatible) client used to review GitHub skills.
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

var (
	groupName  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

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
	hd := &c.Browser.Headers
	for _, f := range []struct {
		key string
		v   *string
		def string
	}{{"user", &hd.User, "Remote-User"}, {"email", &hd.Email, "Remote-Email"}, {"name", &hd.Name, "Remote-Name"}, {"groups", &hd.Groups, "Remote-Groups"}} {
		optional := f.key == "email" || f.key == "name"
		switch {
		case *f.v == "":
			*f.v = f.def
		case *f.v == "none" && optional:
			*f.v = ""
		case *f.v == "none":
			errs = append(errs, fmt.Errorf("browser.headers.%s cannot be none", f.key))
		case !headerName.MatchString(*f.v):
			// Startup errors reach the logs, so the value is not repeated.
			errs = append(errs, fmt.Errorf("browser.headers.%s is not a header name", f.key))
		}
	}
	switch hd.GroupSeparator {
	case "":
		hd.GroupSeparator = ","
	case ",", "|", ";", " ":
	default:
		errs = append(errs, errors.New("browser.headers.group_separator must be one of , | ; or a space"))
	}
	if len(c.Browser.AllowedGroups) == 0 {
		errs = append(errs, errors.New("browser.allowed_groups must list at least one group"))
	}
	for _, g := range c.Browser.AllowedGroups {
		if !groupName.MatchString(g) {
			errs = append(errs, fmt.Errorf("browser.allowed_groups: %q is not a valid group name", g))
		}
	}
	// The instruction surface is narrower than the admin UI, so it needs
	// its own groups. An empty or missing list stops startup rather than
	// leaving the routes open to everyone in allowed_groups.
	if len(c.Browser.InstructionAdminGroups) == 0 {
		errs = append(errs, errors.New("browser.instruction_admin_groups must list at least one group"))
	}
	for i, g := range c.Browser.InstructionAdminGroups {
		if !groupName.MatchString(g) {
			errs = append(errs, fmt.Errorf("browser.instruction_admin_groups: %q is not a valid group name", g))
		} else if slices.Contains(c.Browser.InstructionAdminGroups[:i], g) {
			errs = append(errs, fmt.Errorf("browser.instruction_admin_groups: %q is listed twice", g))
		}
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
