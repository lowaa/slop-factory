package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/runlog"
)

const (
	historyFor  = 24 * time.Hour
	historyJobs = 20
	historyRuns = 10
	shownLen    = 80
)

// history shows the last day's waits, or what was learnt for a command.
func (g *gate) history(command []string) error {
	runs, err := g.log.Runs()
	if err != nil {
		return err
	}
	out := tabwriter.NewWriter(g.app.Out, 0, 0, 2, ' ', 0)
	if len(command) == 0 {
		g.lastDay(out, runs)
		return out.Flush()
	}
	dir, err := here()
	if err != nil {
		return err
	}
	g.oneJob(out, runs, runlog.JobOf(dir, runlog.Command(strings.Join(command, " "))))
	return out.Flush()
}

func (g *gate) lastDay(out io.Writer, runs []*runlog.Run) {
	since := g.ledger.Now().Add(-historyFor)
	var all []float64
	jobs := map[runlog.Job][]float64{}
	for _, r := range runs {
		if r.Time().After(since) {
			job := runlog.JobOf(r.Dir, r.Command)
			jobs[job] = append(jobs[job], r.Waited)
			all = append(all, r.Waited)
		}
	}
	if len(all) == 0 {
		_, _ = fmt.Fprintln(out, "no runs in the last day")
		return
	}
	_, _ = fmt.Fprintf(out, "last day: %d runs. Half waited up to %s, 90%% up to %s, the longest %s\n\n",
		len(all), short(quantile(all, 0.5)), short(quantile(all, 0.9)), short(slices.Max(all)))
	most := slices.SortedFunc(maps.Keys(jobs), func(a, b runlog.Job) int {
		return cmp.Or(cmp.Compare(sum(jobs[b]), sum(jobs[a])), cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Command, b.Command))
	})
	_, _ = fmt.Fprintln(out, "WAITED\tLONGEST\tRUNS\tRESERVES\tTAKES\tJOB")
	for _, job := range most[:min(historyJobs, len(most))] {
		learnt, waits := runlog.Learn(runs, job, g.settings.Default), jobs[job]
		_, _ = fmt.Fprintf(out, "%s\t%s\t%d\t%s\t%s\t%s: %s\n",
			short(sum(waits)), short(slices.Max(waits)), len(waits), learnt.Need, takes(learnt), job.Repo, clip(job.Command))
	}
	if hidden := len(most) - historyJobs; hidden > 0 {
		_, _ = fmt.Fprintf(out, "and %d jobs that waited less\n", hidden)
	}
}

func (g *gate) oneJob(out io.Writer, runs []*runlog.Run, job runlog.Job) {
	learnt := runlog.Learn(runs, job, g.settings.Default)
	_, _ = fmt.Fprintf(out, "%s: %s\n", job.Repo, clip(job.Command))
	_, _ = fmt.Fprintf(out, "reserves %g cores (%s), %g GB (%s), takes %s\n",
		learnt.Need.CPUs, source(learnt.CPUs), learnt.Need.MemGB, source(learnt.Mem), takes(learnt))
	var its []*runlog.Run
	for _, r := range runs {
		if runlog.JobOf(r.Dir, r.Command) == job {
			its = append(its, r)
		}
	}
	if len(its) == 0 {
		_, _ = fmt.Fprintln(out, "it hasn't run here yet")
		return
	}
	_, _ = fmt.Fprintln(out, "\nENDED\tEXIT\tWAITED\tRAN\tCORES USED\tPEAK GB")
	for _, r := range its[max(0, len(its)-historyRuns):] {
		_, _ = fmt.Fprintf(out, "%s\t%d\t%s\t%s\t%.1f\t%.1f\n",
			r.At, r.Exit, short(r.Waited), short(r.Ran), r.CPU/max(r.Ran, 0.1), r.PeakGB)
	}
}

func source(measured bool) string {
	if measured {
		return "learnt"
	}
	return "the default"
}

func takes(l *runlog.Learnt) string {
	if l.Length == 0 {
		return "unknown"
	}
	return "up to " + short(l.Length.Seconds())
}

func short(seconds float64) string {
	if seconds < 60 {
		return fmt.Sprintf("%.0fs", seconds)
	}
	return fmt.Sprintf("%.0fm", seconds/60)
}

// clip is a command on one line of a table.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > shownLen {
		return string(runes[:shownLen]) + "..."
	}
	return s
}

func sum(values []float64) float64 {
	total := 0.0
	for _, v := range values {
		total += v
	}
	return total
}

// quantile is the smallest value at least the share q of them are up to.
func quantile(values []float64, q float64) float64 {
	sorted := slices.Sorted(slices.Values(values))
	return sorted[max(0, int(math.Ceil(q*float64(len(sorted))))-1)]
}
