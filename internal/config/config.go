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
}

// Poll intervals per source kind (internal 5m, GitHub 6h).
type Poll struct {
	Internal Duration `yaml:"internal"`
	GitHub   Duration `yaml:"github"`
}

// Browser is the forward-auth gateway browser contract.
type Browser struct {
	Host            string   `yaml:"host"`
	Issuer          string   `yaml:"issuer"`
	TrustedProxyIPs []string `yaml:"trusted_proxy_ips"`
	AllowedGroups   []string `yaml:"allowed_groups"`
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
	if _, err := httpsOrigin(c.PublicOrigin); err != nil {
		errs = append(errs, fmt.Errorf("public_origin: %w", err))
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
	req("browser.host", c.Browser.Host)
	req("browser.issuer", c.Browser.Issuer)
	if len(c.Browser.TrustedProxyIPs) == 0 {
		errs = append(errs, errors.New("browser.trusted_proxy_ips is required"))
	}
	for _, ip := range c.Browser.TrustedProxyIPs {
		if _, err := netip.ParseAddr(ip); err != nil {
			errs = append(errs, fmt.Errorf("browser.trusted_proxy_ips: %q is not an IP address", ip))
		}
	}
	if len(c.Browser.AllowedGroups) == 0 {
		errs = append(errs, errors.New("browser.allowed_groups must list at least one group"))
	}
	for _, g := range c.Browser.AllowedGroups {
		if !groupName.MatchString(g) {
			errs = append(errs, fmt.Errorf("browser.allowed_groups: %q is not a valid group name", g))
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

func httpsOrigin(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return nil, fmt.Errorf("%q must be an https origin", s)
	}
	return u, nil
}
