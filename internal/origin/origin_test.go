package origin

import (
	"strings"
	"testing"
)

const marker = "MARKER-5k"

// public_origin is compared byte for byte with the Origin a browser sends, so
// startup keeps only the browser's serialization and names the replacement.
func TestCanonical(t *testing.T) {
	for in, want := range map[string]string{
		"https://skills.example.com":      "https://skills.example.com",
		"https://skills.example.com/":     "https://skills.example.com",
		"https://skills.example.com:8443": "https://skills.example.com:8443",
		"https://[::ffff:7f00:1]":        "https://[::ffff:7f00:1]",
	} {
		if got, err := Canonical(in); err != nil || got != want {
			t.Errorf("Canonical(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for in, use := range map[string]string{
		"https://Skills.example.com":      "https://skills.example.com",
		"HTTPS://skills.example.com":      "https://skills.example.com",
		"https://skills.example.com:443":  "https://skills.example.com",
		"https://skills.example.com:0443": "https://skills.example.com",
		"https://%73kills.example.com":    "https://skills.example.com",
		"https://0x7f.1":                 "https://127.0.0.1",
		"https://éß.example":             "https://xn--zcat.example",
		"https://İ.example":              "https://xn--i-9bb.example",
	} {
		_, err := Canonical(in)
		if err == nil || !strings.Contains(err.Error(), `use "`+use+`"`) {
			t.Errorf("Canonical(%q) err = %v; want it to name %q", in, err, use)
		}
	}
}

// A refused public_origin never repeats what was configured: it can be a
// pasted URL with credentials, and startup errors reach the container logs.
func TestCanonicalNeverRepeatsTheInput(t *testing.T) {
	for _, in := range []string{
		"http://" + marker + ".example",
		"https://u:" + marker + "@skills.example.com",
		"https://skills.example.com/" + marker,
		"https://skills.example.com?" + marker,
		"https://skills.example.com#" + marker,
		"https://" + marker + "\uff0fx",
		"https://[" + marker,
		"https://[fe80::1%25" + marker + "]",
		"https://skills.example.com:" + marker,
		"https://skills.example.com:４４３",
		marker,
	} {
		_, err := Canonical(in)
		if err == nil {
			t.Errorf("Canonical(%q) accepted", in)
			continue
		}
		if strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), "４") {
			t.Errorf("Canonical(%q) error repeats the input: %v", in, err)
		}
	}
}

// A percent-escaped delimiter is part of an invalid host, not a port: the
// refusal must not suggest https://skills.example.com:8443.
func TestCanonicalEscapedColonSuggestsNoPort(t *testing.T) {
	for _, in := range []string{
		"https://skills.example.com%3A8443",
		"https://skills.example.com%3a8443",
		"https://skills.example.com%2F8443",
		"https://skills.example.com%40x",
	} {
		_, err := Canonical(in)
		if err == nil || strings.Contains(err.Error(), "use ") || strings.Contains(err.Error(), "8443") {
			t.Errorf("Canonical(%q) err = %v; want a refusal with no suggestion", in, err)
		}
	}
}

// Negative controls beside the IPv6 cases: an escaped "[" is not an IPv6
// literal (no bracketed suggestion), and "x443" after "]" is not ":443".
func TestIPv6LookalikesAreRefused(t *testing.T) {
	for _, in := range []string{"https://%5B2001:db8::1%5D", "https://%5b2001:db8::1]", "https://%5B2001:db8%3A%3A1%5D", "https://%5b2001:db8%3a%3a1%5d", "https://[2001:db8%3A%3A1]", "https://[2001:db8%3a%3a1]", "https://[2001:db8::1%5D", "https://[2001:db8::1%5d:443", "https://[2001:db8::1]x443"} {
		_, err := Canonical(in)
		if err == nil || strings.Contains(err.Error(), "use ") || strings.Contains(err.Error(), "2001:db8") {
			t.Errorf("Canonical(%q) err = %v; want a refusal with no suggestion", in, err)
		}
	}
	for _, in := range []string{"%5B2001:db8::1%5D", "%5B2001:db8%3A%3A1%5D", "[2001:db8%3A%3A1]", "[2001:db8::1%5D", "[2001:db8::1]x443", "[2001:db8::1]443", "[2001:db8::1]x"} {
		if got, err := CanonicalHost(in); err == nil {
			t.Errorf("CanonicalHost(%q) = %q; want a refusal", in, got)
		}
	}
}

func TestCanonicalHost(t *testing.T) {
	for in, want := range map[string]string{
		"[2001:db8::1]":              "[2001:db8::1]",
		"2001:db8::1":                "[2001:db8::1]",
		"[2001:DB8::1]:443":          "[2001:db8::1]",
		"[::ffff:192.0.2.2]":    "[::ffff:c000:202]",
		"skills.example.com":      "skills.example.com",
		"SKILLS.example.com":      "skills.example.com",
		"skills.example.com:443":  "skills.example.com",
		"skills.example.com:8443": "skills.example.com",
	} {
		if got, err := CanonicalHost(in); err != nil || got != want {
			t.Errorf("CanonicalHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", marker + "/x", marker + "@x", "skills.example.com:" + marker, "skills.example.com%3A8443", "[fe80::1%eth0]", "fe80::1%eth0", "[" + marker + "]"} {
		_, err := CanonicalHost(in)
		if err == nil || strings.Contains(err.Error(), marker) {
			t.Errorf("CanonicalHost(%q) err = %v; want a refusal without the input", in, err)
		}
	}
}

// browser.host must name public_origin's host even when public_origin has a
// non-default port: HostOf drops the port, as CanonicalHost does.
func TestHostOfDropsThePort(t *testing.T) {
	for in, want := range map[string]string{
		"https://skills.example.com":      "skills.example.com",
		"https://skills.example.com:8443": "skills.example.com",
		"https://[::1]:8443":             "[::1]",
	} {
		if got := HostOf(in); got != want {
			t.Errorf("HostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrustedProxy(t *testing.T) {
	for in, want := range map[string]string{"192.0.2.2": "192.0.2.2", "::ffff:192.0.2.2": "192.0.2.2", "2001:db8::2": "2001:db8::2"} {
		if got, err := TrustedProxy(in); err != nil || got.String() != want {
			t.Errorf("TrustedProxy(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	// A zone is refused before Unmap would drop it; a CIDR or a listen
	// wildcard is not a socket peer.
	for _, in := range []string{"fe80::1%eth0", "::ffff:192.0.2.2%eth0", "192.0.2.0/24", "0.0.0.0", "::", "::ffff:0.0.0.0", marker, ""} {
		_, err := TrustedProxy(in)
		if err == nil || strings.Contains(err.Error(), marker) {
			t.Errorf("TrustedProxy(%q) err = %v; want a refusal without the input", in, err)
		}
	}
}
