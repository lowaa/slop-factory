package control

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

const digestHeader = "X-Slop-Bot-SHA256"

func HandleDownload(s *Server, route api.Route[api.None, api.Download], h func(*Request) (*api.Download, error)) {
	s.register(RouteInfo{Method: route.Method, Pattern: route.Pattern, Who: route.Who}, func(w http.ResponseWriter, r *Request) {
		out, err := h(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		defer func() { _ = out.Body.Close() }()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(route.Timeout))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(out.Size, 10))
		w.Header().Set(digestHeader, out.SHA256)
		w.WriteHeader(http.StatusOK)
		// A short body must remain a failed transfer, even before the first byte.
		if _, err = io.CopyN(w, out.Body, out.Size); err != nil {
			panic(http.ErrAbortHandler)
		}
	})
}

// Download leaves the caller responsible for closing the stream.
func Download(ctx context.Context, c *Client, route api.Route[api.None, api.Download], opts ...CallOption) (*api.Download, error) {
	resp, err := c.send(ctx, route.Method, target(route, opts), nil, route.Unversioned)
	if err != nil {
		return nil, err
	}
	return &api.Download{Body: resp.Body, Size: resp.ContentLength, SHA256: resp.Header.Get(digestHeader)}, nil
}
