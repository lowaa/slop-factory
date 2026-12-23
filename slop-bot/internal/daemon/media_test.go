package daemon

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/webapitest"
)

type mediaClient struct {
	t       *testing.T
	base    string
	objects string
	client  *http.Client
	rpc     webv1connect.MediaServiceClient
}

func mediaBrowser(t *testing.T, limit int64) *mediaClient {
	t.Helper()
	p := testPaths(t)
	d := newDaemon(t, p)
	d.opts.Config.Web = config.Web{Enabled: true, Listen: "127.0.0.1:0"}
	d.opts.Config.Artifacts = config.ArtifactLimits{MaxBytes: limit, TotalBytes: limit}
	run(t, d, p)
	client := &http.Client{Transport: &http.Transport{}, Timeout: testwait.Limit}
	t.Cleanup(client.CloseIdleConnections)
	base := "http://" + d.WebAddr()
	return &mediaClient{t: t, base: base, objects: p.ObjectsDir(), client: client, rpc: webv1connect.NewMediaServiceClient(webapitest.Client(client, base))}
}

func (b *mediaClient) request(method, path, data string) *http.Request {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), method, b.base+"/media/attachments"+path, strings.NewReader(data))
	require.NoError(b.t, err)
	req.Header.Set("Origin", b.base)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-File-Name", "file")
	return req
}

func (b *mediaClient) do(req *http.Request, status int) (http.Header, []byte) {
	b.t.Helper()
	resp, err := b.client.Do(req)
	require.NoError(b.t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(b.t, resp.Body.Close())
	require.NoError(b.t, err)
	require.Equal(b.t, status, resp.StatusCode)
	assert.Equal(b.t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Equal(b.t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	assert.Equal(b.t, "same-origin", resp.Header.Get("Cross-Origin-Resource-Policy"))
	assert.Empty(b.t, resp.Header.Get("Access-Control-Allow-Origin"))
	return resp.Header, body
}

func (b *mediaClient) upload(name, data string) *webv1.Media {
	b.t.Helper()
	req := b.request(http.MethodPost, "", data)
	req.Header.Set("X-File-Name", url.PathEscape(name))
	h, body := b.do(req, http.StatusCreated)
	assert.Empty(b.t, h.Get("Location"))
	item := new(webv1.Media)
	require.NoError(b.t, protojson.Unmarshal(body, item))
	require.NoError(b.t, uuid.Validate(item.Id))
	assert.Equal(b.t, int64(len(data)), item.Size)
	return item
}

func TestMediaIsolation(t *testing.T) {
	t.Parallel()
	b := mediaBrowser(t, 4096)
	for data, kind := range map[string]string{
		"<html><script>alert(1)</script>": "", "<svg onload='alert(1)'/>": "", "# notes": "", "\x00\x01": "", "": "",
		"\x89PNG\r\n\x1a\n": "image/png", "ID3abc": "audio/mpeg", "\x1a\x45\xdf\xa3": "video/webm",
	} {
		item := b.upload("../a\\Δ\r\n\"\u202e.png", data)
		assert.Equal(t, "_a_Δ____.png", item.DisplayName)
		for _, mode := range []string{"content", "download"} {
			req := b.request(http.MethodGet, "/"+item.Id+"/"+mode, "")
			req.Header.Del("Origin")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			h, got := b.do(req, http.StatusOK)
			assert.Equal(t, data, string(got))
			assert.Contains(t, h.Get("Content-Security-Policy"), "sandbox")
			disposition, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
			require.NoError(t, err)
			assert.Equal(t, item.DisplayName, params["filename"])
			if kind != "" && mode == "content" {
				assert.Equal(t, "inline", disposition)
				assert.Equal(t, kind, h.Get("Content-Type"))
			} else {
				assert.Equal(t, "attachment", disposition)
				assert.Equal(t, "application/octet-stream", h.Get("Content-Type"))
			}
		}
	}
}

func TestMediaSeek(t *testing.T) {
	t.Parallel()
	data := "\x1a\x45\xdf\xa3" + strings.Repeat("0123456789", 100000) + "tail"
	b := mediaBrowser(t, int64(len(data)))
	item := b.upload("movie", data)
	path := "/" + item.Id + "/content"
	h, body := b.do(b.request(http.MethodHead, path, ""), http.StatusOK)
	assert.Empty(t, body)
	assert.Equal(t, "1000008", h.Get("Content-Length"))
	assert.Equal(t, "bytes", h.Get("Accept-Ranges"))
	for span, want := range map[string]string{"1000004-": "tail", "-3": "ail", "0-3": data[:4], "10-90000": data[10:90001]} {
		req := b.request(http.MethodGet, path, "")
		req.Header.Set("Range", "bytes="+span)
		h, got := b.do(req, http.StatusPartialContent)
		assert.True(t, bytes.Equal([]byte(want), got), span)
		assert.Equal(t, "video/webm", h.Get("Content-Type"))
		assert.Contains(t, h.Get("Content-Range"), "/1000008")
		if span == "-3" {
			assert.Equal(t, "bytes 1000005-1000007/1000008", h.Get("Content-Range"))
		}
	}
	for _, span := range []string{"1-2,4-5", "1000008-", "bad"} {
		req := b.request(http.MethodGet, path, "")
		req.Header.Set("Range", "bytes="+span)
		b.do(req, http.StatusRequestedRangeNotSatisfiable)
	}
}

func TestMediaDamagedObject(t *testing.T) {
	t.Parallel()
	b := mediaBrowser(t, 8)
	item := b.upload("clip", "complete")
	files, err := filepath.Glob(filepath.Join(b.objects, "*", "*.obj"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	for _, size := range []int64{4, 9} {
		require.NoError(t, os.Truncate(files[0], size))
		b.do(b.request(http.MethodGet, "/"+item.Id+"/content", ""), http.StatusInternalServerError)
	}
}

func TestMediaGuards(t *testing.T) {
	t.Parallel()
	b := mediaBrowser(t, 4)
	item := b.upload("...", "test")
	assert.Equal(t, "file", item.DisplayName)
	for method, path := range map[string]string{http.MethodGet: "/" + item.Id + "/download", http.MethodPost: ""} {
		for _, change := range []func(*http.Request){
			func(r *http.Request) { r.Header.Del("Origin") },
			func(r *http.Request) { r.Header.Set("Origin", "null") },
			func(r *http.Request) { r.Header.Add("Origin", "http://other.invalid") },
			func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
			func(r *http.Request) { r.Host = "other.invalid" },
			func(r *http.Request) { r.URL.RawQuery = "ticket=1" },
		} {
			req := b.request(method, path, "")
			change(req)
			b.do(req, http.StatusForbidden)
		}
	}
	// Plain HTTP to a network address: no Origin on an element's request, and
	// no fetch metadata.
	host := b.request(http.MethodGet, "", "").Host
	for referer, want := range map[string]int{
		"http://" + host + "/?view=work": http.StatusOK, "https://" + host + "/": http.StatusForbidden,
		"http://" + host: http.StatusForbidden, "http://" + host + ".other.invalid/": http.StatusForbidden,
		"http://other.invalid/http://" + host + "/": http.StatusForbidden,
	} {
		req := b.request(http.MethodGet, "/"+item.Id+"/content", "")
		req.Header.Del("Origin")
		req.Header.Set("Referer", referer)
		b.do(req, want)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		b.do(req, http.StatusForbidden)
		post := b.request(http.MethodPost, "", "body")
		post.Header.Del("Origin")
		post.Header.Set("Referer", referer)
		b.do(post, http.StatusForbidden)
	}
	for _, name := range []string{"", "%FF", "%", strings.Repeat("x", 257)} {
		req := b.request(http.MethodPost, "", "")
		req.Header.Set("X-File-Name", name)
		b.do(req, http.StatusBadRequest)
	}
	req := b.request(http.MethodPost, "", "body")
	req.ContentLength = -1
	b.do(req, http.StatusBadRequest)
	b.do(b.request(http.MethodPost, "", "large"), http.StatusRequestEntityTooLarge)
	b.do(b.request(http.MethodGet, "/bad/content", ""), http.StatusNotFound)
	b.do(b.request(http.MethodGet, "/"+uuid.NewString()+"/content", ""), http.StatusNotFound)

	ctx := t.Context()
	get := &webv1.GetMediaRequest{Id: item.Id}
	elsewhere := webv1connect.NewMediaServiceClient(connect.NewClient(connecthttp.NewTransport(b.client, b.base+"/api")))
	_, err := elsewhere.GetMedia(ctx, get)
	require.Error(t, err)
	result, err := b.rpc.GetMedia(ctx, get)
	require.NoError(t, err)
	assert.Equal(t, item.Sha256, result.Item.Sha256)
	get.Ticket = "other"
	_, err = b.rpc.GetMedia(ctx, get)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	get.Id = "bad"
	_, err = b.rpc.GetMedia(ctx, get)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	list := &webv1.ListMediaRequest{AfterId: "bad"}
	_, err = b.rpc.ListMedia(ctx, list)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestMediaInterruptedUpload(t *testing.T) {
	t.Parallel()
	b := mediaBrowser(t, 4)
	addr := strings.TrimPrefix(b.base, "http://")
	conn, err := net.Dial("tcp4", addr)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(testwait.Limit)))
	// 100 Continue synchronizes with the first body read, after reservation.
	_, err = fmt.Fprintf(conn, "POST /media/attachments HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nContent-Type: application/octet-stream\r\nX-File-Name: input\r\nContent-Length: 4\r\nExpect: 100-continue\r\n\r\n", addr, b.base)
	require.NoError(t, err)
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusContinue, resp.StatusCode)
	b.do(b.request(http.MethodPost, "", "x"), http.StatusRequestEntityTooLarge)
	_, err = io.WriteString(conn, "ab")
	require.NoError(t, err)
	require.NoError(t, conn.(*net.TCPConn).CloseWrite())
	// The server closes the connection after releasing the reservation.
	_, err = io.Copy(io.Discard, reader)
	require.NoError(t, err)
	item := b.upload("retry", "full")
	list := &webv1.ListMediaRequest{}
	result, err := b.rpc.ListMedia(t.Context(), list)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	assert.Equal(t, item.Id, result.Items[0].Id)
}
