package cli

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
)

func TestMediaAcrossCLIAndRestart(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, "user: ada\nharnesses: {claude-code: {}}\nweb: {enabled: true, listen: '127.0.0.1:0'}\n")
	s, ticket := e.started()
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	ctx := t.Context()
	base := "http://" + e.h.built.Load().WebAddr()
	raw := []byte("# input")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/media/attachments", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Origin", base)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-File-Name", "notes.md")
	resp, err := client.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var input webv1.Media
	require.NoError(t, protojson.Unmarshal(body, &input))
	assert.Equal(t, exitNoInput, e.agentRun(s, "artifact", "show", input.Id).Code)
	assert.Contains(t, e.h.ok(t, "artifact", "show", input.Id), `private attachment "notes.md"`)
	path := filepath.Join(t.TempDir(), "input")
	e.h.ok(t, "artifact", "get", input.Id, "--output", path)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, raw, got)

	add := []string{"artifact", "add", "--file", path, "--title", "result", "--json"}
	var first, second api.Artifact
	require.NoError(t, jsonDecode(e.agent(s, add...).Stdout, &first))
	require.NoError(t, os.WriteFile(path, []byte("updated"), 0o600))
	require.NoError(t, jsonDecode(e.agent(s, add...).Stdout, &second))
	e.agent(s, "done", "--summary", "published")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", nil)
	e.stop()
	startDaemon(t, e.h)
	base = "http://" + e.h.built.Load().WebAddr()
	rpc := webv1connect.NewMediaServiceClient(client, base+"/api")
	list := connect.NewRequest(&webv1.ListMediaRequest{Ticket: ticket.ID})
	list.Header().Set("Origin", base)
	rows, err := rpc.ListMedia(ctx, list)
	require.NoError(t, err)
	require.Len(t, rows.Msg.Items, 2)
	assert.Equal(t, first.ID, rows.Msg.Items[0].Id)
	assert.Equal(t, second.ID, rows.Msg.Items[1].Id)
	assert.Equal(t, first.ID, rows.Msg.Items[1].Series)
	assert.Equal(t, int64(2), rows.Msg.Items[1].Revision)
	assert.Equal(t, first.Agent, rows.Msg.Items[0].Agent)
	assert.Equal(t, input.Sha256, rows.Msg.Items[0].Sha256)
	for route, want := range map[string]int{
		"tickets/" + ticket.ID + "/" + first.ID: http.StatusOK,
		"attachments/" + input.Id:               http.StatusOK,
		"tickets/other/" + first.ID:             http.StatusNotFound,
		"attachments/" + first.ID:               http.StatusNotFound,
		"tickets/" + ticket.ID + "/" + input.Id: http.StatusNotFound,
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/media/"+route+"/content", nil)
		require.NoError(t, err)
		req.Header.Set("Origin", base)
		resp, err := client.Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		assert.Equal(t, want, resp.StatusCode, route)
		if want == http.StatusOK {
			assert.Equal(t, raw, body)
		}
	}
}
