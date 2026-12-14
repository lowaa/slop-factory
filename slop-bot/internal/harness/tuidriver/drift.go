package tuidriver

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/driverkit"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// A TUI driver reads its harness through screen markers and hook payloads
// written for the versions it was tested on. A harness that changes either
// doesn't fail: its turns hang, or its hooks go unread. So the drift is
// watched for, and warned of (driverkit.Drift).

const (
	// defaultUnknownScreenAfter is how long a running turn's screen may
	// match no marker before it is warned of: far longer than a redraw
	// (a tool's output, a dialog) hides the footer.
	defaultUnknownScreenAfter = time.Minute
	// versionTimeout bounds the version command, which the start waits
	// for (agy's takes a tenth of a second).
	versionTimeout = 10 * time.Second
	// versionWaitDelay bounds the wait for the version command's output
	// once it has exited or been killed: a child it left holding the pipe
	// mustn't hold the check.
	versionWaitDelay = time.Second
)

func newDrift(o *Options) *driverkit.Drift {
	return driverkit.NewDrift(&driverkit.DriftOptions{
		Harness: o.Profile.Harness, Unit: "hooks", Tested: o.Profile.Tested, Logger: o.Logger, Clock: o.Clock,
	})
}

// checkVersion runs the profile's version command, if it has one, as spec
// would run the harness, and checks what it reports against the tested
// range. A version it can't read is warned of too: the check then never
// happens.
func (c *Conversation) checkVersion(ctx context.Context, spec *harness.LaunchSpec) {
	if len(c.p.VersionArgs) == 0 {
		return
	}
	ctx, cancel := clock.WithDeadline(ctx, c.opts.Clock, c.opts.Clock.Now().Add(versionTimeout))
	defer cancel()
	v, err := version(ctx, spec, c.p.VersionArgs)
	c.apply(func() []harness.Event {
		if err != nil {
			argv := strings.Join(append([]string{spec.Path}, c.p.VersionArgs...), " ")
			return c.drift.Warn(fmt.Sprintf("couldn't read %s's version (%s: %v), to check it against the tested range (%s)",
				c.p.Harness, argv, err, c.p.Tested))
		}
		return c.drift.Version(v)
	})
}

// version is the version the harness's binary reports to args.
func version(ctx context.Context, spec *harness.LaunchSpec, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, spec.Path, args...) // #nosec G204 -- the profile's own binary and arguments
	cmd.Env, cmd.Dir, cmd.WaitDelay = spec.Env, spec.Dir, versionWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, driverkit.LastLine(string(out)))
	}
	v, ok := versions.Parse(string(out))
	if !ok {
		return "", fmt.Errorf("no version in %q", driverkit.LastLine(string(out)))
	}
	return v, nil
}

// endUnknownStretch ends the current stretch of unrecognised screen: at a
// read that recognises it, and as a turn ends or a tool starts or ends,
// which a read may never see happen. c.mu is held.
func (c *Conversation) endUnknownStretch() {
	c.unknownSince, c.unknownWarned = time.Time{}, false
}

// unknownScreen tracks a running turn's screen that matches no marker, and
// warns once a stretch of it outlasts UnknownScreenAfter: how a changed
// footer shows, as a turn no screen read can see end. An open tool call
// doesn't count: the harness's own permission prompt can wait on a person
// with no footer showing. c.mu is held.
func (c *Conversation) unknownScreen(st screenState, screen string) []harness.Event {
	if st != screenUnknown || !c.ready || !c.turns.Running() || c.toolOpen {
		c.endUnknownStretch()
		return nil
	}
	now := c.opts.Clock.Now()
	if c.unknownSince.IsZero() {
		c.unknownSince = now
		return nil
	}
	if c.unknownWarned || now.Sub(c.unknownSince) < c.opts.UnknownScreenAfter {
		return nil
	}
	c.unknownWarned = true
	return c.drift.Warn(fmt.Sprintf("%s's screen has matched neither its busy nor its idle marker for %s of a running turn (its last line: %q): its TUI may have changed, and the turn's end may go unseen",
		c.p.Harness, now.Sub(c.unknownSince).Round(time.Second), driverkit.LastLine(screen)))
}
