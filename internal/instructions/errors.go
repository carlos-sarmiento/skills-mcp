package instructions

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrInvalid is a caller error: input the caller must fix.
var ErrInvalid = errors.New("invalid instruction input")

// ErrNotFound is returned when a segment, composition or render is absent.
var ErrNotFound = errors.New("instructions: not found")

// ErrConflict is D18: the heads the caller based its write on are stale. It
// changes nothing and carries the current heads.
var ErrConflict = errors.New("conflict")

// ErrLimit is D15 and D16: one affected render broke a size limit, so the
// whole write is rejected.
var ErrLimit = errors.New("limit")

// ErrArchived is D21: the segment is archived.
var ErrArchived = errors.New("segment_archived")

// ErrReferenced is D21: the segment is still referenced, so it cannot be
// archived.
var ErrReferenced = errors.New("referenced")

// ErrEmptyComposition is D24: managed=true was asked for on a composition
// with no revision, or whose current render breaks D15.
var ErrEmptyComposition = errors.New("empty_composition")

// ErrInstructionHistory is D23: the agent still has a composition, so it
// cannot be deleted.
var ErrInstructionHistory = errors.New("instruction_history")

// ErrShrink is D17: an agent-authored revision would shrink the rendered
// body by more than half, which needs a human save.
var ErrShrink = errors.New("shrink")

// ConflictError is D18's payload: what the caller sent and what the database
// holds now. The browser API renders it as
// 409 {"error":"conflict","composition_rev":n,"segments":{"<id>":m}}.
type ConflictError struct {
	WantCompRev  int            // composition rev the caller sent
	WantSegments map[string]int // segment revs the caller sent
	CompRev      int            // current composition rev
	Segments     map[string]int // current segment revs
	Msg          string         // short reason when it is not a plain head mismatch
}

func (e *ConflictError) Error() string {
	if e.Msg != "" {
		return "conflict: " + e.Msg
	}
	var parts []string
	if e.CompRev != e.WantCompRev {
		parts = append(parts, fmt.Sprintf("composition rev is %d, you sent %d", e.CompRev, e.WantCompRev))
	}
	for _, id := range sortedKeys(e.Segments) {
		got, ok := e.WantSegments[id]
		switch {
		case !ok:
			parts = append(parts, fmt.Sprintf("%s is %d", SegmentRef(id), e.Segments[id]))
		case got != e.Segments[id]:
			parts = append(parts, fmt.Sprintf("%s is %d, you sent %d", SegmentRef(id), e.Segments[id], got))
		}
	}
	if len(parts) == 0 {
		return "conflict"
	}
	return "conflict: " + strings.Join(parts, "; ")
}

// Is lets errors.Is(err, ErrConflict) match any conflict.
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
