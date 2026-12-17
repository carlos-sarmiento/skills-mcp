package instructions

import (
	"strings"
)

// Unified diff of two stored renders (the browser API's GET .../diff and the
// Review queue). A diff always compares stored render text, never a
// re-render of history, so this takes the two strings exactly as they
// sit in renders.text.
//
// The algorithm is the usual longest-common-subsequence walk over the lines
// left after the common prefix and suffix are trimmed. The table is bounded:
// past maxDiffCells the middle is reported as one removal block followed by
// one addition block, which is still a valid unified diff, just not a minimal
// one. The size limits cap every render, so the bound is unreachable in practice; it
// exists so one pathological pair cannot pin a request.

// DiffLine is one line of a unified diff. Kind is " ", "-" or "+".
type DiffLine struct {
	Kind string `json:"kind"`
	// Line is the 1-based number the text keeps in its own file: the "to"
	// file for " " and "+", the "from" file for "-".
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Diff is the result of comparing two stored renders.
type Diff struct {
	FromSeq   int        `json:"from_seq"`
	ToSeq     int        `json:"to_seq"`
	Equal     bool       `json:"equal"`
	Additions int        `json:"additions"`
	Deletions int        `json:"deletions"`
	Lines     []DiffLine `json:"lines"`
	Text      string     `json:"text"`
}

// DiffContext is how many unchanged lines a hunk carries on each side.
const DiffContext = 3

const maxDiffCells = 1_000_000

type diffMove struct {
	kind string
	text string
	line int
}

// DiffRenders compares two stored render texts. The seq values are echoed
// back so the caller can label the answer.
//
// A leading render header line is dropped from each side before comparing. It
// carries the render's own seq and digest, so it differs on every pair and
// would be the one line every diff reported; the seq and digest are returned
// separately instead. This still compares stored text, never a re-render:
// only the header line already stored is left out of the hunk list.
func DiffRenders(fromSeq int, from string, toSeq int, to string) Diff {
	d := Diff{FromSeq: fromSeq, ToSeq: toSeq, Lines: []DiffLine{}}
	from, to = stripHeader(from), stripHeader(to)
	if from == to {
		d.Equal = true
		return d
	}
	a, b := strings.Split(from, "\n"), strings.Split(to, "\n")
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		lo++
	}
	hiA, hiB := len(a), len(b)
	for hiA > lo && hiB > lo && a[hiA-1] == b[hiB-1] {
		hiA--
		hiB--
	}
	mid, right := a[lo:hiA], b[lo:hiB]
	var ops []diffMove
	for i := 0; i < lo; i++ {
		ops = append(ops, diffMove{" ", a[i], i + 1})
	}
	if len(mid)*max(len(right), 1) > maxDiffCells || len(right)*max(len(mid), 1) > maxDiffCells {
		for i, l := range mid {
			ops = append(ops, diffMove{"-", l, lo + i + 1})
		}
		for i, l := range right {
			ops = append(ops, diffMove{"+", l, lo + i + 1})
		}
	} else {
		ops = append(ops, lcsOps(mid, right)...)
	}
	for i, l := range a[hiA:] {
		ops = append(ops, diffMove{" ", l, hiA + i + 1})
	}
	for _, o := range ops {
		switch o.kind {
		case "+":
			d.Additions++
		case "-":
			d.Deletions++
		}
	}
	d.Lines = diffHunks(ops)
	d.Text = renderDiff(d.Lines)
	return d
}

// stripHeader removes one leading render header line, if that is what the first
// line is. A render whose header was edited by hand keeps every line: the
// diff then reports it, which is right, since it is no longer metadata.
func stripHeader(text string) string {
	i := strings.IndexByte(text, '\n')
	if i < 0 {
		return text
	}
	if _, ok := ParseHeader(text[:i]); !ok {
		return text
	}
	return text[i+1:]
}

// lcsOps walks the longest common subsequence of two line slices and returns
// the edit script. Every line keeps its own 1-based number inside its file.
func lcsOps(a, b []string) []diffMove {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	var out []diffMove
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, diffMove{" ", a[i], i + 1})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			out = append(out, diffMove{"-", a[i], i + 1})
			i++
		default:
			out = append(out, diffMove{"+", b[j], j + 1})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffMove{"-", a[i], i + 1})
	}
	for ; j < m; j++ {
		out = append(out, diffMove{"+", b[j], j + 1})
	}
	return out
}

// diffHunks keeps every changed line plus DiffContext unchanged lines around
// it and drops the runs in between.
func diffHunks(ops []diffMove) []DiffLine {
	keep := make([]bool, len(ops))
	for i, o := range ops {
		if o.kind == " " {
			continue
		}
		for k := i - DiffContext; k <= i+DiffContext; k++ {
			if k >= 0 && k < len(ops) {
				keep[k] = true
			}
		}
	}
	var out []DiffLine
	for i, o := range ops {
		if keep[i] {
			out = append(out, DiffLine{Kind: o.kind, Line: o.line, Text: o.text})
		}
	}
	return out
}

func renderDiff(lines []DiffLine) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Kind)
		b.WriteString(l.Text)
		b.WriteByte('\n')
	}
	return b.String()
}
