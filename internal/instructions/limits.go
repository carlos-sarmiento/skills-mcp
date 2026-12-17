package instructions

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Docs are the four composed documents.
const (
	DocAgents   = "agents"
	DocSoul     = "soul"
	DocIdentity = "identity"
	DocUser     = "user"
)

// Docs returns the four document names in their canonical order.
func Docs() []string { return []string{DocAgents, DocSoul, DocIdentity, DocUser} }

// IsDoc reports whether doc is one of the four.
func IsDoc(doc string) bool {
	for _, d := range Docs() {
		if d == doc {
			return true
		}
	}
	return false
}

// PersonaDocs are the three documents measured in UTF-16 code units.
func PersonaDocs() []string { return []string{DocSoul, DocIdentity, DocUser} }

// Size limits, inclusive: a size equal to the limit is allowed.
const (
	// AgentsWarn and AgentsMax are UTF-8 bytes of the full rendered file.
	AgentsWarn = 24576
	AgentsMax  = 32768
	// PersonaWarn and PersonaMax are UTF-16 code units of one rendered file.
	PersonaWarn = 12000
	PersonaMax  = 16000
	// PersonaTotalMax is UTF-16 code units over soul, identity and user
	// together, which leaves 20,000 of the loader's 60,000 for BOOTSTRAP.
	PersonaTotalMax = 40000
	// BodyMax is the size of any one body: a segment, block or override.
	BodyMax = 32768
	// AgentsMinBody and PersonaMinBody are the smallest rendered body after
	// the header, in the doc's own unit.
	AgentsMinBody  = 256
	PersonaMinBody = 32
)

// Unit names the size measure for a doc, for error and API text.
func Unit(doc string) string {
	if doc == DocAgents {
		return "utf8_bytes"
	}
	return "utf16_code_units"
}

// Max returns the hard limit for one rendered doc.
func Max(doc string) int {
	if doc == DocAgents {
		return AgentsMax
	}
	return PersonaMax
}

// Warn returns the warning threshold for one rendered doc.
func Warn(doc string) int {
	if doc == DocAgents {
		return AgentsWarn
	}
	return PersonaWarn
}

// MinBody returns the smallest rendered body after the header.
func MinBody(doc string) int {
	if doc == DocAgents {
		return AgentsMinBody
	}
	return PersonaMinBody
}

// Violation kinds for LimitViolation and LimitError.
const (
	KindMax     = "max"
	KindMinBody = "min_body"
	KindTotal   = "total"
	KindBody    = "body"
)

// LimitViolation is one size limit a render broke. Offender naming: an
// agent/doc pair for a render, or a segment reference for a body.
type LimitViolation struct {
	Agent    string `json:"agent"`
	Doc      string `json:"doc"`
	Segment  string `json:"segment,omitempty"`
	Size     int    `json:"size"`
	Limit    int    `json:"limit"`
	Kind     string `json:"kind"`
	UnitName string `json:"unit"`
}

func (v LimitViolation) Error() string {
	who := v.Agent + "/" + v.Doc
	if v.Agent == "" && v.Doc == "" {
		who = v.Segment
	}
	switch v.Kind {
	case KindMinBody:
		if v.Agent == "" && v.Doc == "" {
			return fmt.Sprintf("%s body is %d %s; the minimum is %d", who, v.Size, v.UnitName, v.Limit)
		}
		return fmt.Sprintf("%s rendered body is %d %s; the minimum is %d", who, v.Size, v.UnitName, v.Limit)
	case KindTotal:
		return fmt.Sprintf("soul, identity and user together are %d %s; the limit is %d", v.Size, v.UnitName, v.Limit)
	case KindBody:
		return fmt.Sprintf("%s body is %d %s; the limit is %d", who, v.Size, v.UnitName, v.Limit)
	}
	return fmt.Sprintf("%s is %d %s; the limit is %d", who, v.Size, v.UnitName, v.Limit)
}

// LimitError rejects a whole write: every limit the affected renders broke. The
// browser API turns it into 422 with the offenders listed.
type LimitError struct {
	Violations []LimitViolation
}

func (e *LimitError) Error() string {
	msgs := make([]string, 0, len(e.Violations))
	for _, v := range e.Violations {
		msgs = append(msgs, v.Error())
	}
	return "limit exceeded: " + strings.Join(msgs, "; ")
}

// Is lets errors.Is(err, ErrLimit) match any limit rejection.
func (e *LimitError) Is(target error) bool { return target == ErrLimit }

// CheckRender applies the size limits to one computed render. size is the full rendered
// file in the doc's unit and bodySize is everything after line 1 in the same
// unit. personaTotal is the sum of the three persona docs of the same agent
// after the mutation; it is only consulted for a persona doc.
func CheckRender(agent, doc string, size, bodySize, personaTotal int) []LimitViolation {
	var out []LimitViolation
	if size > Max(doc) {
		out = append(out, LimitViolation{Agent: agent, Doc: doc, Size: size, Limit: Max(doc), Kind: KindMax, UnitName: Unit(doc)})
	}
	if bodySize < MinBody(doc) {
		out = append(out, LimitViolation{Agent: agent, Doc: doc, Size: bodySize, Limit: MinBody(doc), Kind: KindMinBody, UnitName: Unit(doc)})
	}
	if doc != DocAgents && personaTotal > PersonaTotalMax {
		out = append(out, LimitViolation{Agent: agent, Doc: doc, Size: personaTotal, Limit: PersonaTotalMax, Kind: KindTotal, UnitName: Unit(doc)})
	}
	return out
}

// CheckBody applies the per-body size limit to one segment, block or override
// body, measured in bytes.
func CheckBody(segmentID, body string) []LimitViolation {
	if len(body) > BodyMax {
		return []LimitViolation{{Segment: SegmentRef(segmentID), Size: len(body), Limit: BodyMax, Kind: KindBody, UnitName: "bytes"}}
	}
	return nil
}

// SortViolations gives a stable order to a batch of offenders, so the same
// broken save always reports the same list.
func SortViolations(vs []LimitViolation) {
	sort.SliceStable(vs, func(i, j int) bool {
		a, b := vs[i], vs[j]
		if a.Agent != b.Agent {
			return a.Agent < b.Agent
		}
		if a.Doc != b.Doc {
			return a.Doc < b.Doc
		}
		if a.Segment != b.Segment {
			return a.Segment < b.Segment
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Size > b.Size
	})
}

// SegmentIDRE is the allowed shape of a segment id.
var SegmentIDRE = regexp.MustCompile("^[a-z0-9][a-z0-9-]{1,47}$")

// AgentRE is the render header's agent id shape, reused for validation.
var AgentRE = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")

// ValidateSegmentID checks a segment id.
func ValidateSegmentID(id string) error {
	if !SegmentIDRE.MatchString(id) {
		return fmt.Errorf("%w: segment id %q must match ^[a-z0-9][a-z0-9-]{1,47}$", ErrInvalid, id)
	}
	return nil
}

// ValidateTitle checks a segment or block title: 1 to 80 code points.
func ValidateTitle(t string) error {
	n := CodePoints(t)
	if n < 1 || n > 80 {
		return fmt.Errorf("%w: title must be 1 to 80 code points, got %d", ErrInvalid, n)
	}
	return nil
}

// ValidateBody checks one stored body: valid UTF-8, no NUL, and the per-body size limit.
// An oversized body is a LimitError, the same answer CheckBody gives, so a
// size breach always reaches the browser API as 422 with the offender named
// rather than as a generic 400.
func ValidateBody(body string) error {
	if !utf8.ValidString(body) {
		return fmt.Errorf("%w: body is not valid UTF-8", ErrInvalid)
	}
	if strings.IndexByte(body, 0) >= 0 {
		return fmt.Errorf("%w: body contains a NUL byte", ErrInvalid)
	}
	if len(body) > BodyMax {
		return &LimitError{Violations: []LimitViolation{{Size: len(body), Limit: BodyMax, Kind: KindBody, UnitName: "bytes"}}}
	}
	return nil
}

// ValidateNote checks a revision note: at most 200 code points, and required
// when the caller says so (an agent save must carry one).
func ValidateNote(note string, required bool) error {
	n := CodePoints(note)
	if n > 200 {
		return fmt.Errorf("%w: note must be at most 200 code points, got %d", ErrInvalid, n)
	}
	if required && n < 1 {
		return fmt.Errorf("%w: a note is required", ErrInvalid)
	}
	return nil
}
