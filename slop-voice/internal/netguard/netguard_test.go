package netguard_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/netguard"
)

func get(t *testing.T, c *http.Client, url string) (*http.Response, error) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	res, err := c.Do(r)
	if err == nil {
		t.Cleanup(func() { _ = res.Body.Close() })
	}
	return res, err
}

func TestALocalClientOnlyConnectsToLoopback(t *testing.T) {
	t.Parallel()
	here := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(here.Close)
	res, err := get(t, netguard.Client(false), here.URL)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	// TEST-NET addresses: refused before anything is sent.
	for _, url := range []string{"http://192.0.2.1:9/", "http://[2001:db8::1]:9/", "http://0.0.0.0:9/"} {
		_, err := get(t, netguard.Client(false), url)
		require.ErrorIs(t, err, netguard.ErrDestination, url)
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	t.Cleanup(elsewhere.Close)
	here := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	t.Cleanup(here.Close)
	for _, offHost := range []bool{false, true} {
		res, err := get(t, netguard.Client(offHost), here.URL)
		require.NoError(t, err)
		assert.Equal(t, http.StatusTemporaryRedirect, res.StatusCode)
	}
	assert.False(t, reached.Load())
}

func TestNoProxyIsTaken(t *testing.T) {
	t.Parallel()
	for _, offHost := range []bool{false, true} {
		assert.Nil(t, netguard.Client(offHost).Transport.(*http.Transport).Proxy)
	}
}
