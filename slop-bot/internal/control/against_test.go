package control

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Two builds of this package's tests are run against each other: v1_test.go
// copies this file into an older checkout, so it may use only what both have.
const (
	// serveEnv has TestServeAnotherBuild serve, until its input ends.
	serveEnv = "SLOP_BOT_TEST_SERVE"
	// socketEnv names the server TestAgainst calls.
	socketEnv  = "SLOP_BOT_TEST_SOCKET"
	socketLine = "serving on "
)

// bigAnswer is more than Connect v2 takes unless told to.
var bigAnswer = strings.Repeat("x", 5<<20)

var transfer = bytes.Repeat([]byte("0123456789abcdef"), 1<<16)

func TestServeAnotherBuild(t *testing.T) {
	if os.Getenv(serveEnv) == "" {
		t.Skip(serveEnv + " isn't set: v1_test.go sets it")
	}
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: quiet, Errors: testErrors, Version: "v1"})
	ok := func(*Request, *api.None) (*api.OK, error) { return &api.OK{OK: true}, nil }
	Handle(s, mineRoute, ok)
	Handle(s, theirsRoute, ok)
	Handle(s, echoRoute, func(_ *Request, in *echo) (*echo, error) { return in, nil })
	Handle(s, helloRoute, func(*Request, *api.None) (*echo, error) { return &echo{Text: bigAnswer}, nil })
	Handle(s, failRoute, func(r *Request, _ *api.None) (*api.OK, error) {
		if r.PathValue("what") == "locked" {
			return nil, fmt.Errorf("ticket 7: %w", errLocked)
		}
		return nil, errors.New("disk I/O error at /secret/path")
	})
	HandleStream(s, countRoute, func(_ *Request, _ *api.None, out *Stream[echo]) error {
		return errors.Join(out.Send(&echo{Text: "one"}), out.Send(&echo{Text: "two"}))
	})
	HandleStream(s, myCountRoute, func(_ *Request, _ *api.None, out *Stream[echo]) error { return nil })
	HandleStream(s, brokenRoute, func(_ *Request, _ *api.None, out *Stream[echo]) error {
		_ = out.Send(&echo{Text: "first"})
		return errors.New("database is locked")
	})
	Handle(s, api.ArtifactAddRoute, func(r *Request, in *api.Upload) (*api.Artifact, error) {
		sum := sha256.New()
		n, err := io.Copy(sum, in.Body)
		return &api.Artifact{Title: r.URL.Query().Get("title"), Size: n, SHA256: hex.EncodeToString(sum.Sum(nil))}, err
	})
	HandleDownload(s, api.ArtifactGetRoute, func(r *Request) (*api.Download, error) {
		if r.PathValue("id") != "7" {
			return nil, errLocked
		}
		return &api.Download{Size: int64(len(transfer)), SHA256: "sum", Body: io.NopCloser(bytes.NewReader(transfer))}, nil
	})
	s.Start(l, tokens{"tok": ident.AgentPrincipal("a1", "7")})
	defer func() { _ = s.Stop(context.Background()) }()
	fmt.Println(socketLine + sock)
	_, _ = bufio.NewReader(os.Stdin).ReadByte()
}

func TestAgainst(t *testing.T) {
	sock := os.Getenv(socketEnv)
	if sock == "" {
		t.Skip(socketEnv + " isn't set: v1_test.go sets it")
	}
	against(t, sock)
}

// against holds this build's client to what it is promised of the server at
// sock, whichever build that is.
func against(t *testing.T, sock string) {
	t.Helper()
	ctx := t.Context()
	client := func(token, version string) *Client {
		return NewClient(sock, token, WithErrors(testErrors), WithVersion(version))
	}
	user, agent, other := client("", "v1"), client("tok", "v1"), client("", "v2")

	t.Run("calls", func(t *testing.T) {
		out, err := Call(ctx, user, echoRoute, &echo{Text: "hi"})
		require.NoError(t, err)
		assert.Equal(t, "hi", out.Text)
		out, err = Call(ctx, user, echoRoute, &echo{})
		require.NoError(t, err)
		assert.Empty(t, out.Text)
		out, err = Call(ctx, user, helloRoute, nil)
		require.NoError(t, err)
		assert.Len(t, out.Text, len(bigAnswer))
	})
	t.Run("refusals", func(t *testing.T) {
		for name, tc := range map[string]struct {
			call   func() error
			is     error
			status int
			text   string
		}{
			"user only":     {func() error { _, err := Call(ctx, agent, mineRoute, nil); return err }, ErrUserOnlyRoute, http.StatusForbidden, "only the user"},
			"agent only":    {func() error { _, err := Call(ctx, user, theirsRoute, nil); return err }, ErrAgentOnlyRoute, http.StatusForbidden, "only an agent"},
			"unknown token": {func() error { _, err := Call(ctx, client("junk", "v1"), mineRoute, nil); return err }, ErrUnknownToken, http.StatusUnauthorized, "unknown agent token"},
			"the domain's":  {func() error { _, err := Call(ctx, user, failRoute, nil, Params("locked")); return err }, errLocked, http.StatusConflict, "ticket 7: ticket is locked"},
			"a failure":     {func() error { _, err := Call(ctx, user, failRoute, nil, Params("other")); return err }, ErrInternal, http.StatusInternalServerError, "internal error: the daemon's log has the detail"},
			"a stream":      {func() error { _, err := OpenStream(ctx, agent, myCountRoute, nil); return err }, ErrUserOnlyRoute, http.StatusForbidden, "only the user"},
			"a download":    {func() error { _, err := Download(ctx, user, api.ArtifactGetRoute, Params("8")); return err }, errLocked, http.StatusConflict, "ticket is locked"},
			"too large": {func() error {
				_, err := Call(ctx, user, echoRoute, &echo{Text: strings.Repeat("x", 2<<20)})
				return err
			}, ErrBadRequest, http.StatusBadRequest, ""},
			"a newer field": {func() error { _, err := Call(ctx, user, newerEchoRoute, &newerEcho{Extra: "x"}); return err }, ErrBadRequest, http.StatusBadRequest, "know"},
			"a newer call":  {func() error { _, err := Call(ctx, user, newRoute, nil); return err }, ErrNoRoute, http.StatusNotFound, "no such route"},
		} {
			err := tc.call()
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr, name)
			require.ErrorIs(t, err, tc.is, name)
			assert.Equal(t, tc.status, apiErr.Status, name)
			assert.Contains(t, err.Error(), tc.text, name)
			assert.NotContains(t, err.Error(), "secret", name)
			assert.True(t, apiErr.RequestID != "" || name == "too large", "%s has no request id", name)
		}
	})
	t.Run("version skew", func(t *testing.T) {
		_, err := Call(ctx, other, echoRoute, &echo{Text: "hi"})
		require.NoError(t, err, "builds that differ, of one API")
		_, err = Call(ctx, other, newerEchoRoute, &newerEcho{Extra: "x"})
		require.ErrorIs(t, err, ErrVersionSkew)
		assert.Contains(t, err.Error(), RestartHint)
		_, err = Call(ctx, other, newRoute, nil)
		require.ErrorIs(t, err, ErrVersionSkew)
		assert.Contains(t, err.Error(), RestartHint)
		newer := client("", "v9")
		newer.api = api.Version + 1
		_, err = Call(ctx, newer, echoRoute, &echo{Text: "hi"})
		require.ErrorIs(t, err, ErrVersionSkew)
		_, err = OpenStream(ctx, newer, countRoute, nil)
		require.ErrorIs(t, err, ErrVersionSkew)
		_, err = Call(ctx, newer, helloRoute, nil)
		require.NoError(t, err, "an unversioned call")
	})
	t.Run("streams", func(t *testing.T) {
		read := func(route api.Route[api.None, echo]) (got []string, err error) {
			s, err := OpenStream(ctx, user, route, nil)
			require.NoError(t, err)
			defer func() { _ = s.Close() }()
			for {
				v, err := s.Next()
				if err != nil {
					return got, err
				}
				got = append(got, v.Text)
			}
		}
		got, err := read(countRoute)
		assert.Equal(t, []string{"one", "two"}, got)
		require.ErrorIs(t, err, io.EOF)
		got, err = read(brokenRoute)
		assert.Equal(t, []string{"first"}, got)
		require.ErrorIs(t, err, ErrStreamLost)
	})
	t.Run("transfers", func(t *testing.T) {
		sum := sha256.Sum256(transfer)
		up, err := Call(ctx, agent, api.ArtifactAddRoute, &api.Upload{Body: bytes.NewReader(transfer)}, Query(url.Values{"title": {"t"}}))
		require.NoError(t, err)
		assert.Equal(t, &api.Artifact{Title: "t", Size: int64(len(transfer)), SHA256: hex.EncodeToString(sum[:])}, up)
		down, err := Download(ctx, user, api.ArtifactGetRoute, Params("7"))
		require.NoError(t, err)
		defer func() { _ = down.Body.Close() }()
		got, err := io.ReadAll(down.Body)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(transfer, got))
	})
}
