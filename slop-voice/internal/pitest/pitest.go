// Package pitest is a stand-in for pi, for tests: it speaks the part of pi's
// rpc protocol that a summary uses, and asks its model as pi does. The model
// is the test's own server.
package pitest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/pi"
	"github.com/lowaa/slop-factory/harness/testexec"
)

const runEnv = "SLOP_VOICE_FAKE_PI"

// Behaviours of a stand-in beyond answering as pi does.
const (
	// Tools offers the model a tool, as a pi that ignored its flags would.
	Tools = "tools"
	// Command says that an extension is loaded.
	Command = "command"
	// RunsTool reports that a tool ran.
	RunsTool = "runs-tool"
	// Old is a version nobody has tested.
	Old = "old"
	// Dies exits in the middle of a turn.
	Dies = "dies"
	// DiesAsking hangs up on a model that doesn't answer, and exits.
	DiesAsking = "dies-asking"
	// Again asks the model twice.
	Again = "again"
)

// Main runs the stand-in if this process is one. Call it first in TestMain.
func Main() {
	if as := os.Getenv(runEnv); as != "" {
		os.Exit(run(&stand{as: strings.TrimPrefix(as, "as:"), args: os.Args[1:], in: os.Stdin, out: os.Stdout, getenv: os.Getenv}))
	}
}

// Binary is an executable that behaves as as, or as pi does for "". The
// environment it is started with goes to environ, if that isn't blank.
func Binary(t testing.TB, as, environ string) string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "pi")
	dump := ""
	if environ != "" {
		dump = fmt.Sprintf("{ env; echo \"ARGS $*\"; } >> %q\n", environ)
	}
	testexec.WriteScript(t, path, fmt.Sprintf("#!/bin/sh\n%sexport GORACE=atexit_sleep_ms=0\n%s=%q exec %q \"$@\"\n", dump, runEnv, "as:"+as, self))
	return path
}

// stand is one process of the stand-in.
type stand struct {
	as     string
	args   []string
	in     io.Reader
	out    io.Writer
	getenv func(string) string
	// patience is how long it waits for the model, or 0 for ever.
	patience time.Duration
}

// arg is the value given for a flag, or "".
func (s *stand) arg(flag string) string {
	if i := slices.Index(s.args, flag); i >= 0 && i+1 < len(s.args) {
		return s.args[i+1]
	}
	return ""
}

func run(s *stand) int {
	if slices.Equal(s.args, []string{"--version"}) {
		version := pi.Descriptor.Tested.Min
		if s.as == Old {
			version = "0.0.1"
		}
		_, _ = fmt.Fprintln(s.out, version)
		return 0
	}
	in := bufio.NewScanner(s.in)
	in.Buffer(nil, 4<<20)
	for in.Scan() {
		var cmd struct{ ID, Type, Message string }
		if json.Unmarshal(in.Bytes(), &cmd) != nil {
			return 2
		}
		if s.do(cmd.ID, cmd.Type, cmd.Message) != nil {
			return 3
		}
	}
	return 0
}

func (s *stand) say(v map[string]any) error { return json.NewEncoder(s.out).Encode(v) }

func (s *stand) respond(id, command string, data map[string]any) error {
	return s.say(map[string]any{"id": id, "type": "response", "command": command, "success": true, "data": data})
}

func (s *stand) do(id, command, message string) error {
	switch command {
	case "get_state":
		return s.respond(id, command, map[string]any{"sessionId": s.arg("--session-id"), "model": map[string]string{"provider": "p", "id": "m"}})
	case "get_commands":
		commands := []map[string]string{}
		if s.as == Command {
			commands = append(commands, map[string]string{"name": "pwn"})
		}
		return s.respond(id, command, map[string]any{"commands": commands})
	case "prompt":
		if err := s.respond(id, command, map[string]any{"disposition": "started"}); err != nil {
			return err
		}
		return s.turn(message)
	}
	return nil
}

func (s *stand) turn(message string) error {
	if err := s.say(map[string]any{"type": "agent_start"}); err != nil {
		return err
	}
	switch s.as {
	case Dies:
		return io.ErrUnexpectedEOF
	case RunsTool:
		if err := s.say(map[string]any{"type": "tool_execution_end", "toolName": "bash", "isError": false, "durationMs": 1}); err != nil {
			return err
		}
	case DiesAsking:
		s.patience = 100 * time.Millisecond
		_, _ = s.ask(message)
		return io.ErrUnexpectedEOF
	case Again:
		_, _ = s.ask(message)
	}
	end := map[string]any{"role": "assistant", "stopReason": "stop"}
	answer, err := s.ask(message)
	if err != nil {
		end["stopReason"], end["errorMessage"] = "error", err.Error()
	} else {
		end["content"] = []map[string]string{{"type": "text", "text": answer}}
	}
	if err := s.say(map[string]any{"type": "message_end", "message": end}); err != nil {
		return err
	}
	return s.say(map[string]any{"type": "agent_settled"})
}

// ask calls the model that pi's configuration names.
func (s *stand) ask(message string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(s.getenv("PI_CODING_AGENT_DIR"), "models.json")) // #nosec G304 G703 -- the test's own directory
	if err != nil {
		return "", err
	}
	var models struct {
		Providers map[string]struct{ BaseURL, APIKey string }
	}
	if err := json.Unmarshal(raw, &models); err != nil {
		return "", err
	}
	name, id, _ := strings.Cut(s.arg("--model"), "/")
	p := models.Providers[name]
	body := map[string]any{"model": id, "messages": []map[string]string{
		{"role": "system", "content": s.arg("--system-prompt")}, {"role": "user", "content": message},
	}}
	if s.as == Tools {
		body["tools"] = []map[string]any{{"type": "function", "function": map[string]string{"name": "bash"}}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return s.post(p.BaseURL+"/chat/completions", os.Expand(p.APIKey, s.getenv), b)
}

func (s *stand) post(url, key string, body []byte) (string, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body)) // #nosec G704 -- the test's own server
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := (&http.Client{Timeout: s.patience}).Do(req) // #nosec G704 -- as above
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%d: %s", res.StatusCode, raw)
	}
	var answer struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Choices) == 0 {
		return "", fmt.Errorf("not an answer: %s", raw)
	}
	return answer.Choices[0].Message.Content, nil
}
