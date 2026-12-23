package cli

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

// The exit codes, sysexits(3)-style, so a script or an agent can tell
// "the daemon is down, try later" from "the daemon said no". docs/cli.md
// lists them; TestExitCodesAreDocumented holds the two together.
const (
	exitOK = 0
	// exitFailed is the daemon refusing (a conflict, a used-up budget), a
	// check failing (doctor, install), or anything not classed below.
	exitFailed = 1
	// exitUsage is a command line slop-bot can't run: an unknown command or
	// flag, the wrong arguments.
	exitUsage = 64
	// exitDataErr is a request the daemon couldn't accept as given.
	exitDataErr = 65
	// exitNoInput is what the command names not existing: no such agent,
	// ticket or transcript.
	exitNoInput = 66
	// exitUnavailable is no daemon answering at the socket.
	exitUnavailable = 69
	// exitSoftware is the daemon failing internally: its log has the detail.
	exitSoftware = 70
	// exitTempFail is a call that timed out, or a daemon stopping: try again.
	exitTempFail = 75
	// exitProtocol is the CLI and the daemon being different versions.
	exitProtocol = 76
	// exitNoPerm is a caller not allowed to: an agent on a user's route,
	// another agent's ticket, an unknown token.
	exitNoPerm = 77
	// exitConfig is a config file or a runtime directory that doesn't load.
	exitConfig = 78
)

// exitError carries the exit code for an error the CLI itself classes.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func withExit(code int, err error) error {
	if err == nil {
		return nil
	}
	return &exitError{code: code, err: err}
}

// exitCode is the code err exits with.
func exitCode(err error) int {
	var ee *exitError
	var notRunning *control.NotRunningError
	var apiErr *control.APIError
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &ee):
		return ee.code
	case errors.As(err, &notRunning):
		return exitUnavailable
	case errors.As(err, &apiErr):
		return apiExit(apiErr)
	case errors.Is(err, context.DeadlineExceeded):
		return exitTempFail
	case usageMessage(err):
		return exitUsage
	}
	return exitFailed
}

// apiExit classes a daemon's answer by its status: the code in the body is
// the finer distinction, for scripts that want it.
func apiExit(e *control.APIError) int {
	switch {
	case errors.Is(e, control.ErrVersionSkew) || errors.Is(e, control.ErrNoRoute):
		// No route is an older daemon without this verb.
		return exitProtocol
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
		return exitNoPerm
	case e.Status == http.StatusNotFound:
		return exitNoInput
	case e.Status == http.StatusBadRequest:
		return exitDataErr
	case e.Status == http.StatusServiceUnavailable:
		return exitTempFail
	case e.Status >= 500:
		return exitSoftware
	}
	return exitFailed
}

// usageMessage recognises cobra's own usage errors that no hook reaches:
// an unknown subcommand, and flags missing or that don't go together.
func usageMessage(err error) bool {
	msg := err.Error()
	return strings.HasPrefix(msg, "unknown command ") || strings.HasPrefix(msg, "required flag(s) ") ||
		strings.HasPrefix(msg, "at least one of the flags in the group ") || strings.HasPrefix(msg, "if any flags in the group ")
}

// classUsage makes every flag and argument error in the tree a usage
// error: cobra returns them as plain errors.
func classUsage(root *cobra.Command) {
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return withExit(exitUsage, err) })
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if args := c.Args; args != nil {
			c.Args = func(cmd *cobra.Command, a []string) error { return withExit(exitUsage, args(cmd, a)) }
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}
