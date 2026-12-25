package pitest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// ModelName is the one model a Model says it has. It ends as pi would write
// a thinking level.
const ModelName = "stub:high"

// Request is one that a Model got.
type Request struct {
	Model, Authorization, System, User string
	Raw                                string
}

// Model is a language model for tests, which says what it is told to.
type Model struct {
	URL string
	// Answer is what it says to a request.
	Answer func(*Request) string
	// Serve, when set, answers in its place.
	Serve http.HandlerFunc
	// Load is called for a request that only has the model loaded, which
	// Answer and Serve don't get.
	Load http.HandlerFunc

	mu       sync.Mutex
	requests []*Request
	loads    []*Request
	hits     int
}

// NewModel is a running model, stopped when the test ends.
func NewModel(t testing.TB, answer string) *Model {
	t.Helper()
	m := &Model{Answer: func(*Request) string { return answer }}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"data":[{"id":%q}]}`, ModelName)
	})
	mux.HandleFunc("POST /v1/chat/completions", m.complete)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.hits++
		m.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	m.URL = srv.URL + "/v1"
	return m
}

func (m *Model) complete(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Model     string
		Stream    bool
		MaxTokens int `json:"max_tokens"`
		Messages  []struct {
			Role    string
			Content json.RawMessage
		}
	}
	_ = json.Unmarshal(raw, &body)
	got := &Request{Model: body.Model, Authorization: r.Header.Get("Authorization"), Raw: string(raw)}
	for _, msg := range body.Messages {
		if msg.Role == "user" {
			got.User = text(msg.Content)
		} else {
			got.System = text(msg.Content)
		}
	}
	loads := body.MaxTokens == 1
	m.mu.Lock()
	if loads {
		m.loads = append(m.loads, got)
	} else {
		m.requests = append(m.requests, got)
	}
	m.mu.Unlock()
	if loads {
		if m.Load != nil {
			m.Load(w, r)
		}
		Say(w, body.Stream, "")
		return
	}
	if m.Serve != nil {
		m.Serve(w, r)
		return
	}
	Say(w, body.Stream, m.Answer(got))
}

// text is a message's content, which pi sends as blocks.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct{ Text string }
	_ = json.Unmarshal(raw, &blocks)
	for _, b := range blocks {
		s += b.Text
	}
	return s
}

// Say writes answer as a chat completion.
func Say(w http.ResponseWriter, stream bool, answer string) {
	message := map[string]string{"role": "assistant", "content": answer}
	if !stream {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message, "finish_reason": "stop"}}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []map[string]any{{"index": 0, "delta": message}, {"index": 0, "delta": struct{}{}, "finish_reason": "stop"}} {
		b, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "model": ModelName, "choices": []any{choice}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// Loads are the requests so far that only had the model loaded.
func (m *Model) Loads() []*Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*Request(nil), m.loads...)
}

// Requests are the completions asked for so far, without the Loads.
func (m *Model) Requests() []*Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*Request(nil), m.requests...)
}

// Hits counts every request, of whatever kind.
func (m *Model) Hits() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits
}
