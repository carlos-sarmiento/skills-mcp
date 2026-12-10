package instructions

import "time"

// SegmentRev is the slice of a segment Render needs: its current body and
// whether it is archived. The store builds the map Render is given.
type SegmentRev struct {
	Title    string
	Body     string
	Rev      int
	Archived bool
}

// Segment is a shared named block plus its current revision.
type Segment struct {
	ID         string
	Title      string
	CurrentRev int
	Archived   bool
	CreatedAt  time.Time
}

// SegmentRevision is one stored body of a segment.
type SegmentRevision struct {
	SegmentID    string
	Rev          int
	Body         string
	Author       string
	PromotedFrom string
	CreatedAt    time.Time
}

// AuthorKind is the author_kind column of composition_revisions.
type AuthorKind string

// Author kinds. A human revision, an import from the browser, a revert and a
// promote are created reviewed; an agent revision and an import created by
// the agent tool are created unreviewed.
const (
	AuthorHuman   AuthorKind = "human"
	AuthorAgent   AuthorKind = "agent"
	AuthorImport  AuthorKind = "import"
	AuthorRevert  AuthorKind = "revert"
	AuthorPromote AuthorKind = "promote"
)

// CreatedReviewed reports whether a revision of this kind starts reviewed.
func (k AuthorKind) CreatedReviewed() bool {
	return k == AuthorHuman || k == AuthorRevert || k == AuthorPromote
}

// Composition is one agent's document.
type Composition struct {
	AgentID    string
	Doc        string
	Managed    bool
	CurrentRev int
}

// CompositionRevision is one stored item list of a composition.
type CompositionRevision struct {
	AgentID    string
	Doc        string
	Rev        int
	Items      []Item
	Author     string
	AuthorKind AuthorKind
	Note       string
	ReviewedBy string
	ReviewedAt time.Time
	CreatedAt  time.Time
	RenderSeq  int // the render this revision produced, 0 when it changed nothing
}

// RenderRow is one stored render: the exact text an agent received (D10).
type RenderRow struct {
	AgentID   string
	Doc       string
	Seq       int
	CompRev   int
	Cause     string
	CauseRef  string
	Text      string
	Digest    string
	Size      int
	CreatedAt time.Time
}

// Render causes (the renders.cause CHECK).
const (
	CauseComposition = "composition"
	CauseSegment     = "segment"
	CausePromote     = "promote"
	CauseRevert      = "revert"
)

// RenderRead is the last render of a doc an agent actually read.
type RenderRead struct {
	AgentID, Doc string
	Seq          int
	ReadAt       time.Time
}

// Follower is one composition affected by a segment change, used by D16's
// enforcement pass.
type Follower struct {
	AgentID, Doc string
	CompRev      int
	Items        []Item
	// Override is true when the composition holds an override of the segment
	// being changed, so its render does not move and it is not checked.
	Override bool
}
