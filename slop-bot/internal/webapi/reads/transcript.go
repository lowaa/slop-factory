package reads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
	"google.golang.org/protobuf/proto"
)

func entry(e *transcript.Entry, pos int64) *pb.Entry {
	out := &pb.Entry{Position: pos, Kind: string(e.Kind), At: stamp(e.At), Tool: display(e.Tool), IsError: e.IsError}
	// Never echo tool arguments. A result gets a bounded preview, with
	// the same credential filtering as the rest of the conversation.
	if e.Kind == transcript.User || e.Kind == transcript.Assistant || e.Kind == transcript.ToolResult {
		text, cut := transcript.Cut(display(e.Text), 16<<10)
		if e.Kind == transcript.ToolResult && sensitive.MatchString(e.Text) {
			text = hidden
		}
		out.Text, out.Truncated = text, cut > 0 || e.Truncated > 0
	}
	if u := e.Usage; u != nil {
		out.InputTokens, out.OutputTokens, out.CacheRead, out.CacheWrite = u.Input, u.Output, u.CacheRead, u.CacheWrite
	}
	return out
}

func entries(es []transcript.Entry, offset int64) []*pb.Entry {
	out := make([]*pb.Entry, len(es))
	for i := range es {
		out[i] = entry(&es[i], offset+int64(i)+1)
	}
	return out
}

// Bind positions to the displayed entry so reconnecting to a replaced
// conversation cannot silently skip ahead. Never fingerprint private input.
func cursor(id string, last *pb.Entry) *pb.TranscriptCursor {
	c := &pb.TranscriptCursor{Agent: id}
	if last != nil {
		data, _ := proto.MarshalOptions{Deterministic: true}.Marshal(last)
		sum := sha256.Sum256(data)
		c.Position, c.Fingerprint = last.Position, hex.EncodeToString(sum[:])
	}
	return c
}

func at(id string, es []transcript.Entry, pos int64) *pb.TranscriptCursor {
	if pos == 0 {
		return cursor(id, nil)
	}
	return cursor(id, entry(&es[pos-1], pos))
}

func valid(c *pb.TranscriptCursor, id string, es []transcript.Entry) bool {
	return c.Agent == id && c.Position >= 0 && c.Position <= int64(len(es)) && c.Fingerprint == at(id, es, c.Position).Fingerprint
}

func ended(a *state.Agent) bool { return a.EndedAt != nil || a.State.Ends() }

func (s *Service) GetTranscript(ctx context.Context, r *connect.Request[pb.GetTranscriptRequest]) (*connect.Response[pb.GetTranscriptResponse], error) {
	id := r.Msg.Agent
	a, err := s.Agents.Get(ctx, ident.AgentID(id))
	if err != nil {
		return nil, rpcError(err)
	}
	es, start, err := s.page(ctx, a, r.Msg)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &pb.GetTranscriptResponse{Entries: entries(es, start), Cursor: cursor(id, nil), Ended: ended(a)}
	if n := len(out.Entries); n > 0 {
		out.Cursor = cursor(id, out.Entries[n-1])
	}
	if start > 0 {
		out.Older = cursor(id, out.Entries[0])
	}
	return connect.NewResponse(out), nil
}

// page is the entries asked for, and how many come before them.
func (s *Service) page(ctx context.Context, a *state.Agent, m *pb.GetTranscriptRequest) ([]transcript.Entry, int64, error) {
	before, size := m.Before, pageSize(m.PageSize)
	if before == nil {
		p, err := s.Transcripts.Page(ctx, a, 0, size)
		if errors.Is(err, transcript.ErrNotFound) {
			return nil, 0, nil
		}
		if err != nil {
			return nil, 0, err
		}
		return p.Entries, int64(p.Start), nil
	}
	if before.Agent != string(a.ID) || before.Position <= 0 {
		return nil, 0, errStale
	}
	// One more than the page: the entry the cursor is bound to.
	p, err := s.Transcripts.Page(ctx, a, int(before.Position), size+1)
	if errors.Is(err, transcript.ErrNotFound) {
		return nil, 0, errStale
	}
	if err != nil {
		return nil, 0, err
	}
	last := len(p.Entries) - 1
	if last < 0 || cursor(before.Agent, entry(&p.Entries[last], before.Position)).Fingerprint != before.Fingerprint {
		return nil, 0, errStale
	}
	return p.Entries[:last], int64(p.Start), nil
}

type tail struct {
	agent  *state.Agent
	reader *store.Follower
	after  *pb.TranscriptCursor
	stream *connect.ServerStream[pb.FollowTranscriptResponse]
}

func (s *Service) FollowTranscript(ctx context.Context, r *connect.Request[pb.FollowTranscriptRequest], stream *connect.ServerStream[pb.FollowTranscriptResponse]) error {
	after := r.Msg.After
	if after.GetAgent() == "" {
		return rpcError(tickets.ErrInvalid)
	}
	seq, err := s.Events.Latest(ctx)
	if err != nil {
		return rpcError(err)
	}
	f := &tail{after: after, stream: stream}
	for {
		if err := s.sendTail(ctx, f); err != nil {
			return err
		}
		if ended(f.agent) {
			return nil
		}
		events, err := s.wait(ctx, &seq, f.agent.ID)
		if err != nil {
			return rpcError(err)
		}
		if len(events) > 0 {
			seq = events[len(events)-1].Seq
		}
	}
}

func (s *Service) sendTail(ctx context.Context, f *tail) error {
	a, err := s.Agents.Get(ctx, ident.AgentID(f.after.Agent))
	if err != nil {
		return rpcError(err)
	}
	// A live agent can acquire or change its conversation during attach.
	first := f.reader == nil || a.ConversationID != f.agent.ConversationID
	if first {
		f.reader = s.Transcripts.Follow(a)
	}
	f.agent = a
	es, err := f.reader.Next(ctx)
	if err != nil && !errors.Is(err, transcript.ErrNotFound) {
		return rpcError(err)
	}
	if first {
		if !valid(f.after, string(a.ID), es) {
			return rpcError(errStale)
		}
		es = es[f.after.Position:]
	}
	return f.send(es)
}

func (f *tail) send(es []transcript.Entry) error {
	for {
		n := min(len(es), batchSize)
		batch := entries(es[:n], f.after.Position)
		if n > 0 {
			f.after = cursor(string(f.agent.ID), batch[n-1])
		}
		last := n == len(es)
		err := f.stream.Send(&pb.FollowTranscriptResponse{Entries: batch, Cursor: f.after, Ended: last && ended(f.agent)})
		if err != nil || last {
			return err
		}
		es = es[n:]
	}
}
