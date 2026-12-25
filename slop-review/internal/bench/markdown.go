package bench

import (
	"fmt"
	"strings"
	"time"
)

// RenderMarkdown renders a report as a bug-by-variant table of how often
// each bug was caught, then per-variant totals.
func RenderMarkdown(r *Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Benchmark: %s\n\n", r.Case)
	writeBugTableHeader(&b, r.Variants)
	for _, bug := range r.Bugs {
		writeBugRow(&b, bug, r.Variants)
	}
	writeVariantTable(&b, r)
	return b.String()
}

func writeBugTableHeader(b *strings.Builder, variants []VariantReport) {
	b.WriteString("| Bug | Kind |")
	for _, v := range variants {
		fmt.Fprintf(b, " %s |", v.Variant.Name)
	}
	b.WriteString("\n|---|---|")
	for range variants {
		b.WriteString("---|")
	}
	b.WriteString("\n")
}

func writeBugRow(b *strings.Builder, bug Bug, variants []VariantReport) {
	fmt.Fprintf(b, "| %s | %s |", bug.ID, bug.Kind)
	for _, v := range variants {
		caught, scored := bugCaught(v.Runs, bug.ID)
		fmt.Fprintf(b, " %d/%d |", caught, scored)
	}
	b.WriteString("\n")
}

func bugCaught(runs []RunResult, bugID string) (int, int) {
	caught, scored := 0, 0
	for _, run := range runs {
		if run.Score == nil {
			continue
		}
		scored++
		for _, bs := range run.Score.Bugs {
			if bs.ID == bugID && bs.Caught {
				caught++
			}
		}
	}
	return caught, scored
}

type variantTotals struct {
	caught, findings, unmatched int
	failed, incomplete, scored  int
	duration                    time.Duration
}

func writeVariantTable(b *strings.Builder, r *Report) {
	b.WriteString("\n| Variant | Mean caught | Mean findings | Mean unmatched | Failed runs | Incomplete runs | Mean duration |\n|---|---|---|---|---|---|---|\n")
	for _, v := range r.Variants {
		t := variantStats(v.Runs)
		fmt.Fprintf(b, "| %s | %s of %d | %s | %s | %d | %d | %s |\n",
			v.Variant.Name, mean(t.caught, t.scored), len(r.Bugs), mean(t.findings, t.scored), mean(t.unmatched, t.scored),
			t.failed, t.incomplete, (t.duration / time.Duration(max(len(v.Runs), 1))).Round(time.Second))
	}
}

func variantStats(runs []RunResult) variantTotals {
	var t variantTotals
	for _, run := range runs {
		t.duration += run.Duration
		if run.Score == nil {
			t.failed++
			continue
		}
		t.scored++
		t.caught += run.Score.Caught
		t.findings += run.Score.Findings
		t.unmatched += run.Score.Unmatched
		if run.Score.Incomplete {
			t.incomplete++
		}
	}
	return t
}

func mean(total, n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f", float64(total)/float64(n))
}
