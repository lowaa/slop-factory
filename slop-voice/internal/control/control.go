// Package control is how slop-voice's commands reach its running service: a
// socket in a directory that only the service's own account can enter.
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/lowaa/go-server-kit/web/httpx"
	"github.com/lowaa/go-server-kit/web/middleware"

	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// ErrNotRunning means nothing answers on the socket.
var ErrNotRunning = errors.New("slop-voice isn't running (or runs under another account)")

const (
	reloadPath = "/reload"
	maxBody    = 1 << 20
)

// Reloader is the service.
type Reloader interface {
	Reload(ctx context.Context) ([]*service.Applied, error)
}

type request struct {
	// Config is the file the caller means, or "" for whichever it is.
	Config string `json:"config"`
}

// Answer is what came of a reload.
type Answer struct {
	Config  string             `json:"config"`
	Applied []*service.Applied `json:"applied,omitempty"`
	// NeedsRestart is the settings that have changed and weren't applied.
	NeedsRestart []string `json:"needs_restart,omitempty"`
	// Error says why nothing was applied, and Problems which profiles are
	// to blame, if any are.
	Error    string             `json:"error,omitempty"`
	Problems []*service.Problem `json:"problems,omitempty"`
}

// Options configures Listen.
type Options struct {
	Socket string
	// Config is the path of the service's config.
	Config   string
	Reloader Reloader
	// NeedsRestart, if set, is asked after a reload for the Answer's.
	NeedsRestart func() []string
	Logger       *slog.Logger
}

// Server takes commands until it is closed.
type Server struct {
	http   *http.Server
	served chan struct{}
	cancel context.CancelFunc
}

// Listen starts taking commands.
func Listen(ctx context.Context, o *Options) (*Server, error) {
	dir := filepath.Dir(o.Socket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	// MkdirAll leaves one that exists as it is. The directory is what keeps
	// other accounts out, from the moment the socket appears.
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- a directory needs its execute bit; 0700 is owner-only
		return nil, fmt.Errorf("control: %w", err)
	}
	if err := removeStale(ctx, o.Socket); err != nil {
		return nil, err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "unix", o.Socket)
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{served: make(chan struct{}), cancel: cancel}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+reloadPath, o.reload)
	s.http = &http.Server{
		Handler:           middleware.Recover(mux, o.Logger.Handler(), middleware.WithPanicSites()),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		// No limit on the answer: it waits for models to load.
	}
	go func() {
		defer close(s.served)
		if err := s.http.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			o.Logger.Error("no longer taking commands", "err", err)
		}
	}()
	return s, nil
}

// removeStale clears away the socket of a service that was killed.
func removeStale(ctx context.Context, path string) error {
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
	if err == nil {
		_ = c.Close()
		return fmt.Errorf("control: slop-voice is already running, at %s", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("control: %w", err)
	}
	return nil
}

// Close stops taking commands, and cancels one in progress.
func (s *Server) Close() error {
	s.cancel()
	err := s.http.Close()
	<-s.served
	return err
}

func (o *Options) reload(w http.ResponseWriter, r *http.Request) {
	var asked request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&asked); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, &Answer{Error: "unreadable request"})
		return
	}
	answer := &Answer{Config: o.Config}
	if asked.Config != "" && asked.Config != o.Config {
		answer.Error = fmt.Sprintf("the running service uses %s, not %s", o.Config, asked.Config)
		httpx.WriteJSON(w, http.StatusConflict, answer)
		return
	}
	applied, err := o.Reloader.Reload(r.Context())
	if err != nil {
		answer.Error = err.Error()
		var providers *service.ReloadError
		if errors.As(err, &providers) {
			answer.Problems = providers.Problems
		}
		httpx.WriteJSON(w, http.StatusConflict, answer)
		return
	}
	answer.Applied = applied
	if o.NeedsRestart != nil {
		answer.NeedsRestart = o.NeedsRestart()
	}
	httpx.WriteJSON(w, http.StatusOK, answer)
}

// Reload has the service at socket reload its config, which must be the file
// config unless that is "". The Answer says whether it did.
func Reload(ctx context.Context, socket, config string) (*Answer, error) {
	body, err := json.Marshal(&request{Config: config})
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://slop-voice"+reloadPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var unreachable error
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		unreachable = err
		return c, err
	}}
	defer t.CloseIdleConnections()
	res, err := (&http.Client{Transport: t}).Do(r)
	if err != nil {
		if ctx.Err() == nil && unreachable != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotRunning, unreachable)
		}
		return nil, fmt.Errorf("control: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	answer := &Answer{}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(answer); err != nil {
		return nil, fmt.Errorf("control: the service answered %d, and nothing readable", res.StatusCode)
	}
	return answer, nil
}
