package daemon

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const proxiedHost = "example.com" // a name httptest's certificate has

// address is one of the two ways to the listener.
type address struct {
	t      *testing.T
	base   string
	client *http.Client
}

// twoAddresses is the daemon's own address, and an HTTPS proxy's in front of
// it that keeps Host, as Tailscale Serve does.
func twoAddresses(t *testing.T, web string) (direct, proxied *address, d *webDaemon) {
	t.Helper()
	d = newWebDaemon(t, "external_origin: 'https://"+proxiedHost+"', allow_direct_access: true, github_webhook_secret: s, "+web)
	d.storeImage()
	direct = &address{t: t, base: "http://" + d.WebAddr(), client: &http.Client{Transport: &http.Transport{}}}
	target, err := url.Parse(direct.base)
	require.NoError(t, err)
	proxy := httptest.NewTLSServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
	}})
	t.Cleanup(proxy.Close)
	client := proxy.Client()
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	transport.TLSClientConfig.MinVersion = tls.VersionTLS12
	dial := (&net.Dialer{}).DialContext
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, proxy.Listener.Addr().String())
	}
	return direct, &address{t: t, base: "https://" + proxiedHost, client: client}, d
}

func (a *address) status(method, path, origin string, headers map[string]string) int {
	a.t.Helper()
	body := ""
	if method == http.MethodPost {
		body = "{}"
	}
	req, err := http.NewRequestWithContext(a.t.Context(), method, a.base+path, strings.NewReader(body))
	require.NoError(a.t, err)
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := a.client.Do(req)
	require.NoError(a.t, err)
	require.NoError(a.t, res.Body.Close())
	return res.StatusCode
}

func signed(body string) map[string]string {
	mac := hmac.New(sha256.New, []byte("s"))
	_, _ = mac.Write([]byte(body))
	return map[string]string{
		"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
		"X-GitHub-Event":      "ping", "X-GitHub-Delivery": "1",
	}
}

func TestBothAddressesServeEverything(t *testing.T) {
	t.Parallel()
	direct, proxied, d := twoAddresses(t, "")
	rpc := map[string]string{"Connect-Protocol-Version": "1"}
	for _, pair := range [][2]*address{{direct, proxied}, {proxied, direct}} {
		own, other := pair[0], pair[1]
		for _, tc := range []struct {
			method, path string
			headers      map[string]string
			want         int
		}{
			{http.MethodGet, "/", nil, http.StatusOK},
			{http.MethodGet, "/kanban/", nil, http.StatusOK},
			{http.MethodGet, "/kanban/v1/tickets", nil, http.StatusOK},
			{http.MethodPost, "/kanban/v1/tickets/" + d.ticket + "/comments", nil, http.StatusBadRequest},
			{http.MethodPost, "/api/slopbot.v1.TicketService/ListTickets", rpc, http.StatusOK},
			{http.MethodPost, "/api/slopbot.v1.TicketService/CreateTicket", rpc, http.StatusBadRequest},
			{http.MethodGet, "/v1/attachments/" + storedImage, nil, http.StatusOK},
			{http.MethodPost, "/api/slopbot.web.v1.WebService/GetCapabilities", rpc, http.StatusOK},
			{http.MethodGet, "/media/attachments/none/content", nil, http.StatusNotFound},
			{http.MethodPost, "/hooks/github", signed("{}"), http.StatusNoContent},
		} {
			assert.Equal(t, tc.want, own.status(tc.method, tc.path, own.base, tc.headers), "%s%s", own.base, tc.path)
			assert.Equal(t, http.StatusForbidden, own.status(tc.method, tc.path, other.base, tc.headers), "%s to %s%s", other.base, own.base, tc.path)
		}
	}
}

func TestTheWebTokenCoversBothAddresses(t *testing.T) {
	t.Parallel()
	direct, proxied, _ := twoAddresses(t, "token: pw")
	for _, a := range []*address{direct, proxied} {
		for _, path := range []string{"/", "/kanban/v1/tickets", "/v1/attachments/" + storedImage} {
			assert.Equal(t, http.StatusUnauthorized, a.status(http.MethodGet, path, "", nil), "%s%s", a.base, path)
			assert.Equal(t, http.StatusOK, a.status(http.MethodGet, path, "", map[string]string{"Authorization": "Bearer pw"}), "%s%s", a.base, path)
		}
		assert.Equal(t, http.StatusNoContent, a.status(http.MethodPost, "/hooks/github", "", signed("{}")), "the signature is its login")
	}
}
