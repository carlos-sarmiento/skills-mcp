package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// header builds line 1 of a render, the composed-by header. The digest is the first 16 hex characters of
// sha256 over everything after line 1, so it covers exactly the string
// DigestBody is given.
func header(agent, doc string, seq int, digest string) string {
	return fmt.Sprintf("<!-- composed by skills-mcp: agent=%s doc=%s render=%d digest=%s -->", agent, doc, seq, digest)
}

// HeaderRE is the render header regex, anchored on both ends.
var HeaderRE = regexp.MustCompile("^<!-- composed by skills-mcp: agent=([a-z0-9][a-z0-9_-]{0,63}) doc=(agents|soul|identity|user) render=([1-9][0-9]{0,9}) digest=([0-9a-f]{16}) -->$")

// HeaderParts is a parsed render header.
type HeaderParts struct {
	Agent, Doc string
	Render     int
	Digest     string
}

// ParseHeader parses one line as a render header.
func ParseHeader(line string) (HeaderParts, bool) {
	m := HeaderRE.FindStringSubmatch(line)
	if m == nil {
		return HeaderParts{}, false
	}
	seq := 0
	for _, c := range m[3] {
		seq = seq*10 + int(c-'0')
	}
	return HeaderParts{Agent: m[1], Doc: m[2], Render: seq, Digest: m[4]}, true
}

// DigestBody is the first 16 hex characters of sha256 over the rendered body,
// that is everything after line 1.
func DigestBody(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])[:16]
}

// Size is the size-limit measure of a rendered file: UTF-8 bytes for agents and
// UTF-16 code units for soul, identity and user. It is deliberately not one
// counter shared by the four docs.
func Size(doc, text string) int {
	if doc == DocAgents {
		return len(text)
	}
	return len(utf16.Encode([]rune(text)))
}

// Render builds the composed file: the header line, then the items. Items render in order with trailing whitespace
// trimmed from each, joined with a blank line, and terminated by exactly one
// newline. There is no synthetic H1: a document's own heading lives in its
// Preamble block. segs supplies the current body of every referenced segment;
// a missing or archived segment is an error. seq comes from the caller
// (current max + 1) and is only taken when the body actually changed.
func Render(agent, doc string, seq int, items []Item, segs map[string]SegmentRev) (text, digest string, size int, err error) {
	if !AgentRE.MatchString(agent) {
		return "", "", 0, fmt.Errorf("%w: bad agent id %q", ErrInvalid, agent)
	}
	if !IsDoc(doc) {
		return "", "", 0, fmt.Errorf("%w: unknown doc %q", ErrInvalid, doc)
	}
	if seq < 1 {
		return "", "", 0, fmt.Errorf("%w: render seq must be at least 1", ErrInvalid)
	}
	if err := ValidateItems(items); err != nil {
		return "", "", 0, err
	}
	if len(items) == 0 {
		return "", "", 0, fmt.Errorf("%w: a composition needs at least one item", ErrInvalid)
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		switch it.Kind {
		case KindSegment, KindOverride:
			seg, ok := segs[it.Segment]
			if !ok {
				return "", "", 0, fmt.Errorf("%w: composition references unknown %s", ErrInvalid, SegmentRef(it.Segment))
			}
			if seg.Archived {
				return "", "", 0, fmt.Errorf("%w: %s is archived", ErrArchived, SegmentRef(it.Segment))
			}
			if it.Kind == KindSegment {
				parts = append(parts, TrimTrailing(seg.Body))
			} else {
				parts = append(parts, TrimTrailing(it.Body))
			}
		default:
			parts = append(parts, TrimTrailing(it.Body))
		}
	}
	body := strings.Join(parts, "\n\n") + "\n"
	digest = DigestBody(body)
	text = header(agent, doc, seq, digest) + "\n" + body
	return text, digest, Size(doc, text), nil
}

// Body returns the rendered body of a stored render, that is everything after
// line 1. It is the string Render hashed and the string Import's golden
// contract compares against.
func Body(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[i+1:]
	}
	return ""
}

// CodePoints counts runes, the unit titles are measured in.
func CodePoints(s string) int { return utf8.RuneCountInString(s) }

// TrimTrailing removes trailing whitespace, including CR, from one body.
func TrimTrailing(s string) string { return strings.TrimRight(s, " \t\r\n\v\f") }
