//go:build !cli_only

package webapi

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func unzipped(t *testing.T, data []byte) string {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(data))
	require.NoError(t, err)
	plain, err := io.ReadAll(z)
	require.NoError(t, err)
	return string(plain)
}

func TestPackagedFilesCompressed(t *testing.T) {
	t.Parallel()
	h := handler(&service{feed: &feed{}}, slog.New(slog.DiscardHandler))
	ask := func(method, path, accept string) *httptest.ResponseRecorder {
		r := browserRequest(t, "")
		r.Method = method
		r.URL.Path = path
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	get := func(path, accept string) *httptest.ResponseRecorder { return ask(http.MethodGet, path, accept) }
	dist := subtree(assets, "dist")
	packaged := 0
	require.NoError(t, fs.WalkDir(dist, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.HasSuffix(name, ".html") {
			return err
		}
		packaged++
		want, err := fs.ReadFile(dist, name)
		require.NoError(t, err)
		plain, small := get("/"+name, ""), get("/"+name, "gzip, deflate, br")
		assert.Equal(t, http.StatusOK, plain.Code, name)
		assert.Empty(t, plain.Header().Get("Content-Encoding"), name)
		assert.Equal(t, string(want), plain.Body.String(), name)
		if strings.HasPrefix(name, "assets/index-") {
			require.Equal(t, "gzip", small.Header().Get("Content-Encoding"), name)
			assert.Less(t, small.Body.Len(), len(want)/2, name)
		}
		body := small.Body.String()
		if small.Header().Get("Content-Encoding") == "gzip" {
			body = unzipped(t, small.Body.Bytes())
		}
		assert.Equal(t, string(want), body, name)
		for _, header := range []string{"Content-Type", "Content-Security-Policy", "Cache-Control", "Referrer-Policy"} {
			assert.Equal(t, plain.Header().Values(header), small.Header().Values(header), "%s of %s", header, name)
		}
		return nil
	}))
	assert.Len(t, consoleFiles, packaged)

	// The console's document carries a nonce, and each differs by request.
	for _, path := range []string{consolePath, "/"} {
		w := get(path, "gzip")
		assert.Equal(t, http.StatusOK, w.Code, path)
		for _, header := range []string{"Content-Encoding", "Vary", "ETag"} {
			assert.Empty(t, w.Header().Get(header), "%s of %s", header, path)
		}
		assert.Contains(t, w.Body.String(), "<html ", path)
	}
	for _, path := range []string{consoleDocument, landingDocument, "/assets/stale.js"} {
		assert.Equal(t, http.StatusNotFound, get(path, "gzip").Code, path)
	}
	for _, path := range []string{consolePath, "/worker.js"} {
		assert.Equal(t, http.StatusOK, ask(http.MethodHead, path, "gzip").Code, path)
		assert.Equal(t, http.StatusNotFound, ask(http.MethodPost, path, "gzip").Code, path)
	}
}

// A real server, as only one shows a length its answer doesn't keep to.
func TestStaticFileAnswers(t *testing.T) {
	t.Parallel()
	text, noise := strings.Repeat("slop ", 1000), "x"
	static := newStaticFiles(fstest.MapFS{
		"text.js": {Data: []byte(text)}, "noise.js": {Data: []byte(noise)},
	}, gzipped)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		static[r.URL.Path].serve(w, r, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	small := string(gzipped([]byte(text)))
	// Else the client asks for gzip itself, and unzips it unseen.
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	t.Cleanup(client.CloseIdleConnections)

	do := func(t *testing.T, method, path string, headers ...string) (*http.Response, string) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, nil)
		require.NoError(t, err)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		resp, err := client.Do(r)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, "Accept-Encoding", resp.Header.Get("Vary"))
		return resp, string(body)
	}

	resp, body := do(t, http.MethodGet, "/text.js")
	plainTag := resp.Header.Get("ETag")
	assert.Equal(t, text, body)
	assert.EqualValues(t, len(text), resp.ContentLength)
	resp, body = do(t, http.MethodGet, "/text.js", "Accept-Encoding", "gzip")
	tag := resp.Header.Get("ETag")
	assert.Equal(t, small, body)
	assert.EqualValues(t, len(small), resp.ContentLength)
	assert.Regexp(t, `^"[^"]+"$`, plainTag)
	assert.Regexp(t, `^"[^"]+"$`, tag)
	assert.NotEqual(t, plainTag, tag)

	t.Run("which clients get gzip", func(t *testing.T) {
		t.Parallel()
		for accept, want := range map[string]bool{
			"": false, "identity": false, "br": false, "gzipped": false,
			"gzip": true, "GZIP": true, "br, gzip": true, "gzip;q=0.5": true, "gzip ; q=1": true, "*": true, "br;q=0, *;q=0.1": true,
			"gzip;q=0": false, "gzip; Q=0.000": false, "*;q=0": false, "*, gzip;q=0": false, "gzip;q=0, *": false, "gzip;q=x": false, "gzip;q": false,
		} {
			resp, _ := do(t, http.MethodGet, "/text.js", "Accept-Encoding", accept)
			assert.Equal(t, want, resp.Header.Get("Content-Encoding") == "gzip", accept)
		}
	})
	t.Run("a file that doesn't shrink", func(t *testing.T) {
		t.Parallel()
		resp, body := do(t, http.MethodGet, "/noise.js", "Accept-Encoding", "gzip")
		assert.Equal(t, noise, body)
		assert.Empty(t, resp.Header.Get("Content-Encoding"))
		assert.EqualValues(t, len(noise), resp.ContentLength)
	})
	for _, version := range []struct{ name, accept, encoding, tag, other, body string }{
		{"plain", "", "", plainTag, tag, text},
		{"gzip", "gzip", "gzip", tag, plainTag, small},
	} {
		t.Run(version.name, func(t *testing.T) {
			t.Parallel()
			ask := func(method string, headers ...string) (*http.Response, string) {
				return do(t, method, "/text.js", append(headers, "Accept-Encoding", version.accept)...)
			}
			resp, body := ask(http.MethodHead)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Empty(t, body)
			assert.EqualValues(t, len(version.body), resp.ContentLength)
			assert.Equal(t, version.encoding, resp.Header.Get("Content-Encoding"))
			assert.Equal(t, version.tag, resp.Header.Get("ETag"))

			resp, body = ask(http.MethodGet, "Range", "bytes=2-11", "If-Range", version.tag)
			assert.Equal(t, http.StatusPartialContent, resp.StatusCode)
			assert.Equal(t, version.body[2:12], body)
			assert.EqualValues(t, 10, resp.ContentLength)
			assert.Equal(t, version.encoding, resp.Header.Get("Content-Encoding"))
			assert.Equal(t, "bytes 2-11/"+strconv.Itoa(len(version.body)), resp.Header.Get("Content-Range"))

			// What it holds is the other version: a part of this one won't fit.
			resp, body = ask(http.MethodGet, "Range", "bytes=2-11", "If-Range", version.other)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, version.body, body)

			resp, _ = ask(http.MethodGet, "Range", "bytes=999999-")
			assert.Equal(t, http.StatusRequestedRangeNotSatisfiable, resp.StatusCode)
			assert.Empty(t, resp.Header.Get("Content-Encoding"))

			resp, body = ask(http.MethodGet, "If-None-Match", version.tag)
			assert.Equal(t, http.StatusNotModified, resp.StatusCode)
			assert.Empty(t, body)
			resp, _ = ask(http.MethodGet, "If-None-Match", version.other)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			resp, body = ask(http.MethodGet, "If-Match", version.other)
			assert.Equal(t, http.StatusPreconditionFailed, resp.StatusCode)
			assert.Empty(t, body)
		})
	}
}

func TestStaticFileCompressedOnce(t *testing.T) {
	t.Parallel()
	const browsers = 8
	var calls atomic.Int32
	var asking, answered sync.WaitGroup
	compressing := make(chan struct{})
	static := newStaticFiles(fstest.MapFS{"a.js": {Data: []byte("plain")}, "page.html": {Data: []byte("page")}}, func([]byte) []byte {
		calls.Add(1)
		<-compressing
		return []byte("zip")
	}, "/page.html")
	require.Len(t, static, 1)
	asking.Add(browsers)
	for range browsers {
		answered.Go(func() {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/a.js", nil)
			r.Header.Set("Accept-Encoding", "gzip")
			w := httptest.NewRecorder()
			asking.Done()
			static["/a.js"].serve(w, r, "/a.js")
			assert.Equal(t, "zip", w.Body.String())
		})
	}
	asking.Wait()
	close(compressing)
	answered.Wait()
	assert.EqualValues(t, 1, calls.Load())
}
