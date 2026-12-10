package instructions

import (
	"encoding/json"
	"fmt"
	"strings"
)

// The ops of update_agent_instructions. An op is a small
// JSON object with exactly one "op" field plus the fields that op needs, which
// is what Op.UnmarshalJSON enforces: an unknown op, a missing field or a field
// the op does not take is ErrInvalid before anything is written.
//
// ItemRef names an item to an agent: "block:<uuid>" for a block, "segment:<id>"
// for a segment reference or an override. Agents can move and edit blocks and
// edit or restore segments; they can never add or remove a segment reference.

// Op kinds.
const (
	OpAddBlock       = "add_block"
	OpEditBlock      = "edit_block"
	OpRemoveBlock    = "remove_block"
	OpMoveItem       = "move_item"
	OpEditSegment    = "edit_segment"
	OpRestoreSegment = "restore_segment"
)

// Op is one update_agent_instructions operation.
type Op struct {
	Kind string
	// add_block, edit_block, edit_segment
	Title *string
	Body  *string
	// edit_block and remove_block hold a block id; move_item an ItemRef
	ID string
	// add_block and move_item: the ItemRef to insert after; nil means the top
	After *string
	// edit_segment and restore_segment
	Segment   string
	SharedRev int
}

// UnmarshalJSON decodes one op object and validates its shape.
func (o *Op) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("%w: op: %v", ErrInvalid, err)
	}
	var kind string
	if err := json.Unmarshal(raw["op"], &kind); err != nil {
		return fmt.Errorf("%w: op must name one of %s, %s, %s, %s, %s, %s", ErrInvalid,
			OpAddBlock, OpEditBlock, OpRemoveBlock, OpMoveItem, OpEditSegment, OpRestoreSegment)
	}
	delete(raw, "op")
	var next Op
	str := func(key string, dst *string, required bool) error {
		v, ok := raw[key]
		if !ok {
			if required {
				return fmt.Errorf("%w: op %s needs %s", ErrInvalid, kind, key)
			}
			return nil
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return fmt.Errorf("%w: op %s: %s: %v", ErrInvalid, kind, key, err)
		}
		if s == "" {
			return fmt.Errorf("%w: op %s: %s must not be empty", ErrInvalid, kind, key)
		}
		*dst = s
		delete(raw, key)
		return nil
	}
	optStr := func(key string, dst **string) error {
		v, ok := raw[key]
		if !ok {
			return nil
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return fmt.Errorf("%w: op %s: %s: %v", ErrInvalid, kind, key, err)
		}
		t := s
		*dst = &t
		delete(raw, key)
		return nil
	}
	num := func(key string, dst *int, required bool) error {
		v, ok := raw[key]
		if !ok {
			if required {
				return fmt.Errorf("%w: op %s needs %s", ErrInvalid, kind, key)
			}
			return nil
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return fmt.Errorf("%w: op %s: %s: %v", ErrInvalid, kind, key, err)
		}
		delete(raw, key)
		return nil
	}
	var err error
	switch kind {
	case OpAddBlock:
		err = optStr("title", &next.Title)
		if err == nil {
			err = optStr("body", &next.Body)
		}
		if err == nil {
			err = optStr("after", &next.After)
		}
		if err == nil && (next.Title == nil || next.Body == nil) {
			err = fmt.Errorf("%w: op %s needs title and body", ErrInvalid, kind)
		}
	case OpEditBlock:
		err = str("id", &next.ID, true)
		if err == nil {
			err = optStr("title", &next.Title)
		}
		if err == nil {
			err = optStr("body", &next.Body)
		}
		if err == nil && next.Title == nil && next.Body == nil {
			err = fmt.Errorf("%w: op %s changes neither title nor body", ErrInvalid, kind)
		}
	case OpRemoveBlock:
		err = str("id", &next.ID, true)
	case OpMoveItem:
		err = str("ref", &next.ID, true)
		if err == nil {
			err = optStr("after", &next.After)
		}
	case OpEditSegment:
		err = str("segment", &next.Segment, true)
		if err == nil {
			err = optStr("body", &next.Body)
		}
		if err == nil {
			err = num("shared_rev", &next.SharedRev, true)
		}
		if err == nil && next.Body == nil {
			err = fmt.Errorf("%w: op %s needs body", ErrInvalid, kind)
		}
		if err == nil && next.SharedRev < 1 {
			err = fmt.Errorf("%w: op %s needs shared_rev of at least 1", ErrInvalid, kind)
		}
	case OpRestoreSegment:
		err = str("segment", &next.Segment, true)
	default:
		err = fmt.Errorf("%w: unknown op %q", ErrInvalid, kind)
	}
	if err != nil {
		return err
	}
	for k := range raw {
		return fmt.Errorf("%w: op %s does not take %q", ErrInvalid, kind, k)
	}
	next.Kind = kind
	*o = next
	return nil
}

// ParseOps decodes an agent's op array, mapping a shape error at the array
// level (an object where an array was expected, a wrong field type) onto
// ErrInvalid like the per-op decoder does, so every way an op list can be
// malformed is one class of caller error.
func ParseOps(raw []byte) ([]Op, error) {
	var ops []Op
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, fmt.Errorf("%w: ops: %v", ErrInvalid, err)
	}
	return ops, nil
}

// RefOf renders an item's ItemRef the way a caller addresses it.
func RefOf(it Item) string {
	if it.Kind == KindBlock {
		return "block:" + it.ID
	}
	return SegmentRef(it.Segment)
}

// ParseItemRef splits an ItemRef into its kind and id.
func ParseItemRef(ref string) (kind, id string, err error) {
	if r, ok := strings.CutPrefix(ref, "block:"); ok {
		if !isUUIDv7(r) {
			return "", "", fmt.Errorf("%w: %q is not block:<uuidv7>", ErrInvalid, ref)
		}
		return KindBlock, r, nil
	}
	if r, ok := strings.CutPrefix(ref, "segment:"); ok {
		if err := ValidateSegmentID(r); err != nil {
			return "", "", fmt.Errorf("%w: %q is not segment:<id>: %v", ErrInvalid, ref, err)
		}
		return KindSegment, r, nil
	}
	return "", "", fmt.Errorf(`%w: %q must be "block:<uuid>" or "segment:<id>"`, ErrInvalid, ref)
}

// ValidateOps checks an op list's shape before any of it is applied: non-empty,
// bounded, and every ref, title and body well-formed. The store then applies
// the ops in order, all or nothing.
func ValidateOps(ops []Op) error {
	if len(ops) == 0 {
		return fmt.Errorf("%w: ops must hold at least one operation", ErrInvalid)
	}
	if len(ops) > 200 {
		return fmt.Errorf("%w: at most 200 ops in one call, got %d", ErrInvalid, len(ops))
	}
	for i, o := range ops {
		switch o.Kind {
		case OpAddBlock, OpEditBlock, OpEditSegment:
			if o.Body != nil {
				if err := ValidateBody(*o.Body); err != nil {
					return fmt.Errorf("%w: ops[%d]: %v", ErrInvalid, i, err)
				}
			}
			if o.Title != nil {
				if err := ValidateTitle(*o.Title); err != nil {
					return fmt.Errorf("%w: ops[%d]: %v", ErrInvalid, i, err)
				}
			}
		}
		if o.After != nil {
			if _, _, err := ParseItemRef(*o.After); err != nil {
				return fmt.Errorf("%w: ops[%d]: %v", ErrInvalid, i, err)
			}
		}
		if o.Kind == OpEditBlock || o.Kind == OpRemoveBlock || o.Kind == OpMoveItem {
			if _, _, err := ParseItemRef(itemRefOf(o)); err != nil {
				return fmt.Errorf("%w: ops[%d]: %v", ErrInvalid, i, err)
			}
		}
	}
	return nil
}

// itemRefOf renders what move_item addressed, so ValidateOps can check it. An
// edit_block or remove_block holds a bare block id, not a ref.
func itemRefOf(o Op) string {
	if o.Kind == OpMoveItem {
		return o.ID
	}
	return "block:" + o.ID
}
