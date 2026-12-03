package origin

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// Canonical accepts only the one spelling every Origin comparison in this
// service uses, and returns it: the serialization a browser puts in an Origin
// header. It is the reviewed WHATWG browser origin parser (Browser, ported from
// Nebartva's BrowserOrigin) plus
// the checks this service needs on operator configuration, so the configured
// public_origin and the header a browser sends can be compared byte-for-byte
// with no normalisation of the request. A configuration that is a valid origin
// but spelled differently (uppercase host, a default :443, a percent-escaped
// host, a shortened or hexadecimal IPv4, an IPv4-mapped IPv6, a trailing slash)
// is refused with the exact serialization to configure. A spelling no browser
// could ever send (an IPv6 zone ID, a non-ASCII host whose Punycode form cannot
// be computed, an underscore in an IPv4) is refused with no suggestion, because
// suggesting a value the operator could not put in an Origin header would be a
// lie. Request headers are never normalised, so this check and the comparators
// cannot drift apart.
func Canonical(raw string) (string, error) {
	const bad = "public_origin must be an HTTPS origin"
	// The host is recovered from the configured string by hand: net/url either
	// rejects or hides a percent-escaped host, so it cannot show the spelling an
	// operator actually wrote. The WHATWG host parser percent-decodes the host
	// before judging it, so the decoded form is what the reviewed parser sees.
	sep := strings.Index(raw, "://")
	if sep < 0 || !strings.EqualFold(raw[:sep], "https") {
		return "", errors.New(bad)
	}
	rest := raw[sep+len("://"):]
	hostEnd := len(rest)
	for i := 0; i < len(rest); i++ {
		if rest[i] == '/' || rest[i] == '?' || rest[i] == '#' {
			hostEnd = i
			break
		}
	}
	authority := rest[:hostEnd]
	// Userinfo is refused before the authority is split, so no part of a pasted
	// credential can be mistaken for the host or port and copied into a
	// suggestion. The error names nothing from the configured value.
	if strings.Contains(authority, "@") {
		return "", errors.New("public_origin: an origin carries no credentials")
	}
	hostPart, port := SplitHostPort(authority)
	// Suggestions are built only from a validated host and a numeric port.
	// The port must follow a ":" (an IPv6 host's "]x443" is not a port).
	if port != "" && (port[0] != ':' || len(port) < 2 || len(port) > 6 || strings.Trim(port[1:], "0123456789") != "") {
		return "", errors.New(bad)
	}
	// Literal IPv6 is split from DNS before anything is unescaped, as the
	// WHATWG host parser does: a host that opens with a literal "[" is an IPv6
	// address and is judged by the IPv6 parser as written. An IPv6 literal
	// never holds an escape (a "%" there is an encoded colon or bracket, or a
	// zone ID a browser never sends), so any "%" refuses it with no suggestion.
	literal := strings.HasPrefix(hostPart, "[")
	if literal && strings.Contains(hostPart, "%") {
		return "", errors.New(bad)
	}
	// Percent-decode first, then lowercase only an all-ASCII host. Lowercasing
	// the escaped form first is wrong in both directions: Go's ToLower maps
	// U+0130 LATIN CAPITAL LETTER I WITH DOT ABOVE to ASCII "i", so
	// https://İstanbul.example would be read as https://istanbul.example and
	// suggested back as the wrong host, and ToLower also folds bytes that
	// percent-decoding is about to produce. Case folding of a non-ASCII host is
	// IDNA's own job (UTS #46 does it), so the decoded form goes to the
	// converter untouched.
	host, e := url.PathUnescape(hostPart)
	if e != nil {
		return "", errors.New(bad)
	}
	if isASCII(host) {
		host = strings.ToLower(host)
	}
	// A host with no literal "[" is a domain: an escaped bracket
	// (https://%5B2001:db8%3A%3A1%5D) decodes to "[" and ":", forbidden domain
	// code points, and is refused below with no suggestion, never read as the
	// IPv6 literal it decodes to.
	// A delimiter that only appears after percent-decoding (an escaped ":",
	// "/", "@" and the other WHATWG forbidden domain code points) makes the
	// host invalid: a browser's host parser fails on it. It is refused with no
	// suggestion, because splitting the decoded text would invent a port (or a
	// path) the operator never configured as one.
	if !literal && strings.ContainsFunc(host, forbiddenDomainCodePoint) {
		return "", errors.New(bad)
	}
	// A non-ASCII host is a different origin from its Punycode form: a browser
	// sends the A-label, so only that spelling can ever match a received Origin
	// header, and the operator has to configure it. Name the A-label when every
	// IDNA implementation agrees on it, and otherwise say only that Punycode is
	// needed, with no suggestion. Go's converter follows UTS #46 and punycodes an
	// emoji host happily, while an IDNA 2008 converter such as Python's idna
	// refuses the same name; those labels are exactly where the four resource-SDK
	// languages diverge, so naming one implementation's answer would suggest a
	// value the others reject. A label this converter itself refuses, such as a
	// "DIGIT ONE FULL STOP", reaches the same refusal with no suggestion.
	if !isASCII(host) {
		if !literal {
			// The suggestion must itself load: the A-label and port go through
			// Browser, and only its canonical result is named (so :443
			// is dropped and an impossible port yields no suggestion).
			if ascii, ae := idna.Lookup.ToASCII(host); ae == nil && ascii != "" && isASCII(ascii) && ascii == strings.ToLower(ascii) && idnaConsensus(host) {
				if suggestion, ok := Browser("https://" + ascii + port); ok {
					return "", fmt.Errorf("public_origin: a non-ASCII host must be written in Punycode (A-label): use %q", suggestion)
				}
			}
		}
		return "", errors.New("public_origin: a non-ASCII host must be written in Punycode (A-label); skills-mcp cannot compute it for this name")
	}
	canonical, ok := Browser("https://" + host + port)
	if !ok {
		return "", errors.New(bad)
	}
	if one := strings.TrimSuffix(raw, "/"); one != canonical {
		return "", fmt.Errorf("public_origin must be the browser's origin serialization: use %q", canonical)
	}
	return canonical, nil
}

// SplitHostPort separates an authority into its host and its port (the
// port keeps its leading colon, or is empty). It is bracket-aware so an IPv6
// literal is never split on a colon that belongs to the address.
func SplitHostPort(authority string) (host, port string) {
	if strings.HasPrefix(authority, "[") {
		if j := strings.Index(authority, "]"); j >= 0 {
			return authority[:j+1], authority[j+1:]
		}
		return authority, ""
	}
	if i := strings.LastIndex(authority, ":"); i >= 0 {
		return authority[:i], authority[i:]
	}
	return authority, ""
}

// Browser reports the serialization a browser emits in an Origin header
// for an HTTPS origin given as a URL, following the WHATWG URL host parser and
// serializer: "https://", then the host, then the port only when it is not 443,
// and no path. An IPv4 host in any form a browser accepts (shortened, octal,
// hex, a trailing dot) becomes dotted decimal; an IPv6 host becomes lowercase
// compressed hex in brackets, including IPv4-mapped addresses (never dotted);
// a DNS name is lowercased and keeps a trailing dot, because the absolute name
// is a different origin from the relative one. Startup validation requires
// public_origin to equal this (ignoring one trailing "/"), so the configuration
// and the MCP Origin comparison agree on one spelling.
//
// Ported from the reviewed Nebartva implementation
// (Nebartva's internal/config.BrowserOrigin) so services that share it refuse
// the same spellings.
func Browser(raw string) (string, bool) {
	origin, err := url.Parse(raw)
	if err != nil || origin.Scheme != "https" || origin.Opaque != "" || origin.User != nil ||
		(origin.Path != "" && origin.Path != "/") || origin.RawPath != "" || origin.RawQuery != "" || origin.ForceQuery ||
		origin.Fragment != "" || origin.Hostname() == "" {
		return "", false
	}
	host, ok := Host(origin.Hostname())
	if !ok {
		return "", false
	}
	// A browser reads the port as a decimal number, so leading zeros are not
	// part of the origin it emits ("08443" is 8443) and an empty port is the
	// default. Startup validation then refuses those spellings by naming this
	// serialization, rather than with a generic error.
	if port := origin.Port(); port != "" {
		digits := strings.TrimLeft(port, "0")
		if digits == "" {
			digits = "0"
		}
		number, err := strconv.Atoi(digits)
		if strings.Trim(port, "0123456789") != "" || len(digits) > 5 || err != nil || number < 1 || number > 65535 {
			return "", false
		}
		if number != 443 {
			host += ":" + strconv.Itoa(number)
		}
	}
	return "https://" + host, true
}

func Host(host string) (string, bool) {
	if strings.Contains(host, ":") {
		address, err := netip.ParseAddr(host)
		if err != nil || address.Zone() != "" || !address.Is6() {
			return "", false
		}
		return "[" + whatwgIPv6(address.As16()) + "]", true
	}
	if !isASCII(host) || strings.ContainsFunc(host, forbiddenDomainCodePoint) {
		return "", false
	}
	host = strings.ToLower(host)
	if endsInNumber(host) {
		address, ok := whatwgIPv4(host)
		if !ok {
			return "", false
		}
		return address, true
	}
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	for _, label := range labels {
		if label == "" {
			return "", false
		}
	}
	return host, true
}

// endsInNumber is the WHATWG "ends in a number" check: a host whose last label
// (ignoring one trailing empty label) is numeric is parsed as IPv4.
func endsInNumber(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	// Syntax, not range: a label of digits, or 0x plus hex digits, makes the
	// host IPv4 even when it overflows any integer (site.0xfffffffffffffffffffff),
	// and the IPv4 parse then refuses it.
	if strings.Trim(last, "0123456789") == "" {
		return true
	}
	if len(last) >= 2 && (last[:2] == "0x" || last[:2] == "0X") {
		return strings.Trim(last[2:], "0123456789abcdefABCDEF") == ""
	}
	return false
}

// forbiddenDomainCodePoint reports the WHATWG forbidden domain code points:
// C0 controls, space, # % / : < > ? @ [ \ ] ^ |, and DEL. net/url lets < and >
// through, so the check is explicit.
func forbiddenDomainCodePoint(r rune) bool {
	return r <= 0x20 || r == 0x7f || strings.ContainsRune("#%/:<>?@[\\]^|", r)
}

func ipv4Number(part string) (uint64, bool) {
	base := 10
	switch {
	case len(part) >= 2 && (part[:2] == "0x" || part[:2] == "0X"):
		part, base = part[2:], 16
		if part == "" {
			return 0, true
		}
	case len(part) >= 2 && part[0] == '0':
		part, base = part[1:], 8
	}
	if part == "" {
		return 0, false
	}
	value, err := strconv.ParseUint(part, base, 64)
	return value, err == nil
}

// whatwgIPv4 parses an IPv4 host the way a browser does and returns it in
// dotted decimal. strconv.ParseUint rejects an embedded underscore, so a host
// such as "1_2.1" (a JS-style numeric literal) is refused, not accepted.
func whatwgIPv4(host string) (string, bool) {
	parts := strings.Split(host, ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return "", false
	}
	numbers := make([]uint64, len(parts))
	for i, part := range parts {
		number, ok := ipv4Number(part)
		if !ok {
			return "", false
		}
		numbers[i] = number
	}
	for _, number := range numbers[:len(numbers)-1] {
		if number > 255 {
			return "", false
		}
	}
	last := numbers[len(numbers)-1]
	if last >= uint64(1)<<(8*(5-len(numbers))) {
		return "", false
	}
	value := last
	for i, number := range numbers[:len(numbers)-1] {
		value += number << (8 * (3 - i))
	}
	return fmt.Sprintf("%d.%d.%d.%d", value>>24, value>>16&0xff, value>>8&0xff, value&0xff), true
}

// whatwgIPv6 serializes an IPv6 address the way a browser does: lowercase hex
// pieces without leading zeros, the first longest run of two or more zero
// pieces compressed to "::", and never an embedded dotted IPv4 part.
func whatwgIPv6(address [16]byte) string {
	var pieces [8]uint16
	for i := range pieces {
		pieces[i] = uint16(address[2*i])<<8 | uint16(address[2*i+1])
	}
	start, length := -1, 1
	for i := 0; i < 8; {
		if pieces[i] != 0 {
			i++
			continue
		}
		j := i
		for j < 8 && pieces[j] == 0 {
			j++
		}
		if j-i > length {
			start, length = i, j-i
		}
		i = j
	}
	var out strings.Builder
	for i := 0; i < 8; i++ {
		if i == start {
			out.WriteString("::")
			i += length - 1
			continue
		}
		if out.Len() > 0 && !strings.HasSuffix(out.String(), ":") {
			out.WriteByte(':')
		}
		out.WriteString(strconv.FormatUint(uint64(pieces[i]), 16))
	}
	return out.String()
}

// idnaConsensus reports whether every non-ASCII code point in a host is one the
// IDNA 2008 converters behind the four resource-SDK languages all classify as
// usable in a label, as opposed to a symbol or punctuation mark (an emoji, say)
// whose PVALID status the UTS #46 and IDNA 2008 tables disagree about. Only for
// the former is there one A-label this service can name with confidence; for the
// latter the operator must supply it. A label the converter rejects outright is
// refused before this is consulted.
func idnaConsensus(host string) bool {
	for _, r := range host {
		if r < 0x80 {
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !unicode.IsNumber(r) {
			return false
		}
	}
	return true
}

func isASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] >= 0x80 {
			return false
		}
	}
	return true
}

// TrustedProxy validates and normalizes one browser.trusted_proxy_ips entry:
// the exact socket peer of the proxy that fronts this service. An IPv6 zone ID
// is refused before parsing, because netip keeps the zone while the Unmap used
// for comparison drops it, so a configured "fe80::1%eth0" or
// "::ffff:192.0.2.1%eth0" would silently stop ever matching a peer. A
// zoneless IPv4-mapped entry ("::ffff:192.0.2.2") is accepted and stored
// unmapped, so it matches the plain IPv4 peer the reverse proxy actually presents. The
// error never quotes the configured value.
func TrustedProxy(raw string) (netip.Addr, error) {
	const bad = "browser.trusted_proxy_ips: value must be an IP address without an IPv6 zone ID"
	if strings.Contains(raw, "%") {
		return netip.Addr{}, errors.New(bad)
	}
	address, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, errors.New("browser.trusted_proxy_ips: value must be an IP address")
	}
	// 0.0.0.0 and :: are listen wildcards, never a socket peer.
	if address.Unmap().IsUnspecified() {
		return netip.Addr{}, errors.New("browser.trusted_proxy_ips: value must be the proxy's own address, not an unspecified address")
	}
	return address.Unmap(), nil
}

// HostOf returns the host of an origin already returned by Canonical, without
// its port, so other configuration can be validated against the same
// serialization (CanonicalHost drops a port too).
func HostOf(canonical string) string {
	host, _ := SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(canonical, "https://"), "http://"))
	return host
}

// CanonicalHost validates a configured host name through exactly the parser
// Canonical uses for the host of public_origin, so every host an accepted
// origin carries (IPv6 literal, DNS trailing dot, any IPv4 spelling a browser
// reads) validates here too. An optional :port is dropped, and the result is
// the canonical host only. The error never quotes the configured value.
func CanonicalHost(raw string) (string, error) {
	const bad = "browser.host: must be a host name or IP address, in the form public_origin carries it"
	raw = strings.TrimSpace(raw)
	// An escape or an IPv6 zone ID ("%") never appears in the host an origin
	// carries; refuse it before any splitting can misread it as a port.
	if strings.Contains(raw, "%") {
		return "", errors.New(bad)
	}
	// A bare IPv6 address is accepted as its bracketed form, the one an origin
	// carries; splitting it on its last colon would read part of it as a port.
	if address, err := netip.ParseAddr(raw); err == nil && address.Is6() && address.Zone() == "" {
		raw = "[" + raw + "]"
	}
	host, port := SplitHostPort(raw)
	// A port must follow a ":"; anything else after an IPv6 "]" (such as
	// "x443") is not a port and is refused rather than read as one.
	if port != "" && (port[0] != ':' || strings.Trim(port[1:], "0123456789") != "" || len(port) < 2) {
		return "", errors.New(bad)
	}
	// A bracketed IPv6 literal is judged by Browser's IPv6 parser; its
	// brackets and colons are not domain code points.
	if host == "" || (!strings.HasPrefix(host, "[") && strings.ContainsFunc(host, forbiddenDomainCodePoint)) {
		return "", errors.New(bad)
	}
	canonical, ok := Browser("https://" + host)
	if !ok {
		return "", errors.New(bad)
	}
	return strings.TrimPrefix(canonical, "https://"), nil
}
