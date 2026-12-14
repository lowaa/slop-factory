package fake

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// conversation is the one the fake runs: the one --resume names, or a new
// one, which is EnvID or else a fresh id. missing is a resume of MissingID,
// which runs a new one.
func conversation(args []string, getenv func(string) string) (id string, resumed, missing bool) {
	if len(args) == 2 && args[0] == "--resume" {
		if args[1] != MissingID {
			return args[1], true, false
		}
		missing = true
	}
	if id = getenv(EnvID); id == "" {
		// Distinct per conversation, as a real harness's are: transcripts
		// are kept by id.
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		id = "fake-" + hex.EncodeToString(b)
	}
	return id, false, missing
}

// Main is the fake harness process. It returns the exit code. Its modes:
//
//	fakeharness [--resume <id>]          the rpc protocol on stdin/stdout
//	                                     (resuming MissingID finds nothing)
//	fakeharness --tui [--resume <id>]    a TUI on the terminal
//	fakeharness --hook-relay <socket> <session> <event>
//	                                     a hook, relayed to a HookHub
//	fakeharness --version [garbled]      its version, or garbled, none
func Main(args []string, stdin io.Reader, stdout io.Writer, getenv func(string) string) int {
	if len(args) > 0 {
		switch args[0] {
		case "--hook-relay":
			return relayHook(args[1:], stdin, stdout)
		case "--version":
			return printVersion(args[1:], stdout)
		}
	}
	tui := len(args) > 0 && args[0] == "--tui"
	if tui {
		args = args[1:]
	}
	id, resumed, missing := conversation(args, getenv)
	// A resume of MissingID finds nothing, as each real harness says in its
	// own way: the rpc mode as Claude Code does (a record, then exit 1), the
	// TUI as agy does (a warning, then a new conversation).
	var notice string
	if missing {
		if !tui {
			_, _ = fmt.Fprintf(stdout, `{"ev":"gone","id":%q}`+"\n", MissingID)
			return 1
		}
		notice = fmt.Sprintf("warning: conversation %q not found", MissingID)
	}
	rep := &reporter{}
	var tr *json.Encoder
	if dir := getenv(EnvTranscripts); dir != "" {
		// Appended to, so a resumed conversation keeps one transcript, as
		// the real harnesses do.
		t, err := os.OpenFile(filepath.Join(dir, id+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the test names the directory
		if err != nil {
			_, _ = fmt.Fprintln(stdout, `{"ev":"error"}`)
			return 70
		}
		defer func() { _ = t.Close() }()
		tr = json.NewEncoder(t)
	}
	var cmds <-chan Command
	if sock := getenv(EnvControl); sock != "" {
		conn, err := net.Dial("unix", sock)
		if err != nil {
			_, _ = fmt.Fprintln(stdout, `{"ev":"error"}`)
			return 70
		}
		defer func() { _ = conn.Close() }()
		rep.enc = json.NewEncoder(conn)
		cmds = readCommands(conn)
	}
	if tui {
		return runTUI(&tuiOptions{id: id, resumed: resumed, notice: notice, stdin: stdin, stdout: stdout, getenv: getenv, rep: rep, cmds: cmds})
	}
	f := &proc{out: json.NewEncoder(stdout), rep: rep, id: id, transcript: tr, noSteer: getenv(EnvNoSteer) == "1"}
	msgs := readStdin(stdin)
	rep.report(Report{Rep: RepStarted, ID: id, Resumed: resumed})
	return f.loop(msgs, cmds)
}

// reporter sends reports to the controller, when there is one.
type reporter struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (r *reporter) report(rep Report) {
	if r.enc == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.enc.Encode(rep)
}

func (r *reporter) ack(cmd string) { r.report(Report{Rep: RepAck, Ack: cmd}) }

func (r *reporter) controlled() bool { return r.enc != nil }

// run runs a command as an agent's tool call would, and reports its result.
func (r *reporter) run(argv []string) {
	if len(argv) == 0 {
		r.report(Report{Rep: RepRan, Err: "no argv"})
		return
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(context.Background(), argv[0], argv[1:]...) // #nosec G204 -- the test scripts this command
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		r.report(Report{Rep: RepRan, Err: err.Error()})
		return
	}
	r.report(Report{Rep: RepRan, Code: code, Stdout: stdout.String(), Stderr: stderr.String()})
}

func unknownCommand(r *reporter, cmd string) {
	r.report(Report{Rep: RepAck, Ack: cmd, Err: "unknown command " + strconv.Quote(cmd)})
}

type proc struct {
	mu  sync.Mutex
	out *json.Encoder
	rep *reporter
	id  string
	// transcript, when kept, gets each entry before its event is written,
	// so whoever reads it on the event finds it there.
	transcript *json.Encoder
	calls      int

	inTurn           bool
	ignoreInterrupts bool
	ignoreEOF        bool
	// noSteer holds a mid-turn message for the turn's end (EnvNoSteer).
	noSteer bool
	later   []*inMsg
}

func (f *proc) loop(msgs <-chan *inMsg, cmds <-chan Command) int {
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				msgs = nil
				f.rep.report(Report{Rep: RepStdinClosed})
				if !f.ignoreEOF {
					return 0
				}
				continue
			}
			f.handle(m, cmds == nil)
		case c, ok := <-cmds:
			if !ok {
				// The controller went away: the test is over.
				return 0
			}
			if code, exit := f.command(&c); exit {
				return code
			}
		}
	}
}

func (f *proc) handle(m *inMsg, autonomous bool) {
	switch m.Op {
	case "hello":
		f.write(outMsg{Ev: "hello", ID: f.id})
	case "user":
		if f.noSteer && f.inTurn {
			f.later = append(f.later, m)
			return
		}
		f.record(transcript.Entry{Kind: transcript.User, Text: m.Text})
		f.rep.report(Report{Rep: RepUser, Text: m.Text, From: m.From, MidTurn: f.inTurn})
		if autonomous {
			f.write(outMsg{Ev: "turn_start"})
			f.record(transcript.Entry{Kind: transcript.Assistant, Text: "echo: " + m.Text})
			f.write(outMsg{Ev: "text", Text: "echo: " + m.Text})
			f.write(outMsg{Ev: "turn_end", Outcome: "completed"})
		}
	case "interrupt":
		f.rep.report(Report{Rep: RepInterrupt})
		if f.inTurn && !f.ignoreInterrupts {
			f.inTurn = false
			f.write(outMsg{Ev: "turn_end", Outcome: "interrupted"})
			f.takeLater(autonomous)
		}
	}
}

// takeLater takes in the messages held for the turn's end, as a harness
// that can't steer starts the next turn with them.
func (f *proc) takeLater(autonomous bool) {
	later := f.later
	f.later = nil
	for _, m := range later {
		f.handle(m, autonomous)
	}
}

// command runs one test command; it returns an exit code and true when the
// fake should exit.
func (f *proc) command(c *Command) (int, bool) {
	switch c.Cmd {
	case CmdTurnStart:
		f.inTurn = true
		f.write(outMsg{Ev: "turn_start"})
	case CmdTurnEnd:
		f.inTurn = false
		f.write(outMsg{Ev: "turn_end", Outcome: outcomeOr(c.Outcome)})
		f.takeLater(false)
	case CmdToolStart:
		f.calls++
		f.record(transcript.Entry{Kind: transcript.ToolCall, Tool: c.Tool, CallID: f.callID(), Text: c.Text})
		f.write(outMsg{Ev: "tool_start", Tool: c.Tool})
	case CmdToolEnd:
		f.record(transcript.Entry{Kind: transcript.ToolResult, Tool: c.Tool, CallID: f.callID(), Text: c.Text})
		f.write(outMsg{Ev: "tool_end", Tool: c.Tool})
	case CmdText:
		f.record(transcript.Entry{Kind: transcript.Assistant, Text: c.Text})
		f.write(outMsg{Ev: "text", Text: c.Text})
	case CmdUsage:
		f.record(transcript.Entry{Kind: transcript.UsageKind, Usage: &transcript.Usage{Input: 100, Output: 10}})
		f.write(outMsg{Ev: "usage", Input: 100, Output: 10})
	case CmdLimit:
		f.write(outMsg{Ev: "limit", Used: c.Used, ResetsAt: c.ResetsAt, Window: c.Window})
	case CmdWarning:
		f.write(outMsg{Ev: "warning", Text: c.Text})
	case CmdRun:
		f.rep.run(c.Argv)
		return 0, false
	case CmdIgnoreInterrupts:
		f.ignoreInterrupts = c.On
	case CmdIgnoreEOF:
		f.ignoreEOF = c.On
	case CmdExit:
		f.rep.ack(c.Cmd)
		return c.Code, true
	default:
		unknownCommand(f.rep, c.Cmd)
		return 0, false
	}
	f.rep.ack(c.Cmd)
	return 0, false
}

func outcomeOr(outcome string) string {
	if outcome == "" {
		return "completed"
	}
	return outcome
}

func (f *proc) callID() string { return "call-" + strconv.Itoa(f.calls) }

// record appends e to the transcript, stamped now: the fake is a separate
// process, with no clock of the test's to read.
func (f *proc) record(e transcript.Entry) {
	if f.transcript == nil {
		return
	}
	e.At = time.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.transcript.Encode(&e)
}

func (f *proc) write(m outMsg) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.out.Encode(m)
}

func readStdin(r io.Reader) <-chan *inMsg {
	ch := make(chan *inMsg)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
		for sc.Scan() {
			m := &inMsg{}
			if json.Unmarshal(sc.Bytes(), m) == nil {
				ch <- m
			}
		}
	}()
	return ch
}

func readCommands(r io.Reader) <-chan Command {
	ch := make(chan Command)
	go func() {
		defer close(ch)
		dec := json.NewDecoder(r)
		for {
			var c Command
			if dec.Decode(&c) != nil {
				return
			}
			ch <- c
		}
	}()
	return ch
}

// printVersion prints the fake's version, or with any argument, a line
// with none in it: a harness whose version output changed.
func printVersion(args []string, stdout io.Writer) int {
	line := "fakeharness " + Version
	if len(args) > 0 {
		line = "fakeharness, version unknown"
	}
	_, _ = fmt.Fprintln(stdout, line)
	return 0
}
