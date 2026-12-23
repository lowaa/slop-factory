package pisummary

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

func relayTo(t *testing.T, model http.HandlerFunc) *relay {
	t.Helper()
	srv := httptest.NewServer(model)
	t.Cleanup(srv.Close)
	c, err := config.Parse([]byte("summary: {s: {adapter: pi, model: real, endpoint: '"+srv.URL+"/v1'}}"),
		&config.Source{Adapters: provider.Registry{Name: Adapter(&Options{})}.Infos()})
	require.NoError(t, err)
	api, err := openaiapi.New(c.Summary["s"])
	require.NoError(t, err)
	r, err := newRelay(api)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, r.close()); assert.NoError(t, api.Close()) })
	return r
}

// send is a request in a session of its own, and what the session hears.
func send(t *testing.T, r *relay, body string) (int, error) {
	t.Helper()
	key, c := r.begin(t.Context())
	defer r.end(key)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, r.url+"/chat/completions", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	select {
	case err := <-c.failed:
		return res.StatusCode, err
	default:
		return res.StatusCode, nil
	}
}

func TestTheRelayPassesOnTextAlone(t *testing.T) {
	t.Parallel()
	var got string
	r := relayTo(t, func(_ http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		got = string(raw)
	})
	status, err := send(t, r, `{"model":"alias","tools":[],"tool_choice":"none","functions":null}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, got, `"model":"real"`)

	got = ""
	for body, want := range map[string]provider.Reason{
		`{"tools":[{}]}`: provider.ReasonNotToolFree, `{"tool_choice":"auto"}`: provider.ReasonNotToolFree,
		`{"functions":[{}]}`: provider.ReasonNotToolFree, `{"web_search_options":{"a":1}}`: provider.ReasonNotToolFree,
		`nonsense`: provider.ReasonInternal, `"` + strings.Repeat("x", maxRequest) + `"`: provider.ReasonInternal,
	} {
		status, err := send(t, r, body)
		assert.Equal(t, http.StatusBadGateway, status)
		assert.Equal(t, want, provider.ReasonOf(err), "%.40s", body)
	}
	assert.Empty(t, got, "none of them reached the model")
}

func TestAnAnswerCutShort(t *testing.T) {
	t.Parallel()
	r := relayTo(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "half")
	})
	_, err := send(t, r, `{}`)
	assert.Equal(t, provider.ReasonUnreachable, provider.ReasonOf(err))
}

func TestContain(t *testing.T) {
	t.Parallel()
	r := relayTo(t, nil)
	require.ErrorIs(t, r.contain(content.ErrDiscarded), context.Canceled)
	assert.Equal(t, provider.ReasonInternal, provider.ReasonOf(r.contain(io.ErrShortBuffer)))
}
