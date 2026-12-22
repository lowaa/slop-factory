package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/wire"
)

// transferChunk is how much of a transfer one message carries, well inside
// maxBody.
const transferChunk = 256 << 10

// handleUpload serves an upload as a client stream: its description, which is
// the old route's query, then its bytes.
func handleUpload[In, Out any](s *Server, info RouteInfo, b *binding, route api.Route[In, Out], h Handler[In, Out]) {
	s.serveRPC(info, b.method.HandleClientStream(func(ctx context.Context, stream rpc.Received) (proto.Message, error) {
		call := callFrom(ctx)
		// A client that stops sending mustn't hold its reservation.
		_ = call.http.SetReadDeadline(time.Now().Add(route.Timeout))
		if !stream.Receive() {
			return nil, fmt.Errorf("%w: an upload starts with what it is: %v", ErrBadRequest, stream.Err())
		}
		first := stream.Message().(*pb.UploadArtifactRequest)
		if err := call.unknownFields(first); err != nil {
			return nil, err
		}
		start := first.GetStart()
		if start == nil {
			return nil, fmt.Errorf("%w: an upload starts with what it is", ErrBadRequest)
		}
		q := url.Values{"title": {start.GetTitle()}}
		if start.GetRepo() != "" {
			q.Set("repo", start.GetRepo())
		}
		if start.Size != nil {
			q.Set("size", strconv.FormatInt(start.GetSize(), 10))
		}
		r := call.request(ctx, nil, q)
		r.Header.Set("Content-Type", "application/octet-stream")
		in := new(In)
		any(in).(*api.Upload).Body = &chunks{next: func() ([]byte, error) {
			if !stream.Receive() {
				return nil, orEOF(stream.Err())
			}
			c, ok := stream.Message().(*pb.UploadArtifactRequest).GetPart().(*pb.UploadArtifactRequest_Chunk)
			if !ok {
				return nil, ErrBadRequest
			}
			return c.Chunk, nil
		}}
		out, err := h(r, in)
		if err != nil {
			return nil, err
		}
		return b.answer(out)
	}, s.options(b)...))
}

// HandleDownload serves a route that answers with a file.
func HandleDownload(s *Server, route api.Route[api.None, api.Download], h func(*Request) (*api.Download, error)) {
	b := s.bind(route.RPC, nil, route.MaxBody)
	info := infoOf(route, b)
	handleLegacyDownload(s, info, route, h)
	s.serveRPC(info, b.method.HandleServerStream(func(ctx context.Context, in proto.Message, send func(proto.Message) error) error {
		call := callFrom(ctx)
		if err := call.unknownFields(in); err != nil {
			return err
		}
		out, err := h(call.request(ctx, map[string]string{"id": in.(*pb.DownloadArtifactRequest).GetId()}, nil))
		if err != nil {
			return err
		}
		defer func() { _ = out.Body.Close() }()
		_ = call.http.SetWriteDeadline(time.Now().Add(route.Timeout))
		if err := sendFile(out, send); err != nil {
			return s.lost(ctx, call.Request, err)
		}
		return nil
	}, s.options(b)...))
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

// orEOF is err, or io.EOF for a stream that ended without one.
func orEOF(err error) error {
	if err == nil {
		return io.EOF
	}
	return err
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

// upload sends in to route, and is errOldDaemon, with none of it read, when
// the daemon has no RPCs.
func upload(ctx context.Context, c *rpcCall, q url.Values, in *api.Upload) (proto.Message, error) {
	start, err := uploadStart(q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body := &uploadBody{Reader: in.Body}
	stream := c.method.CallClientStream(ctx, c.conn())
	// A daemon that refuses the upload does so before its bytes are sent.
	stream.Header().Set("Expect", "100-continue")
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
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, begun(err, body)
	}
	out, err := stream.CloseAndReceive()
	return out, begun(err, body)
}

// begun is an upload's error. A daemon with no RPCs that was slow to say so
// may have been sent some of the body, and what is left isn't the file.
func begun(err error, body *uploadBody) error {
	if body.n > 0 && errors.Is(err, errOldDaemon) {
		return errors.New("control: the daemon has no RPCs, and answered after the upload began: try again")
	}
	return err
}

// uploadBody notes how much of a body was read, and the error it ended with,
// to tell it from the stream's.
type uploadBody struct {
	io.Reader
	n   int64
	err error
}

func (r *uploadBody) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.n += int64(n)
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
		panic("control: " + route.String() + " takes an id")
	}
	stream, err := route.RPC.CallServerStream(ctx, call.conn(), &pb.DownloadArtifactRequest{Id: wire.ValidText(spec.params[0])})
	if err == nil && !stream.Receive() {
		err = errors.Join(stream.Err(), stream.Close())
	}
	if errors.Is(err, errOldDaemon) {
		return legacyDownload(ctx, c, route, opts)
	}
	if err != nil {
		return nil, call.failure(err)
	}
	start := stream.Message().(*pb.DownloadArtifactResponse).GetStart()
	if start == nil {
		return nil, errors.Join(errors.New("control: a download that doesn't say what it is"), stream.Close())
	}
	return &api.Download{Size: start.GetSize(), SHA256: start.GetSha256(), Body: &download{
		chunks: chunks{next: func() ([]byte, error) {
			if !stream.Receive() {
				return nil, orEOF(call.failure(stream.Err()))
			}
			return stream.Message().(*pb.DownloadArtifactResponse).GetChunk(), nil
		}},
		close: stream.Close,
	}}, nil
}

type download struct {
	chunks
	close func() error
}

func (d *download) Close() error { return d.close() }
