// Package testwait bounds what tests wait for. Its limits only stop a hang:
// they are never a synchronisation, and a passing test on a loaded machine
// stays far from them. One that is reached fails the test, saying what it
// waited for.
//
// A deadline that is the behaviour under test (a timeout meant to fire)
// doesn't belong here: keep it short, and out of any other step's way.
package testwait

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

// Limit is the most any wait takes: many times what the slowest step needs
// under -race and -coverpkg on a busy machine. Within a test, use the
// functions below, which also keep inside the test binary's own deadline;
// Limit itself is for raising a product's timeouts out of a test's way.
const Limit = 3 * time.Minute

// mutationLimit is Limit in a mutation run, where a mutant that breaks a
// step waits its limit out, and one mutant could cost minutes, of hundreds.
// It is still far past any step with four mutants' builds and tests sharing
// a runner's cores.
const mutationLimit = 10 * time.Second

// longest is Limit, but for this package's own tests of a hang.
var longest = Limit

// pollEvery is how often Until looks again.
const pollEvery = 5 * time.Millisecond

// Mutating reports whether this is a mutation run (mutation_baseline/env).
func Mutating() bool { return os.Getenv("SLOP_BOT_MUTATION") == "1" }

// limit is how long a wait begun now may take, most at the longest. It ends before the test
// binary's deadline (go test -timeout), whose panic would name no wait, and
// take the package's other results with it.
func limit(t testing.TB, most time.Duration) time.Duration {
	if Mutating() {
		most = mutationLimit
	}
	if d, ok := t.(interface{ Deadline() (time.Time, bool) }); ok {
		if at, set := d.Deadline(); set {
			return min(most, time.Until(at)*9/10)
		}
	}
	return most
}

// Context is a context for the test's steps, which are waiting for what. It
// ends with the test, or at the limit. Make it after the test's setup, so
// that it bounds only the steps it is about.
func Context(t testing.TB, what string) context.Context {
	t.Helper()
	return ContextWithin(t, longest, what)
}

// ContextWithin is Context with a limit of its own, for steps that can take
// longer than any test's should: a real model's.
func ContextWithin(t testing.TB, most time.Duration, what string) context.Context {
	t.Helper()
	ctx := within(t, most, what)
	t.Cleanup(func() {
		t.Helper()
		// Said here too, as a step can fail showing nothing of its context's
		// error (a stream that ended, say).
		if err := ctx.Err(); t.Failed() && err != nil {
			t.Log(err)
		}
	})
	return ctx
}

// Step is Context for one step of many: a fixture makes one for each. Its
// error says what it waited for; the test's log doesn't, since every step
// before the one that hung may be past its limit too by the time that ends.
func Step(t testing.TB, what string) context.Context {
	t.Helper()
	return within(t, longest, what)
}

func within(t testing.TB, most time.Duration, what string) context.Context {
	t.Helper()
	bound := limit(t, most)
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	t.Cleanup(cancel)
	c := &waitCtx{Context: ctx, done: make(chan struct{}), gaveUp: &gaveUpError{bound: bound, what: what}}
	context.AfterFunc(ctx, func() { close(c.done) })
	return c
}

// waitCtx is a context whose deadline says what was waited for.
type waitCtx struct {
	context.Context
	// done is a channel of its own: a context derived from one that shares
	// the standard one's channel takes that one's error, not this one's.
	done   chan struct{}
	gaveUp *gaveUpError
}

func (c *waitCtx) Done() <-chan struct{} { return c.done }

func (c *waitCtx) Err() error {
	select {
	case <-c.done:
	default:
		return nil
	}
	err := c.Context.Err()
	if errors.Is(err, context.DeadlineExceeded) {
		return c.gaveUp
	}
	return err
}

// gaveUpError is context.DeadlineExceeded, saying what was waited for.
type gaveUpError struct {
	bound time.Duration
	what  string
}

func (e *gaveUpError) Error() string {
	return fmt.Sprintf("testwait: gave up after %s waiting for %s", e.bound.Round(time.Millisecond), e.what)
}

func (e *gaveUpError) Unwrap() error { return context.DeadlineExceeded }

// Timeout and Temporary are what net and its callers ask a deadline's error.
func (e *gaveUpError) Timeout() bool   { return true }
func (e *gaveUpError) Temporary() bool { return true }

// Until waits for cond to hold, for what no event tells of (a process gone,
// a file another process writes, a terminal's screen). cond mustn't block:
// give what it calls a Step.
func Until(t testing.TB, what string, cond func() bool) {
	t.Helper()
	bound := limit(t, longest)
	expired := time.NewTimer(bound)
	defer expired.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for !cond() {
		select {
		case <-tick.C:
		case <-expired.C:
			t.Fatal(&gaveUpError{bound: bound, what: what})
		}
	}
}

// Recv is the next value from ch, and whether ch was open.
func Recv[T any](t testing.TB, what string, ch <-chan T) (v T, open bool) {
	t.Helper()
	bound := limit(t, longest)
	expired := time.NewTimer(bound)
	defer expired.Stop()
	select {
	case v, open = <-ch:
	case <-expired.C:
		t.Fatal(&gaveUpError{bound: bound, what: what})
	}
	return v, open
}

// Do runs fn, for a call that takes no context, and waits for it to return.
// If it doesn't, the test fails with every goroutine's stack, and goes on:
// Do is also for cleanups, where the rest must still run.
func Do(t testing.TB, what string, fn func()) (returned bool) {
	t.Helper()
	bound := limit(t, longest)
	expired := time.NewTimer(bound)
	defer expired.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
		return true
	case <-expired.C:
		buf := make([]byte, 8<<20)
		t.Errorf("%v; goroutines:\n%s", &gaveUpError{bound: bound, what: what}, buf[:runtime.Stack(buf, true)])
		return false
	}
}
