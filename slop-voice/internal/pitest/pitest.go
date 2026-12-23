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
	// Again asks the model twice.
	Again = "again"
)

// Main runs the stand-in if this process is one. Call it first in TestMain.
func Main() {
	if as := os.Getenv(runEnv); as != "" {
		os.Exit(run(as, os.Args[1:]))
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

type stand struct {
	as, session string
	out         *json.Encoder
}

func run(as string, args []string) int {
	s := &stand{as: strings.TrimPrefix(as, "as:"), out: json.NewEncoder(os.Stdout)}
	if slices.Equal(args, []string{"--version"}) {
		version := pi.Descriptor.Tested.Min
		if s.as == Old {
			version = "0.0.1"
		}
		fmt.Println(version)
		return 0
	}
	if i := slices.Index(args, "--session-id"); i >= 0 {
		s.session = args[i+1]
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 4<<20)
	for in.Scan() {
		var cmd struct{ ID, Type, Message string }
		if json.Unmarshal(in.Bytes(), &cmd) != nil {
			return 2
		}
		if s.do(cmd.ID, cmd.Type, cmd.Message, args) != nil {
			return 3
		}
	}
	return 0
}

func (s *stand) say(v map[string]any) error { return s.out.Encode(v) }

func (s *stand) respond(id, command string, data map[string]any) error {
	return s.say(map[string]any{"id": id, "type": "response", "command": command, "success": true, "data": data})
}

func (s *stand) do(id, command, message string, args []string) error {
	switch command {
	case "get_state":
		return s.respond(id, command, map[string]any{"sessionId": s.session, "model": map[string]string{"provider": "p", "id": "m"}})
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
		return s.turn(message, args)
	}
	return nil
}

func (s *stand) turn(message string, args []string) error {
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
	case Again:
		_, _ = s.ask(message, args)
	}
	end := map[string]any{"role": "assistant", "stopReason": "stop"}
	answer, err := s.ask(message, args)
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
func (s *stand) ask(message string, args []string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "models.json"))
	if err != nil {
		return "", err
	}
	var models struct {
		Providers map[string]struct{ BaseURL, APIKey string }
	}
	if err := json.Unmarshal(raw, &models); err != nil {
		return "", err
	}
	model := args[slices.Index(args, "--model")+1]
	name, id, _ := strings.Cut(model, "/")
	p := models.Providers[name]
	body := map[string]any{"model": id, "messages": []map[string]string{
		{"role": "system", "content": args[slices.Index(args, "--system-prompt")+1]}, {"role": "user", "content": message},
	}}
	if s.as == Tools {
		body["tools"] = []map[string]any{{"type": "function", "function": map[string]string{"name": "bash"}}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return post(p.BaseURL+"/chat/completions", os.ExpandEnv(p.APIKey), b)
}

func post(url, key string, body []byte) (string, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body)) // #nosec G704 -- the test's own server
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req) // #nosec G704 -- as above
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
