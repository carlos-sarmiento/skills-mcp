package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// TestShareSegmentReachesEveryAgent pins share_instruction's store side: a new
// shared rule is appended to every existing AGENTS.md composition as an
// unreviewed agent revision, persona docs are untouched, compositions created
// later (by import or a first save) start with it, and an update re-renders
// every follower.
func TestShareSegmentReachesEveryAgent(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	for _, a := range []string{"felix", "viola", "oli", "adrianne"} {
		mustAgent(t, s, a)
	}
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("Own", pad(400))})
	saveHuman(t, s, "viola", "agents", 0, []instructions.Item{block("Own", pad(500))})
	saveHuman(t, s, "felix", "soul", 0, []instructions.Item{block("Soul", pad(300))})

	rule := "## Staging is not public\n\nNever describe staging as public."
	res, err := s.ShareSegment(ctx, "staging-not-public", "Staging is not public", rule, 0, "agent:oli", "agents keep calling staging public")
	if err != nil {
		t.Fatalf("share: %v", err)
	}
	if !res.Created || res.SegmentRev != 1 || strings.Join(res.AddedTo, ",") != "felix,viola" || len(res.Changed) != 2 {
		t.Fatalf("share result = %+v", res)
	}
	for _, a := range []string{"felix", "viola"} {
		comp, items, row, err := s.CompositionWithItems(ctx, a, "agents", 0)
		if err != nil {
			t.Fatal(err)
		}
		last := items[len(items)-1]
		if comp.CurrentRev != 2 || last.Kind != instructions.KindSegment || last.Segment != "staging-not-public" {
			t.Fatalf("%s items = %+v", a, items)
		}
		if !strings.Contains(row.Text, "Never describe staging as public.") {
			t.Fatalf("%s render lacks the rule", a)
		}
	}
	// The additions are agent revisions awaiting the operator's review.
	n, err := s.ReviewCount(ctx)
	if err != nil || n != 2 {
		t.Fatalf("review count = %d %v, want 2", n, err)
	}
	// A persona doc never gets an AGENTS.md rule.
	if _, items, _, _ := s.CompositionWithItems(ctx, "felix", "soul", 0); len(items) != 1 {
		t.Fatalf("soul changed: %+v", items)
	}
	// An agent imported later starts with the rule after its own blocks.
	if _, err := s.ImportComposition(ctx, "oli", "agents", "# AGENTS.md\n\n## Mine\n\n"+pad(400)+"\n", "agent:oli", true); err != nil {
		t.Fatalf("import: %v", err)
	}
	if _, items, row, _ := s.CompositionWithItems(ctx, "oli", "agents", 0); items[len(items)-1].Segment != "staging-not-public" || !strings.Contains(row.Text, "Never describe staging") {
		t.Fatalf("imported composition lacks the rule: %+v", items)
	}
	// So does one created by a first save, and the rule is not doubled when
	// the save already references it.
	saveHuman(t, s, "adrianne", "agents", 0, []instructions.Item{block("Own", pad(400)), {Kind: instructions.KindSegment, Segment: "staging-not-public"}})
	if _, items, _, _ := s.CompositionWithItems(ctx, "adrianne", "agents", 0); len(items) != 2 {
		t.Fatalf("first save items = %+v", items)
	}
	// An update re-renders every follower; a stale revision changes nothing.
	if _, err := s.ShareSegment(ctx, "staging-not-public", "Staging is not public", rule+" Ever.", 7, "agent:oli", "fix"); !errors.Is(err, instructions.ErrConflict) {
		t.Fatalf("stale update = %v, want conflict", err)
	}
	up, err := s.ShareSegment(ctx, "staging-not-public", "Staging is not public", rule+" Ever.", 1, "agent:oli", "fix")
	if err != nil || up.Created || up.SegmentRev != 2 || len(up.Changed) != 4 {
		t.Fatalf("update = %+v %v", up, err)
	}
	// Creating an existing id is refused rather than silently editing it.
	if _, err := s.ShareSegment(ctx, "staging-not-public", "X", rule, 0, "agent:oli", "again"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("duplicate create = %v, want invalid", err)
	}
	// The listing marks the rule as global.
	page, err := s.Segments(ctx, "", "")
	if err != nil || len(page.Items) != 1 || !page.Items[0].Global || page.Items[0].References != 4 {
		t.Fatalf("segments = %+v %v", page.Items, err)
	}
}

// TestShareSegmentEditsOnlySharedRules: the grant covers shared rules, not
// the segments the owner curates himself.
func TestShareSegmentEditsOnlySharedRules(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustSegment(t, s, "red-lines", pad(400))
	if _, err := s.ShareSegment(ctx, "red-lines", "Red lines", pad(500), 1, "agent:oli", "edit"); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("edit of a curated segment = %v, want invalid", err)
	}
	if _, err := s.ShareSegment(ctx, "nope", "Nope", pad(500), 1, "agent:oli", "edit"); !errors.Is(err, instructions.ErrNotFound) {
		t.Fatalf("edit of a missing segment = %v, want not found", err)
	}
	if _, err := s.ShareSegment(ctx, "new-rule", "New", pad(500), 0, "agent:oli", ""); !errors.Is(err, instructions.ErrInvalid) {
		t.Fatalf("empty note = %v, want invalid", err)
	}
}

// TestShareSegmentLimitRollsBack: one AGENTS.md pushed over its size limit rejects the
// whole share, leaving no segment and no revision anywhere.
func TestShareSegmentLimitRollsBack(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	mustAgent(t, s, "felix")
	mustAgent(t, s, "viola")
	saveHuman(t, s, "felix", "agents", 0, []instructions.Item{block("Own", pad(400))})
	saveHuman(t, s, "viola", "agents", 0, []instructions.Item{block("Big", pad(instructions.AgentsMax-600))})
	if _, err := s.ShareSegment(ctx, "big-rule", "Big", pad(1000), 0, "agent:oli", "too big for viola"); !errors.Is(err, instructions.ErrLimit) {
		t.Fatalf("share over limit = %v, want limit", err)
	}
	if page, _ := s.Segments(ctx, "", ""); len(page.Items) != 0 {
		t.Fatalf("a refused share left a segment: %+v", page.Items)
	}
	if comp, _, _, _ := s.CompositionWithItems(ctx, "felix", "agents", 0); comp.CurrentRev != 1 {
		t.Fatalf("a refused share moved felix to rev %d", comp.CurrentRev)
	}
}
