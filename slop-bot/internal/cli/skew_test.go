package cli

import (
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

// A daemon from before the RPCs, after a rollback past them say, has none of
// what this CLI calls. Every command says so, and how to end it, and so do
// health and doctor, which are where a user looks.
func TestADaemonFromBeforeTheRPCsIsNamedAsVersionSkew(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l, err := net.Listen("unix", socketOf(t, h))
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(control.APIVersionHeader, strconv.Itoa(api.Version))
		control.WriteJSON(w, http.StatusNotFound, control.ErrorBody{Error: "no such route", Code: "no_route"})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	for _, args := range [][]string{{"inbox"}, {"events", "--follow"}, {"health"}} {
		assert.Equal(t, exitProtocol, h.run(t, args...), "%v", args)
		assert.Contains(t, h.err.String(), "the daemon has no RPCs (it predates them)", "%v", args)
		assert.Contains(t, h.err.String(), control.RestartHint, "%v", args)
	}
	a := &app{deps: h.deps}
	assert.Contains(t, a.skewNote(t.Context()), "the daemon has no RPCs", "doctor's warning")
}
