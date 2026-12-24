package agents

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func debugLogs() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

func TestARetryWaitWarnsWhenItStartsAndOnceWhenItGoesOn(t *testing.T) {
	t.Parallel()
	logger, buf := debugLogs()
	id := ident.AgentID("a1")
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	err := errors.New("the pipe broke")
	var r retryLog

	r.fail(logger, t0, "delivering", id, err)
	assert.Contains(t, buf.String(), `level=WARN msg="agents: delivering; tried again later"`)

	r.fail(logger, t0.Add(time.Second), "delivering", id, err)
	r.fail(logger, t0.Add(2*time.Second), "delivering", id, err)
	logs := buf.String()
	assert.Equal(t, 1, strings.Count(logs, `level=WARN msg="agents: delivering; tried again later"`))
	assert.NotContains(t, logs, `msg="agents: delivering; still waiting"`)

	r.fail(logger, t0.Add(stillWaitingAfter), "delivering", id, err)
	r.fail(logger, t0.Add(stillWaitingAfter+time.Second), "delivering", id, err)
	logs = buf.String()
	assert.Equal(t, 1, strings.Count(logs, `level=WARN msg="agents: delivering; tried again later"`))
	assert.Equal(t, 1, strings.Count(logs, `level=WARN msg="agents: delivering; still waiting"`))

	r.done()
	r.fail(logger, t0.Add(stillWaitingAfter+2*time.Second), "delivering", id, err)
	assert.Equal(t, 2, strings.Count(buf.String(), `level=WARN msg="agents: delivering; tried again later"`))
}

func TestRetriesWaitingForAFinishingAgentAreDebugOnly(t *testing.T) {
	t.Parallel()
	logger, buf := debugLogs()
	id := ident.AgentID("a1")
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	var r retryLog
	for i, err := range []error{
		fmt.Errorf("delivering: %w", agentfsm.ErrFinishing),
		harness.ErrStopping,
		agentfsm.ErrStopping,
	} {
		r.fail(logger, t0.Add(time.Duration(i)*30*time.Second), "delivering", id, err)
	}
	logs := buf.String()
	assert.NotContains(t, logs, "level=WARN")
	assert.Contains(t, logs, `level=DEBUG msg="agents: delivering; tried again later"`)
}
