package instructions

import (
	"testing"
)

// TestSplitFences checks splitting around code fences on synthetic input. Each case puts a real
// heading inside a fence that must not split, followed by a real heading
// outside that must. The whole item array is asserted, not just its length,
// so a fence that leaks or swallows a section fails here rather than in the
// golden byte comparison.
func TestSplitFences(t *testing.T) {
	const (
		bt3 = "```"
		bt2 = "``"
		tl4 = "~~~~"
		tl5 = "~~~~~"
	)
	cases := []struct {
		name, text string
		want       []SplitItem
	}{
		{
			name: "backtick fence holds a heading",
			text: "## Top\nintro text\n" + bt3 + "markdown\n## Inside fence\nstill inside\n" + bt3 + "\n\n## Real section\nbody\n",
			want: []SplitItem{
				{Title: "Top", Body: "## Top\nintro text\n" + bt3 + "markdown\n## Inside fence\nstill inside\n" + bt3},
				{Title: "Real section", Body: "## Real section\nbody"},
			},
		},
		{
			name: "four tilde fence closed by five tildes",
			text: "## Top\nhead text\n" + tl4 + "\n## Inside fence\n" + tl5 + "\n## After\nb2\n",
			want: []SplitItem{
				{Title: "Top", Body: "## Top\nhead text\n" + tl4 + "\n## Inside fence\n" + tl5},
				{Title: "After", Body: "## After\nb2"},
			},
		},
		{
			name: "third level headings and a hash run do not split",
			text: "## Top\nintro\n### Sub\nsub text\n#### Deep\n##NoSpace stays\n\n## Next\nn\n",
			want: []SplitItem{
				{Title: "Top", Body: "## Top\nintro\n### Sub\nsub text\n#### Deep\n##NoSpace stays"},
				{Title: "Next", Body: "## Next\nn"},
			},
		},
		{
			name: "backtick fence with a backtick in the info string is not a fence",
			text: "## Top\n" + bt3 + "weird`info\n## Splits\nstill real\n" + bt3 + "\n",
			want: []SplitItem{
				{Title: "Top", Body: "## Top\n" + bt3 + "weird`info"},
				{Title: "Splits", Body: "## Splits\nstill real\n" + bt3},
			},
		},
		{
			name: "a two-backtick run is not a fence",
			text: "## Top\n" + bt2 + "x\n## Splits\ny\n" + bt2 + "\n",
			want: []SplitItem{
				{Title: "Top", Body: "## Top\n" + bt2 + "x"},
				{Title: "Splits", Body: "## Splits\ny\n" + bt2},
			},
		},
		{
			name: "a heading indented four spaces is not a heading",
			text: "## Top\n    ## Indented\nkeep\n\n## Next\nn\n",
			want: []SplitItem{
				{Title: "Top", Body: "## Top\n    ## Indented\nkeep"},
				{Title: "Next", Body: "## Next\nn"},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			norm, err := Normalize(c.text)
			if err != nil {
				t.Fatal(err)
			}
			got := Split(norm)
			if len(got) != len(c.want) {
				t.Fatalf("got %d items %v, want %d", len(got), titles(got), len(c.want))
			}
			for i := range got {
				if got[i].Title != c.want[i].Title {
					t.Errorf("item %d: title %q, want %q", i, got[i].Title, c.want[i].Title)
				}
				if got[i].Body != c.want[i].Body {
					t.Errorf("item %d body:\n got %q\nwant %q", i, got[i].Body, c.want[i].Body)
				}
			}
			// The round trip has to hold for the synthetic case too, not only the
			// real files.
			items, err := Import(c.text, nil)
			if err != nil {
				t.Fatal(err)
			}
			text, _, _, err := Render("felix-test", DocAgents, 1, items, nil)
			if err != nil {
				t.Fatal(err)
			}
			want, err := NormalizeBlocks(c.text)
			if err != nil {
				t.Fatal(err)
			}
			if Body(text) != want {
				t.Errorf("round trip:\n got %q\nwant %q", Body(text), want)
			}
		})
	}
}

func titles(items []SplitItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}
