package pisummary

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	relayPath  = "/v1/chat/completions"
	maxRequest = 1 << 20
	maxAnswer  = 1 << 20
)

// relay stands between pi and the configured model, on a loopback port. pi
// never learns where the model is or its credential, so it can't send the
// conversation anywhere else, and what it asks for is checked: a request that
// offers the model a tool goes no further.
type relay struct {
	api    *openaiapi.Client
	server *http.Server
	url    string
	served chan struct{}

	mu sync.Mutex
	// calls are the summaries in progress, by the key pi has for each.
	calls map[string]*call
}

// call is one summary's request to the model. A second isn't made.
type call struct {
	ctx  context.Context
	once sync.Once
	// failed has the reason when the request didn't work: pi's own account
	// of it isn't used, as it can quote the model.
	failed chan error
}

func newRelay(api *openaiapi.Client) (*relay, error) {
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &relay{api: api, url: "http://" + l.Addr().String() + "/v1", served: make(chan struct{}), calls: map[string]*call{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+relayPath, r.handle)
	r.server = &http.Server{
		Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError), // it can quote a request
	}
	go func() {
		defer close(r.served)
		_ = r.server.Serve(l) // ends with Close
	}()
	return r, nil
}

func (r *relay) close() error {
	err := r.server.Close()
	<-r.served
	return err
}

// begin takes on a summary, and returns the key to give its session.
func (r *relay) begin(ctx context.Context) (string, *call) {
	key, c := rand.Text(), &call{ctx: ctx, failed: make(chan error, 1)}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[key] = c
	return key, c
}

func (r *relay) end(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.calls, key)
}

func (r *relay) call(req *http.Request) *call {
	key, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[key]
}

func (r *relay) handle(w http.ResponseWriter, req *http.Request) {
	c := r.call(req)
	if c == nil {
		http.Error(w, "unknown key", http.StatusUnauthorized)
		return
	}
	first := false
	c.once.Do(func() { first = true })
	if !first {
		http.Error(w, "one request a session", http.StatusConflict)
		return
	}
	if err := r.forward(w, req, c); err != nil {
		// When it is pi that has gone, its session says why. Taken for the
		// listener's going, it would leave a warning unsaid.
		if req.Context().Err() == nil || c.ctx.Err() != nil {
			c.failed <- err
		}
		// Said to pi without the reason, once nothing has been sent yet.
		http.Error(w, "the request failed", http.StatusBadGateway)
	}
}

func (r *relay) forward(w http.ResponseWriter, req *http.Request, c *call) error {
	body, err := r.checked(req.Body)
	if err != nil {
		return err
	}
	// The summary's context, as pi may outlive its listener by a moment.
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	defer context.AfterFunc(req.Context(), cancel)()
	answer, kind, err := r.complete(ctx, body)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", kind)
	_, _ = w.Write(answer) // pi has gone if it fails, which its session reports
	return nil
}

// complete is the model's answer to body, and its content type. It is read
// whole before any is passed on: a summary is short, and is only said once all
// of it has been checked.
func (r *relay) complete(ctx context.Context, body []byte) (answer []byte, kind string, _ error) {
	res, err := r.api.Do(ctx, &openaiapi.Call{
		Method: http.MethodPost, Path: []string{"chat", "completions"}, ContentType: "application/json",
		Body: bytes.NewReader(body), Length: int64(len(body)),
	})
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = res.Body.Close() }()
	answer, err = io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	switch {
	case err != nil:
		return nil, "", r.api.Failure(ctx, err)
	case len(answer) > maxAnswer:
		return nil, "", provider.NewError(r.api.Profile, provider.ReasonBadResponse)
	}
	return answer, res.Header.Get("Content-Type"), nil
}

// checked is pi's request for the configured model, or an error if it has
// anything beyond text for the model.
func (r *relay) checked(from io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(from, maxRequest+1))
	if err != nil || len(raw) > maxRequest {
		return nil, provider.NewError(r.api.Profile, provider.ReasonInternal)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, provider.NewError(r.api.Profile, provider.ReasonInternal)
	}
	for name, v := range body {
		if toolField(name) && !blank(v) {
			return nil, provider.NewError(r.api.Profile, provider.ReasonNotToolFree)
		}
	}
	model, err := json.Marshal(r.api.Profile.Model)
	if err != nil {
		return nil, err
	}
	body["model"] = model
	return json.Marshal(body)
}

// toolField names what gives a model something to do besides answer: tools,
// their older form, and what some servers do by themselves.
func toolField(name string) bool {
	switch name {
	case "tools", "tool_choice", "functions", "function_call", "web_search_options", "plugins", "mcp_servers":
		return true
	}
	return false
}

func blank(v json.RawMessage) bool {
	switch s := strings.TrimSpace(string(v)); s {
	case "", "null", "[]", "{}", `"none"`:
		return true
	}
	return false
}

// contain is err fit to leave the package.
func (r *relay) contain(err error) error {
	if errors.Is(err, content.ErrDiscarded) {
		return context.Canceled
	}
	return provider.Contain(r.api.Profile, err)
}
