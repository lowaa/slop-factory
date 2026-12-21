package control

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// Follow's first open is the caller's to hear about: an error from it ends
// the follow, unless the follow was cancelled, which is a quiet end.
func TestFollowEndsOnAFailedFirstOpen(t *testing.T) {
	t.Parallel()
	failed := errors.New("no such thing")
	opts := func() *FollowOptions[echo] {
		return &FollowOptions[echo]{
			Open: func(context.Context) (*StreamReader[echo], error) { return nil, failed },
			Each: func(*echo, []byte) error { return nil },
		}
	}
	assert.ErrorIs(t, Follow(context.Background(), opts()), failed)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	assert.NoError(t, Follow(cancelled, opts()), "a follow that was cancelled ends without an error")
}

// What the caller's Each refuses ends the follow with that error, not as a
// lost stream to open again.
func TestFollowEndsWhenEachFails(t *testing.T) {
	t.Parallel()
	ts := serve(t, "rpc", tokens{})
	c := ts.client("")
	stop := errors.New("enough")
	opens := 0
	err := Follow(context.Background(), &FollowOptions[echo]{
		Open: func(ctx context.Context) (*StreamReader[echo], error) {
			opens++
			return OpenStream(ctx, c, countRoute, nil)
		},
		Each: func(*echo, []byte) error { return stop },
	})
	assert.ErrorIs(t, err, stop)
	assert.Equal(t, 1, opens)
}

// A server made with no error codes still answers: what it has no code for
// is a generic 500.
func TestAServerWithNoErrorCodesStillAnswers(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: quiet, Version: "v1"})
	Handle(s, failRoute, func(*Request, *api.None) (*api.OK, error) { return nil, errors.New("boom") })
	s.Start(l, tokens{})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	_, err = Call(context.Background(), NewClient(sock, "", WithVersion("v1")), failRoute, nil, Params("x"))
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Status)
}
