package pitest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/pi"
)

const prompt = `{"id":"1","type":"prompt","message":"hello"}`

// talk runs the stand-in in this process, with m as its model, and gives
// what it says a line each.
func talk(t *testing.T, as string, m *Model, input string, args ...string) (lines []string, code int) {
	t.Helper()
	dir := t.TempDir()
	if m != nil {
		models := fmt.Sprintf(`{"providers":{"p":{"baseUrl":%q,"apiKey":"$KEY"}}}`, m.URL)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o600))
	}
	env := map[string]string{"PI_CODING_AGENT_DIR": dir, "KEY": "secret"}
	var out bytes.Buffer
	code = run(&stand{as: as, args: args, in: strings.NewReader(input), out: &out, getenv: func(k string) string { return env[k] }})
	return strings.Split(strings.TrimSpace(out.String()), "\n"), code
}

func TestVersions(t *testing.T) {
	t.Parallel()
	got, code := talk(t, "", nil, "", "--version")
	assert.Zero(t, code)
	assert.Equal(t, []string{pi.Descriptor.Tested.Min}, got)
	got, _ = talk(t, Old, nil, "", "--version")
	assert.NotEqual(t, []string{pi.Descriptor.Tested.Min}, got)
}

func TestATurnAsksTheModel(t *testing.T) {
	t.Parallel()
	m := NewModel(t, "hi")
	got, code := talk(t, "", m, `{"id":"0","type":"get_state"}`+"\n"+`{"type":"other"}`+"\n"+prompt,
		"--session-id", "s1", "--model", "p/m", "--system-prompt", "be brief")
	assert.Zero(t, code)
	require.Len(t, got, 5)
	assert.Contains(t, got[0], `"sessionId":"s1"`)
	assert.Contains(t, got[3], `"text":"hi"`)
	assert.Contains(t, got[4], "agent_settled")
	require.Len(t, m.Requests(), 1)
	r := m.Requests()[0]
	assert.Equal(t, []string{"m", "Bearer secret", "be brief", "hello"}, []string{r.Model, r.Authorization, r.System, r.User})
}

func TestBehaviours(t *testing.T) {
	t.Parallel()
	for as, tc := range map[string]struct {
		says     string
		code     int
		requests int
	}{
		Tools: {says: "agent_settled", requests: 1}, RunsTool: {says: `"toolName":"bash"`, requests: 1},
		Again: {says: "agent_settled", requests: 2}, Dies: {says: "agent_start", code: 3}, DiesAsking: {says: "agent_start", code: 3, requests: 1}, Command: {says: `"name":"pwn"`, requests: 1},
	} {
		m := NewModel(t, "hi")
		got, code := talk(t, as, m, `{"type":"get_commands"}`+"\n"+prompt, "--model", "p/m")
		assert.Equal(t, tc.code, code, as)
		assert.Contains(t, strings.Join(got, "\n"), tc.says, as)
		require.Len(t, m.Requests(), tc.requests, as)
		if tc.requests > 0 {
			assert.Equal(t, as == Tools, strings.Contains(m.Requests()[0].Raw, `"tools"`), as)
		}
	}
}

func TestATurnThatFails(t *testing.T) {
	t.Parallel()
	for name, serve := range map[string]http.HandlerFunc{
		"refused":       func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusTeapot) },
		"not an answer": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("no")) },
		"cut off":       func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		m := NewModel(t, "")
		m.Serve = serve
		got, code := talk(t, "", m, prompt, "--model", "p/m")
		assert.Zero(t, code, name)
		assert.Contains(t, got[2], `"stopReason":"error"`, name)
	}
	got, _ := talk(t, "", nil, prompt)
	assert.Contains(t, got[2], `"stopReason":"error"`, "without a configuration")
	_, code := talk(t, "", nil, "nonsense")
	assert.Equal(t, 2, code)
}

// broken is a pipe whose reader goes after some lines.
type broken struct{ lines int }

func (b *broken) Write(p []byte) (int, error) {
	if b.lines--; b.lines < 0 {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestItStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()
	for lines := range 5 {
		s := &stand{as: RunsTool, in: strings.NewReader(prompt), out: &broken{lines: lines}, getenv: func(string) string { return "" }}
		assert.Equal(t, 3, run(s), "%d lines", lines)
	}
}

// The real pi asks for a stream, and sends a message in blocks.
func TestTheModelAnswersAsARealOne(t *testing.T) {
	t.Parallel()
	m := NewModel(t, "hi")
	body, err := json.Marshal(map[string]any{"stream": true, "messages": []any{
		map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": "a"}, {"type": "text", "text": "b"}}},
	}})
	require.NoError(t, err)
	res, err := http.Post(m.URL+"/chat/completions", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	var said bytes.Buffer
	_, err = said.ReadFrom(res.Body)
	require.NoError(t, err)
	assert.Contains(t, said.String(), `"content":"hi"`)
	assert.True(t, strings.HasSuffix(said.String(), "data: [DONE]\n\n"))
	assert.Equal(t, "ab", m.Requests()[0].User)
	assert.Equal(t, 1, m.Hits())
}
