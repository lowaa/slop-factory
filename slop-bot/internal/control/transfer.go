package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/wire"
)

// transferChunk is how much of a transfer one message carries, well inside
// maxBody.
const transferChunk = 256 << 10

// handleUpload serves an upload as a client stream: its description, which its
// handler reads as the query, then its bytes.
func handleUpload[In, Out any](s *Server, info RouteInfo, b *binding, h Handler[In, Out]) {
	s.serveRPC(info, b, func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
		call, first := callFrom(ctx), &pb.UploadArtifactRequest{}
		if err := call.receive(stream, first); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		start := first.GetStart()
		if start == nil {
			return fmt.Errorf("%w: an upload starts with what it is", ErrBadRequest)
		}
		q := url.Values{"title": {start.GetTitle()}}
		if start.GetRepo() != "" {
			q.Set("repo", start.GetRepo())
		}
		if start.Size != nil {
			q.Set("size", strconv.FormatInt(start.GetSize(), 10))
		}
		in := new(In)
		any(in).(*api.Upload).Body = &chunks{next: func() ([]byte, error) {
			part := &pb.UploadArtifactRequest{}
			if err := call.receive(stream, part); err != nil {
				return nil, err
			}
			c, ok := part.GetPart().(*pb.UploadArtifactRequest_Chunk)
			if !ok {
				return nil, ErrBadRequest
			}
			return c.Chunk, nil
		}}
		out, err := h(call.request(ctx, nil, q), in)
		if err != nil {
			return err
		}
		return b.send(stream, out)
	})
}

// HandleDownload serves a route that answers with a file.
func HandleDownload(s *Server, route api.Route[api.None, api.Download], h func(*Request) (*api.Download, error)) {
	b := s.bind(route.RPC, nil, limitsOf(route))
	s.serveRPC(infoOf(route, b), b, func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
		call, in := callFrom(ctx), &pb.DownloadArtifactRequest{}
		if err := call.receive(stream, in); err != nil {
			return err
		}
		out, err := h(call.request(ctx, map[string]string{"id": in.GetId()}, nil))
		if err != nil {
			return err
		}
		defer func() { _ = out.Body.Close() }()
		if err := sendFile(out, func(m proto.Message) error { return stream.Send(m) }); err != nil {
			return s.lost(ctx, call.Request, err)
		}
		return nil
	})
}

func sendFile(f *api.Download, send func(proto.Message) error) error {
	if err := send(&pb.DownloadArtifactResponse{Part: &pb.DownloadArtifactResponse_Start{
		Start: &pb.DownloadStart{Size: f.Size, Sha256: f.SHA256}}}); err != nil {
		return err
	}
	return eachChunk(io.LimitReader(f.Body, f.Size), f.Size, func(c []byte) error {
		return send(&pb.DownloadArtifactResponse{Part: &pb.DownloadArtifactResponse_Chunk{Chunk: c}})
	})
}

// eachChunk gives send r's bytes a chunk at a time, and fails unless there
// are size of them; a negative size is as many as there are.
func eachChunk(r io.Reader, size int64, send func([]byte) error) error {
	buf := make([]byte, transferChunk)
	var sent int64
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			sent += int64(n)
			if err := send(buf[:n]); err != nil {
				return err
			}
		}
		switch {
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			if size >= 0 && sent != size {
				return io.ErrUnexpectedEOF
			}
			return nil
		case err != nil:
			return err
		}
	}
}

// chunks reads a transfer's messages as one body; next is io.EOF at its end.
type chunks struct {
	next func() ([]byte, error)
	left []byte
	err  error
}

func (c *chunks) Read(p []byte) (int, error) {
	for len(c.left) == 0 {
		if c.err != nil {
			return 0, c.err
		}
		c.left, c.err = c.next()
	}
	n := copy(p, c.left)
	c.left = c.left[n:]
	return n, nil
}

// upload sends in as a client stream.
func upload(ctx context.Context, c *rpcCall, q url.Values, in *api.Upload) (proto.Message, error) {
	start, err := uploadStart(q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body := &uploadBody{Reader: in.Body}
	ctx, info := connect.NewClientContext(ctx)
	// A daemon that refuses the upload does so before its bytes are sent.
	info.RequestHeader().Set("Expect", "100-continue")
	stream, err := c.client(0).CallClientStream(ctx, c.method.Spec(connect.StreamTypeClient))
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	err = stream.Send(&pb.UploadArtifactRequest{Part: &pb.UploadArtifactRequest_Start{Start: start}})
	if err == nil {
		err = eachChunk(body, -1, func(b []byte) error {
			return stream.Send(&pb.UploadArtifactRequest{Part: &pb.UploadArtifactRequest_Chunk{Chunk: b}})
		})
		if body.err != nil {
			// Closing the stream would say the upload was whole.
			return nil, body.err
		}
	}
	// io.EOF is the daemon having answered already.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if err := stream.CloseSend(); err != nil {
		return nil, err
	}
	answer := c.method.NewResponse()
	return answer, stream.Receive(answer)
}

// uploadBody notes the error a body ended with, to tell it from the stream's.
type uploadBody struct {
	io.Reader
	err error
}

func (r *uploadBody) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func uploadStart(q url.Values) (*pb.UploadStart, error) {
	start := &pb.UploadStart{}
	for name, vals := range q {
		if len(vals) != 1 {
			return nil, badCall("%s given %d times", name, len(vals))
		}
		switch name {
		case "title":
			start.Title = wire.ValidText(vals[0])
		case "repo":
			start.Repo = wire.ValidText(vals[0])
		case "size":
			n, err := strconv.ParseInt(vals[0], 10, 64)
			if err != nil {
				return nil, badCall("size: %q isn't a size in bytes", vals[0])
			}
			start.Size = &n
		default:
			return nil, badCall("an upload takes no %q", name)
		}
	}
	return start, nil
}

// Download leaves the caller responsible for closing the stream.
func Download(ctx context.Context, c *Client, route api.Route[api.None, api.Download], opts ...CallOption) (*api.Download, error) {
	spec := specOf(opts)
	call := c.rpc(route.RPC, route.Unversioned)
	if len(spec.params) != 1 {
		panic("control: " + route.RPC.Procedure() + " takes an id")
	}
	stream, first, err := call.open(ctx, 0, &pb.DownloadArtifactRequest{Id: wire.ValidText(spec.params[0])})
	if err != nil {
		return nil, call.failure(err)
	}
	start := first.(*pb.DownloadArtifactResponse).GetStart()
	if start == nil {
		return nil, errors.Join(errors.New("control: a download that doesn't say what it is"), stream.Close())
	}
	return &api.Download{Size: start.GetSize(), SHA256: start.GetSha256(), Body: &download{
		chunks: chunks{next: func() ([]byte, error) {
			part := &pb.DownloadArtifactResponse{}
			if err := stream.Receive(part); err != nil {
				if errors.Is(err, io.EOF) {
					return nil, io.EOF
				}
				return nil, call.failure(err)
			}
			return part.GetChunk(), nil
		}},
		close: stream.Close,
	}}, nil
}

type download struct {
	chunks
	close func() error
}

func (d *download) Close() error { return d.close() }
