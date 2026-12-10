package instructions

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// LF and CR as bytes, so this file needs no escape sequences of its own.
const (
	byteLF = 0x0a
	byteCR = 0x0d
	byteSP = 0x20
	bt     = 0x60 // backtick
	tilde  = 0x7e
)

// Normalize applies D27: the text must be valid UTF-8 without a NUL, and
// CRLF and lone CR become LF. Every saved body goes through it, and Import
// starts with it.
func Normalize(text string) (string, error) {
	if strings.IndexByte(text, 0) >= 0 {
		return "", fmt.Errorf("%w: text contains a NUL byte", ErrInvalid)
	}
	if !utf8.ValidString(text) {
		return "", fmt.Errorf("%w: text is not valid UTF-8", ErrInvalid)
	}
	if !strings.ContainsRune(text, byteCR) {
		return text, nil
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c != byteCR {
			b.WriteByte(c)
			continue
		}
		if i+1 < len(text) && text[i+1] == byteLF {
			continue // drop the CR of a CRLF pair
		}
		b.WriteByte(byteLF) // a lone CR is a line break of its own
	}
	return b.String(), nil
}

// SplitItem is one block Split produced.
type SplitItem struct {
	Title string
	Body  string
}

// PreambleTitle is the title of the leading block.
const PreambleTitle = "Preamble"

// headingPrefix is the split point of the design: a line that starts a
// level-2 ATX heading. "### Notes" and "##NoSpace" are ordinary content and
// stay inside the section they sit in.
const headingPrefix = "## "

// ImportOptions overrides the block-id generator, for deterministic tests.
type ImportOptions struct {
	// NewID returns a block id. When nil, NewBlockID (UUIDv7) is used.
	NewID func() (string, error)
}

// Import turns one existing instruction file into the item list of plan
// the design: the text before the first split becomes a Preamble block when
// it is non-empty after trimming, and every heading outside a fence opens a
// block whose title is the heading text and whose body is the whole section,
// heading line included.
//
// The golden contract is Body(Render(Import(x))) == NormalizeBlocks(x), so a
// round trip through a composition and a render preserves the file.
func Import(text string, opts *ImportOptions) ([]Item, error) {
	norm, err := Normalize(text)
	if err != nil {
		return nil, err
	}
	blocks := Split(norm)
	if len(blocks) == 0 {
		return nil, fmt.Errorf("%w: the text has no content", ErrInvalid)
	}
	newID := NewBlockID
	if opts != nil && opts.NewID != nil {
		newID = opts.NewID
	}
	items := make([]Item, 0, len(blocks))
	for _, b := range blocks {
		id, err := newID()
		if err != nil {
			return nil, err
		}
		items = append(items, Item{Kind: KindBlock, ID: id, Title: b.Title, Body: b.Body})
	}
	if err := ValidateItems(items); err != nil {
		return nil, err
	}
	return items, nil
}

// Split cuts normalized text into blocks the way the design describes: a
// split before every line that starts a level-2 heading outside a fence. The
// leading block, if it has any content, is titled Preamble.
func Split(norm string) []SplitItem {
	lines := strings.Split(norm, "\n")
	var (
		blocks  []SplitItem
		cur     []string
		title   string
		started bool
		fence   fenceState
	)
	flush := func() {
		if !started {
			body := TrimTrailing(strings.Join(cur, "\n"))
			if body == "" {
				return
			}
			blocks = append(blocks, SplitItem{Title: PreambleTitle, Body: body})
			return
		}
		blocks = append(blocks, SplitItem{Title: title, Body: TrimTrailing(strings.Join(cur, "\n"))})
	}
	for _, ln := range lines {
		if !fence.active && strings.HasPrefix(ln, headingPrefix) {
			flush()
			started = true
			title = TitleOfHeading(ln)
			cur = []string{ln}
			fence = fenceState{}
			continue
		}
		cur = append(cur, ln)
		fence.advance(ln)
	}
	flush()
	return blocks
}

// TitleOfHeading turns a heading line into a block title: the text after the
// hashes, trimmed and truncated to 80 code points.
func TitleOfHeading(line string) string {
	t := strings.TrimSpace(strings.TrimLeft(line, "#"))
	r := []rune(t)
	if len(r) > 80 {
		r = r[:80]
	}
	t = string(r)
	if t == "" {
		return "Untitled"
	}
	return t
}

// fenceState tracks the open CommonMark fence while Split walks lines.
type fenceState struct {
	active bool
	marker byte // bt or tilde
	mark   int  // run length of the opening fence
}

// advance updates the fence state for one line.
func (f *fenceState) advance(line string) {
	if !f.active {
		content, ok := fenceOpen(line)
		if ok {
			f.active = true
			f.marker = content[0]
			f.mark = countMarker(content, content[0])
		}
		return
	}
	// The fence closes on a line with 0 to 3 spaces, the same character
	// repeated at least as many times, and nothing after it but whitespace.
	indent := 0
	for indent < len(line) && line[indent] == byteSP {
		indent++
	}
	if indent > 3 {
		return
	}
	trimmed := strings.TrimRight(line[indent:], " \t")
	if trimmed == "" || trimmed[0] != f.marker {
		return
	}
	if countMarker(trimmed, f.marker) < f.mark {
		return
	}
	if strings.Trim(trimmed, string(f.marker)+" \t") != "" {
		return
	}
	f.active = false
}

// fenceOpen reports whether a line opens a fence and returns its content
// from the marker on. An opening line has 0 to 3 spaces, then three or more
// backticks or tildes. A backtick fence whose info string still holds a
// backtick is not a fence opener, per CommonMark.
func fenceOpen(line string) (content string, ok bool) {
	indent := 0
	for indent < len(line) && line[indent] == byteSP {
		indent++
	}
	if indent > 3 || indent+3 > len(line) {
		return "", false
	}
	c := line[indent]
	if c != bt && c != tilde {
		return "", false
	}
	mark := countMarker(line[indent:], c)
	if mark < 3 {
		return "", false
	}
	if c == bt && strings.ContainsRune(line[indent+mark:], bt) {
		return "", false
	}
	return line[indent:], true
}

func countMarker(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

// NormalizeBlocks is the right-hand side of the golden contract: D27, then
// trailing whitespace trimmed at the end of each block, blocks joined with a
// blank line, ending in exactly one newline.
func NormalizeBlocks(text string) (string, error) {
	norm, err := Normalize(text)
	if err != nil {
		return "", err
	}
	blocks := Split(norm)
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		parts = append(parts, b.Body)
	}
	return strings.Join(parts, "\n\n") + "\n", nil
}
