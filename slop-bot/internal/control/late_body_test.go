package control

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control/controltest"
)

// A daemon can refuse a call from its headers alone, before the CLI has
// written the rest. The CLI still says why, not that its write failed: it
// keeps its connection alive, so the daemon takes the whole request before
// it hangs up.
func TestARefusalReachesAClientStillSendingItsRequest(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	upload := func(size int) func(*Client) error {
		return func(c *Client) error {
			_, err := Call(context.Background(), c, api.ArtifactAddRoute, &api.Upload{Body: strings.NewReader(strings.Repeat("x", size))},
				Query(url.Values{"title": {"t"}}))
			return err
		}
	}
	calls := map[string]func(*Client) error{
		"a call": func(c *Client) error {
			_, err := Call(context.Background(), c, echoRoute, &echo{Text: "hi"})
			return err
		},
		"a stream": func(c *Client) error { _, err := OpenStream(context.Background(), c, countRoute, nil); return err },
		"a download": func(c *Client) error {
			_, err := Download(context.Background(), c, api.ArtifactGetRoute, Params("1"))
			return err
		},
		"an upload":     upload(1),
		"a long upload": upload(8 * transferChunk),
	}
	for _, tc := range []struct {
		name, token string
		api         int
		want        error
	}{
		{"another API version", "", api.Version + 1, ErrVersionSkew},
		{"an unknown token", "made-up", api.Version, ErrUnknownToken},
	} {
		for name, call := range calls {
			t.Run(name+" with "+tc.name, func(t *testing.T) {
				t.Parallel()
				late := controltest.ServeLateBodies(t, filepath.Join(shortDir(t), "s"),
					ts.s.Handler(func(next http.Handler) http.Handler { return Authenticate(tokens{}, quiet, next) }))
				c := NewClient("unused", tc.token)
				c.api = tc.api
				// A daemon too busy to answer an upload before its bytes come.
				c.http.Transport = &http.Transport{DialContext: late.Dial, ExpectContinueTimeout: time.Nanosecond}
				require.ErrorIs(t, call(c), tc.want)
				assert.Equal(t, int32(0), ts.echoed.Load())
			})
		}
	}
}
