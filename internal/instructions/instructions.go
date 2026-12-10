package instructions

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"
)

// Item is one entry of a composition's item list. Exactly one form is
// stored; Kind picks the fields that matter, and MarshalJSON writes only
// those, so a round trip through the database keeps the JSON shape of
// the design exactly.
//
//   - {"kind":"segment","segment":"<id>"}
//   - {"kind":"override","segment":"<id>","fork_rev":<int>,"body":"<md>"}
//   - {"kind":"block","id":"<uuidv7>","title":"<1..80>","body":"<md>"}
type Item struct {
	Kind    string `json:"kind"`
	Segment string `json:"segment,omitempty"`
	ForkRev int    `json:"fork_rev,omitempty"`
	Body    string `json:"body,omitempty"`
	ID      string `json:"id,omitempty"`
	Title   string `json:"title,omitempty"`
}

// Item kinds.
const (
	KindSegment  = "segment"
	KindOverride = "override"
	KindBlock    = "block"
)

// MarshalJSON writes only the fields of Item's own kind, so a plain
// reference carries no fork_rev or body and a block carries no segment.
func (i Item) MarshalJSON() ([]byte, error) {
	switch i.Kind {
	case KindSegment:
		return json.Marshal(struct {
			Kind    string `json:"kind"`
			Segment string `json:"segment"`
		}{Kind: i.Kind, Segment: i.Segment})
	case KindOverride:
		return json.Marshal(struct {
			Kind    string `json:"kind"`
			Segment string `json:"segment"`
			ForkRev int    `json:"fork_rev"`
			Body    string `json:"body"`
		}{Kind: i.Kind, Segment: i.Segment, ForkRev: i.ForkRev, Body: i.Body})
	case KindBlock:
		return json.Marshal(struct {
			Kind  string `json:"kind"`
			ID    string `json:"id"`
			Title string `json:"title"`
			Body  string `json:"body"`
		}{Kind: i.Kind, ID: i.ID, Title: i.Title, Body: i.Body})
	}
	return nil, fmt.Errorf("%w: unknown item kind %q", ErrInvalid, i.Kind)
}

// UnmarshalItems decodes a stored items column and validates it.
func UnmarshalItems(data []byte) ([]Item, error) {
	var items []Item
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("%w: items: %v", ErrInvalid, err)
	}
	if err := ValidateItems(items); err != nil {
		return nil, err
	}
	return items, nil
}

// MarshalItems validates and encodes an item list for storage.
func MarshalItems(items []Item) (string, error) {
	if err := ValidateItems(items); err != nil {
		return "", err
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ValidateItems enforces the schema rules of the design: a known kind, the
// fields that kind needs, and one reference per segment id across the list.
func ValidateItems(items []Item) error {
	seen := map[string]bool{}
	for n, it := range items {
		switch it.Kind {
		case KindSegment:
			if err := ValidateSegmentID(it.Segment); err != nil {
				return fmt.Errorf("%w: items[%d]: %v", ErrInvalid, n, err)
			}
		case KindOverride:
			if err := ValidateSegmentID(it.Segment); err != nil {
				return fmt.Errorf("%w: items[%d]: %v", ErrInvalid, n, err)
			}
			if it.ForkRev < 1 {
				return fmt.Errorf("%w: items[%d]: fork_rev must be at least 1", ErrInvalid, n)
			}
			if err := ValidateBody(it.Body); err != nil {
				return fmt.Errorf("%w: items[%d]: %v", ErrInvalid, n, err)
			}
		case KindBlock:
			if !isUUIDv7(it.ID) {
				return fmt.Errorf("%w: items[%d]: id must be a UUIDv7", ErrInvalid, n)
			}
			if err := ValidateTitle(it.Title); err != nil {
				return fmt.Errorf("%w: items[%d]: %v", ErrInvalid, n, err)
			}
			if err := ValidateBody(it.Body); err != nil {
				return fmt.Errorf("%w: items[%d]: %v", ErrInvalid, n, err)
			}
		default:
			return fmt.Errorf("%w: items[%d]: unknown kind %q", ErrInvalid, n, it.Kind)
		}
		if it.Kind == KindSegment || it.Kind == KindOverride {
			if seen[it.Segment] {
				return fmt.Errorf("%w: %s referenced twice in the composition", ErrInvalid, SegmentRef(it.Segment))
			}
			seen[it.Segment] = true
		}
	}
	return nil
}

// SegmentRef renders a segment id the way audit rows and error messages do.
func SegmentRef(id string) string { return "segment:" + id }

// NewBlockID returns a fresh UUIDv7 block id. The version and
// variant bits are set by hand rather than through a dependency, so import
// stays pure and dependency-free.
func NewBlockID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("instructions: block id: %w", err)
	}
	ms := uint64(time.Now().UnixMilli())
	binary.BigEndian.PutUint64(b[0:8], ms)
	b[6] = byte(7<<4) | (b[6] & 0x0f) // version 7
	b[8] = (b[8] & 0x3f) | 0x80       // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// isUUIDv7 reports whether s is a canonical lowercase UUID whose version
// nibble is 7.
func isUUIDv7(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return s[14] == '7'
}
