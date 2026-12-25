package score

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/lowaa/slop-factory/dev-tools/mutation/internal/gremlins"
)

// Row is one package's run.
type Row struct {
	Package   string
	Counts    gremlins.Counts
	Survivors []gremlins.Survivor
}

// Total sums the rows' counts.
func Total(rows []*Row) gremlins.Counts {
	var t gremlins.Counts
	for _, r := range rows {
		t.Add(r.Counts)
	}
	return t
}

// Scores is the score of each row that decided at least one mutant: a
// package with none (all not covered) has no score to ratchet.
func Scores(rows []*Row) Snapshot {
	s := Snapshot{}
	for _, r := range rows {
		if v, ok := r.Counts.Score(); ok {
			s[r.Package] = Round(v)
		}
	}
	return s
}

// Undecided names the rows that decided no mutant.
func Undecided(rows []*Row) []string {
	var out []string
	for _, r := range rows {
		if _, ok := r.Counts.Score(); !ok {
			out = append(out, r.Package)
		}
	}
	return out
}

func scoreCell(c *gremlins.Counts) string {
	v, ok := c.Score()
	if !ok {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", v)
}

func writeRow(w io.Writer, name string, c *gremlins.Counts) {
	_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\n", name,
		c.Killed, c.Lived, c.TimedOut, c.OverMemory, c.NotCovered, c.NotViable, c.Errored, c.Skipped, scoreCell(c))
}

// WriteSummary prints each package's mutants by outcome and its score, and
// the total.
func WriteSummary(w io.Writer, rows []*Row) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "package\tkilled\tsurvived\ttimed out\tover memory\tnot covered\tnot viable\terrored\tskipped\tscore")
	for _, r := range rows {
		writeRow(tw, r.Package, &r.Counts)
	}
	t := Total(rows)
	writeRow(tw, "total", &t)
	_ = tw.Flush()
}

// WriteSurvivors lists every surviving mutant as file:line:column, the
// package's directory first, so each line opens in an editor.
func WriteSurvivors(w io.Writer, rows []*Row) {
	for _, r := range rows {
		for _, s := range r.Survivors {
			_, _ = fmt.Fprintf(w, "%s/%s:%d:%d %s\n", strings.TrimSuffix(r.Package, "/"), s.File, s.Line, s.Column, s.Type)
		}
	}
}
