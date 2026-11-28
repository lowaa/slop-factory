package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// probe is doctor's check of Codex.
func probe(ctx context.Context, p registry.Prober) {
	signIn(ctx, p)
	list, err := models(ctx, p)
	if err != nil {
		p.Warn("model", "couldn't list codex's models: "+err.Error(), "check `codex app-server` starts")
		return
	}
	p.Listed(list)
}

// signIn runs `codex login status`, which reads the stored login
// ($CODEX_HOME/auth.json) and answers through its exit code.
func signIn(ctx context.Context, p registry.Prober) {
	res, err := p.Run(ctx, &registry.ProbeCommand{Args: []string{"login", "status"}})
	switch {
	case err != nil:
		p.Fail("signed in", "couldn't run `codex login status`: "+err.Error(), "codex login")
	case res.ExitCode == 0:
		p.Pass("signed in", registry.FirstLine(res.Stdout+"\n"+res.Stderr))
	default:
		p.Fail("signed in", "not signed in: "+registry.FirstLine(res.Stdout+"\n"+res.Stderr), "codex login")
	}
}

// models asks the app-server for its model list: initialize, and once it
// has answered, initialized and model/list, the handshake the codec
// follows. It is the list the harness's own sessions choose from, and it
// costs no tokens.
func models(ctx context.Context, p registry.Prober) (*registry.ModelList, error) {
	initialized := false
	res, err := p.Run(ctx, &registry.ProbeCommand{
		Args:  []string{"app-server"},
		Input: `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"slop-bot-doctor","version":"0"}}}` + "\n",
		Done:  func(out string) bool { _, done := rpcReply(out, 2); return done },
		Then: func(out string) string {
			// An error reply ends the probe through Done instead.
			if _, ok := rpcReply(out, 1); !ok || initialized {
				return ""
			}
			initialized = true
			return `{"method":"initialized"}` + "\n" + `{"id":2,"method":"model/list","params":{}}` + "\n"
		},
	})
	if err != nil {
		return nil, err
	}
	reply, done := rpcReply(res.Stdout, 2)
	if !done {
		return nil, fmt.Errorf("codex app-server gave no model list: %s", registry.FirstLine(res.Stderr))
	}
	if reply.Error != nil {
		return nil, fmt.Errorf("codex app-server: %s", reply.Error.Message)
	}
	var list struct {
		Data []struct {
			ID        string `json:"id"`
			IsDefault bool   `json:"isDefault"`
		} `json:"data"`
		NextCursor *string `json:"nextCursor"`
	}
	if err := json.Unmarshal(reply.Result, &list); err != nil {
		return nil, fmt.Errorf("codex app-server's model list: %w", err)
	}
	// Only the first page is read: a model missing from it with more pages
	// to come is unknown, not absent.
	out := &registry.ModelList{Partial: list.NextCursor != nil && *list.NextCursor != ""}
	for _, m := range list.Data {
		out.IDs = append(out.IDs, m.ID)
		if m.IsDefault {
			out.Default = m.ID
		}
	}
	return out, nil
}

type rpcReplyMessage struct {
	ID     *int64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// rpcReply finds the reply to request id in newline-delimited JSON-RPC
// output. An error reply to any request also ends the conversation: the
// app-server answers nothing after a failed initialize.
func rpcReply(out string, id int64) (*rpcReplyMessage, bool) {
	for _, line := range strings.Split(out, "\n") {
		var m rpcReplyMessage
		if json.Unmarshal([]byte(line), &m) != nil || m.ID == nil {
			continue
		}
		if *m.ID == id || m.Error != nil {
			return &m, true
		}
	}
	return nil, false
}
